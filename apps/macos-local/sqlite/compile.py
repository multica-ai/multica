"""Compile the native edition's PostgreSQL source SQL to SQLite query plans."""
import argparse
import base64
import collections
import json
from pathlib import Path
import re

import sqlglot
from sqlglot import exp
from sqlglot.dialects.sqlite import SQLite
from triggers import build as build_triggers


CATALOG = json.loads(Path(__file__).with_name("postgres-catalog.json").read_text())
TABLES = collections.defaultdict(list)
TYPES = collections.defaultdict(set)
for column in CATALOG["columns"]:
    TABLES[column["table_name"]].append(column)
    TYPES[column["column_name"]].add(column["type"])

SCALAR_FUNCTIONS = {}
for item in CATALOG["functions"]:
    definition = item["definition"]
    if "\n LANGUAGE sql\n" not in definition:
        continue
    parameters = re.search(r"FUNCTION public\.\w+\((.*?)\)\n RETURNS", definition, re.S).group(1)
    names = [parameter.strip().split()[0] for parameter in parameters.split(",") if parameter.strip()]
    SCALAR_FUNCTIONS[item["name"]] = (names, definition.split("$function$")[1].strip().rstrip(";"))
SCALAR_FUNCTIONS["comment_thread_root_id"] = (["comment_id"], """
WITH RECURSIVE ancestors AS (
 SELECT c.id,c.parent_id,c.issue_id,','||c.id||',' AS path FROM comment c WHERE c.id=comment_id
 UNION ALL
 SELECT p.id,p.parent_id,p.issue_id,a.path||p.id||',' FROM ancestors a
 JOIN comment p ON p.id=a.parent_id AND p.issue_id=a.issue_id
 WHERE instr(a.path,','||p.id||',')=0
)
SELECT COALESCE((SELECT id FROM ancestors ORDER BY length(path) DESC LIMIT 1),comment_id)
""")
SCALAR_FUNCTIONS["lock_task_owner_rows"] = (["p_agent_id", "p_issue_id", "p_runtime_id"], """
SELECT
 (p_agent_id IS NULL OR EXISTS(SELECT 1 FROM agent a JOIN workspace w ON w.id=a.workspace_id WHERE a.id=p_agent_id))
 AND (p_issue_id IS NULL OR EXISTS(SELECT 1 FROM issue i JOIN workspace w ON w.id=i.workspace_id WHERE i.id=p_issue_id))
 AND (p_runtime_id IS NULL OR EXISTS(SELECT 1 FROM agent_runtime r JOIN workspace w ON w.id=r.workspace_id WHERE r.id=p_runtime_id))
""")
NULL_EQUAL_COLUMNS = {}
for item in CATALOG["indexes"]:
    if "NULLS NOT DISTINCT" in item["definition"]:
        table = item["table_name"]
        NULL_EQUAL_COLUMNS[table] = {
            column["column_name"]
            for column in TABLES[table]
            if not column["not_null"] and column["column_name"] in re.search(r"btree \((.*?)\)", item["definition"]).group(1).split(", ")
        }


def identifier(name):
    return '"' + name.replace('"', '""') + '"'


def function(name, *arguments):
    return exp.Anonymous(this=name, expressions=list(arguments))


def expression(sql):
    sql = sql.replace("cleanup_required = cleanup_required OR $2::boolean", "cleanup_required = (cleanup_required OR $2::boolean)")
    match = re.search(r"\bON\s+CONFLICT\s*\(", sql, re.I)
    conflict = None
    if match:
        start = match.end()
        position, depth, quoted = start, 1, False
        while position < len(sql) and depth:
            char = sql[position]
            if char == "'":
                if quoted and position + 1 < len(sql) and sql[position + 1] == "'":
                    position += 2
                    continue
                quoted = not quoted
            elif not quoted:
                depth += (char == "(") - (char == ")")
            position += 1
        if depth == 0:
            conflict = sql[start:position - 1]
            sql = sql[:start] + "__native_conflict_key" + sql[position - 1:]
    parts = re.split(r"('(?:[^']|'')*')", sql)
    for index in range(0, len(parts), 2):
        parts[index] = re.sub(r"\$(\d+)\b", r" $\1 ", parts[index])
    ast = sqlglot.parse_one("".join(parts), read="postgres")
    if conflict:
        keys = expression("SELECT " + conflict).expressions
        for clause in ast.find_all(exp.OnConflict):
            if any(key.name == "__native_conflict_key" for key in clause.args.get("conflict_keys", [])):
                clause.set("conflict_keys", keys)
    return ast


def unparen(node):
    while isinstance(node, exp.Paren):
        node = node.this
    return node


def port_lateral_joins(ast, aliases):
    for lateral in list(ast.find_all(exp.Lateral)):
        inner = lateral.this.this if isinstance(lateral.this, exp.Subquery) else lateral.this
        if not isinstance(inner, exp.Select):
            continue
        join = lateral.parent
        outer = lateral.find_ancestor(exp.Select)
        if not isinstance(join, exp.Join) or outer is None:
            continue
        alias = lateral.alias
        source = inner.args.get("from_")
        source = source.this if source else None
        projections = {}
        for value in inner.expressions:
            if isinstance(value, exp.Star) or isinstance(value, exp.Column) and value.is_star:
                if not isinstance(source, exp.Table) or source.name not in TABLES:
                    raise ValueError("a lateral star needs a catalogued source")
                projections.update({c["column_name"]: exp.column(c["column_name"], source.alias_or_name) for c in TABLES[source.name]})
            else:
                projections[value.alias_or_name] = value.this if isinstance(value, exp.Alias) else value
        aggregates = any(node.find_ancestor(exp.Select) is inner for node in inner.find_all(exp.AggFunc))
        simple = isinstance(source, exp.Table) and not inner.args.get("joins") and not inner.args.get("group") and not inner.args.get("distinct") and not aggregates
        original_on = join.args.get("on")
        if simple:
            row_ids = inner.copy()
            row_ids.set("expressions", [exp.column("rowid", source.alias_or_name)])
            order = row_ids.args.get("order")
            if order:
                for column in list(order.find_all(exp.Column)):
                    if not column.table and column.name in projections:
                        column.replace(projections[column.name].copy())
            replacement = source.copy()
            replacement.set("alias", exp.TableAlias(this=exp.to_identifier(alias)))
            replacement.meta["native_fields"] = [(name, column_type(value, {**aliases, source.alias_or_name: source.name})) for name, value in projections.items()]
            join.set("this", replacement)
            membership = exp.In(this=exp.column("rowid", alias), query=row_ids.subquery())
            join.set("on", exp.and_(original_on, membership) if original_on else membership)
            if join.args.get("kind") == "CROSS":
                join.set("kind", None)
            aliases[alias] = source.name
            for column in list(outer.find_all(exp.Column)):
                if column.table != alias or column.name not in projections:
                    continue
                value = projections[column.name].transform(
                    lambda part: exp.column(part.name, alias) if isinstance(part, exp.Column) and part.table in ("", source.alias_or_name) else part
                )
                if not isinstance(value, exp.Column) and join.args.get("side") == "LEFT":
                    value = exp.Case().when(exp.Not(this=exp.Is(this=exp.column("rowid", alias), expression=exp.Null())), value)
                column.replace(value)
        else:
            limit = inner.args.get("limit")
            single = aggregates and not inner.args.get("group") or source is None or limit and isinstance(limit.expression, exp.Literal) and limit.expression.this == "1"
            if not single:
                raise ValueError("multi-row lateral expression needs an explicit SQLite port")
            for column in list(outer.find_all(exp.Column)):
                if column.table != alias or column.name not in projections:
                    continue
                selection = inner.copy()
                selection.set("expressions", [projections[column.name].copy()])
                value = selection.subquery()
                if original_on and not isinstance(original_on, exp.Boolean):
                    value = exp.Case().when(original_on.copy(), value)
                column.replace(value)
            joins = outer.args.get("joins", [])
            outer.set("joins", [item for item in joins if item is not join])
            if join.args.get("side") != "LEFT" and not aggregates and source is not None:
                selection = inner.copy()
                selection.set("expressions", [exp.Literal.number(1)])
                outer.where(exp.Exists(this=selection), append=True, copy=False)


def column_type(node, aliases):
    node = unparen(node)
    if node.meta.get("native_type"):
        return node.meta["native_type"]
    if isinstance(node, (exp.Boolean, exp.Predicate, exp.And, exp.Or, exp.Not, exp.Exists, exp.LogicalOr, exp.LogicalAnd)):
        return "boolean"
    if isinstance(node, exp.Case):
        outputs = [branch.args["true"] for branch in node.args.get("ifs", [])]
        if node.args.get("default"):
            outputs.append(node.args["default"])
        kinds = {column_type(value, aliases) for value in outputs if not isinstance(value, exp.Null)}
        return next(iter(kinds)) if len(kinds) == 1 else ""
    if isinstance(node, exp.Alias):
        return column_type(node.this, aliases)
    if isinstance(node, exp.Subquery):
        return column_type(node.this, aliases)
    if isinstance(node, exp.Select) and len(node.expressions) == 1:
        return column_type(node.expressions[0], aliases)
    if isinstance(node, (exp.JSONExtractScalar, exp.JSONBExtractScalar)):
        return "text"
    if isinstance(node, (exp.JSONExtract, exp.JSONBExtract)):
        return "jsonb"
    if isinstance(node, exp.Order):
        return column_type(node.this, aliases)
    if isinstance(node, exp.Coalesce):
        return next((kind for value in [node.this, *node.expressions] if (kind := column_type(value, aliases))), "")
    if isinstance(node, (exp.Array, exp.ArrayAgg, exp.ArrayAppend, exp.ArrayConcat, exp.ArrayRemove)):
        return "array[]"
    if isinstance(node, exp.CurrentTimestamp):
        return "timestamptz"
    if isinstance(node, exp.CurrentDate):
        return "date"
    if isinstance(node, (exp.Interval, exp.MakeInterval)):
        return "interval"
    if isinstance(node, exp.AtTimeZone):
        return "timestamptz" if column_type(node.this, aliases) in ("timestamp", "timestamp without time zone", "date") else "timestamp"
    if isinstance(node, exp.TimestampTrunc):
        return "timestamptz"
    if isinstance(node, (exp.Add, exp.Sub, exp.Mul)):
        left, right = column_type(node.this, aliases), column_type(node.expression, aliases)
        if isinstance(node, exp.Mul) and "interval" in (left, right):
            return "interval"
        if left in ("timestamptz", "timestamp with time zone", "timestamp", "date") and right == "interval":
            return left
        if isinstance(node, exp.Sub) and left in ("timestamptz", "timestamp with time zone") and right in ("timestamptz", "timestamp with time zone"):
            return "interval"
    if isinstance(node, exp.Anonymous) and node.name.lower() in (
        "jsonb_build_object", "jsonb_build_array", "jsonb_agg", "to_jsonb",
        "native_json_concat", "native_json_delete", "native_json_set", "json_object", "json_array",
        "native_json_element",
    ):
        return "jsonb"
    if isinstance(node, exp.Anonymous) and node.name.lower() in ("native_now", "native_dateadd", "native_date_trunc"):
        return "timestamptz"
    if isinstance(node, exp.Cast):
        return node.to.sql(dialect="postgres").lower()
    if isinstance(node, exp.Column):
        table = aliases.get(node.table, node.table)
        if isinstance(table, dict):
            return table.get(node.name, "")
        matches = [c["type"] for c in TABLES.get(table, []) if c["column_name"] == node.name]
        if len(matches) == 1:
            return matches[0]
        types = TYPES.get(node.name, set())
        if len(types) == 1:
            return next(iter(types))
    return ""


def source_fields(source, context, ast, aliases, seen=None):
    seen = set() if seen is None else seen
    if source.meta.get("native_fields") is not None:
        return source.meta["native_fields"]
    if isinstance(source, exp.Subquery):
        return selection_fields(source.this, ast, aliases, seen)
    if not isinstance(source, exp.Table):
        return []
    name = source.name
    if name in seen and not source.db:
        return []
    seen = seen | {name}
    if not source.db:
        scope = context
        while scope is not None:
            clause = scope.args.get("with_")
            if clause:
                for cte in clause.expressions:
                    if cte.alias == name:
                        fields = selection_fields(cte.this, ast, aliases, seen)
                        columns = cte.args["alias"].columns
                        return [(column.name, fields[i][1] if i < len(fields) else "") for i, column in enumerate(columns)] if columns else fields
            scope = scope.parent
    if name in TABLES:
        return [(column["column_name"], column["type"]) for column in TABLES[name]]
    value = aliases.get(source.alias_or_name)
    return list(value.items()) if isinstance(value, dict) else []


def selection_fields(selection, ast, aliases, seen=None):
    if isinstance(selection, exp.Subquery):
        selection = selection.this
    while isinstance(selection, exp.Union):
        selection = selection.left
        if isinstance(selection, exp.Subquery):
            selection = selection.this
    if not isinstance(selection, exp.Select):
        return []
    sources = []
    if selection.args.get("from_"):
        sources.append(selection.args["from_"].this)
    sources.extend(join.this for join in selection.args.get("joins", []))
    resolved = [(source, source_fields(source, selection, ast, aliases, seen)) for source in sources]
    fields = []
    for value in selection.expressions:
        if isinstance(value, exp.Star) or isinstance(value, exp.Column) and value.is_star:
            for source, columns in resolved:
                if isinstance(value, exp.Column) and source.alias_or_name != value.table:
                    continue
                fields.extend(columns)
        else:
            name = value.alias_or_name
            if not name and isinstance(value, exp.Func):
                name = value.sql_name().lower()
            kind = column_type(value, aliases)
            raw = value.this if isinstance(value, exp.Alias) else value
            if isinstance(raw, exp.Column):
                for source, columns in resolved:
                    if raw.table and raw.table != source.alias_or_name:
                        continue
                    candidate = next((kind for field, kind in columns if field == raw.name), "")
                    if candidate:
                        kind = candidate
                        break
            fields.append((name, kind))
    return fields


def output_columns(statement, ast, aliases):
    if isinstance(statement, (exp.Select, exp.Union, exp.Subquery)):
        return [name for name, _ in selection_fields(statement, ast, aliases)]
    returning = statement.args.get("returning")
    if returning is None:
        return []
    target = statement.this
    if isinstance(target, exp.Schema):
        target = target.this
    columns = []
    for value in returning.expressions:
        if isinstance(value, exp.Star) or isinstance(value, exp.Column) and value.is_star:
            columns.extend(column["column_name"] for column in TABLES[target.name])
        else:
            columns.append(value.alias_or_name or "value")
    return columns


def row_json(value, ast, aliases):
    if not isinstance(value, exp.Column):
        return None
    name = value.table if value.is_star else value.name if not value.table else ""
    scope = value.find_ancestor(exp.Select)
    if not name or scope is None:
        return None
    sources = ([scope.args["from_"].this] if scope.args.get("from_") else []) + [join.this for join in scope.args.get("joins", [])]
    for source in sources:
        if source.alias_or_name != name:
            continue
        fields = source_fields(source, scope, ast, aliases)
        if fields:
            arguments = []
            for field, kind in fields:
                arguments.extend([exp.Literal.string(field), json_argument(exp.column(field, name), kind)])
            return function("json_object", *arguments)
    return None


def json_argument(value, kind):
    if kind in ("json", "jsonb") or kind.endswith("[]"):
        return function("json", value)
    if kind == "boolean":
        return function("json", exp.Case()
                        .when(exp.Is(this=value.copy(), expression=exp.Null()), exp.Null())
                        .when(value, exp.Literal.string("true"))
                        .else_(exp.Literal.string("false")))
    if kind in ("timestamptz", "timestamp with time zone"):
        return function("native_json_timestamp", value)
    return value


class NativeSQLite(SQLite):
    class Generator(SQLite.Generator):
        SUPPORTS_TABLE_ALIAS_COLUMNS = True
        TRANSFORMS = {
            **SQLite.Generator.TRANSFORMS,
            exp.Parameter: lambda self, node: "?" + node.this.this,
            exp.Array: lambda self, node: self.func("json_array", *node.expressions),
            exp.ArrayAgg: lambda self, node: self.func("json_group_array", node.this),
            exp.ArraySize: lambda self, node: self.func("json_array_length", node.this),
            exp.ArrayRemove: lambda self, node: self.func("native_array_remove", node.this, node.expression),
            exp.ArrayAppend: lambda self, node: self.func("native_array_append", node.this, node.expression),
            exp.ByteString: lambda self, node: self.sql(exp.Literal.string(node.this)),
            exp.ArrayContainsAll: lambda self, node: self.func("native_contains", node.this, node.expression),
            exp.ArrayOverlaps: lambda self, node: self.func("native_overlaps", node.this, node.expression),
            exp.JSONBContains: lambda self, node: self.func("native_has_key", node.this, node.expression),
            exp.JSONExtractScalar: lambda self, node: self.native_json_text_sql(node),
            exp.JSONBExtractScalar: lambda self, node: self.native_json_text_sql(node),
            exp.CurrentTimestamp: lambda self, node: "native_now()",
            exp.Uuid: lambda self, node: "gen_random_uuid()",
            exp.RegexpLike: lambda self, node: self.func("native_regex", node.this, node.expression),
            exp.TimeToUnix: lambda self, node: self.func("native_epoch", node.this),
        }

        def native_json_text_sql(self, node):
            path = node.expression
            mode = 0
            if isinstance(path, exp.JSONPath):
                keys = []
                for part in path.expressions:
                    if isinstance(part, exp.JSONPathRoot):
                        continue
                    if isinstance(part, exp.JSONPathKey):
                        keys.append(exp.Literal.string(part.this))
                    elif isinstance(part, exp.JSONPathSubscript):
                        keys.append(exp.Literal.number(part.this))
                    else:
                        raise ValueError("unsupported JSON path component")
                path = function("json_array", *keys)
                mode = 1
            elif isinstance(node, exp.JSONBExtractScalar):
                if isinstance(path, exp.Literal) and path.this.startswith("{"):
                    import csv
                    keys = next(csv.reader([path.this[1:-1]])) if path.this != "{}" else []
                    path = function("json_array", *[exp.Literal.string(key) for key in keys])
                mode = 2
            return self.func("native_json_text", node.this, path, exp.Literal.number(mode))


def compile_ast(ast, transaction_time=True):
    ast = ast.copy()
    aliases = {table.alias_or_name: table.name for table in ast.find_all(exp.Table) if isinstance(table.this, exp.Identifier)}
    bindings = {}
    for nested in list(ast.find_all(exp.Insert, exp.Update, exp.Delete)):
        if nested is ast:
            continue
        translated, parameters = compile_ast(nested, transaction_time)
        bindings.update(parameters)
        nested.replace(translated)
    for cast in ast.find_all(exp.Cast):
        if cast.to.is_type(exp.DataType.Type.JSONB, exp.DataType.Type.JSON):
            for param in cast.this.find_all(exp.Parameter):
                bindings[int(param.this.this)] = "json"
        if cast.to.is_type(exp.DataType.Type.INTERVAL):
            for param in cast.this.find_all(exp.Parameter):
                bindings[int(param.this.this)] = "interval"
    target = ast.this
    if isinstance(target, exp.Schema):
        columns = target.expressions
        target = target.this
        if transaction_time and isinstance(ast, exp.Insert) and isinstance(ast.expression, (exp.Values, exp.Select)):
            supplied = {column.name for column in columns}
            timestamps = [column["column_name"] for column in TABLES.get(target.name, [])
                          if column["default_value"] == "now()" and column["column_name"] not in supplied]
            if timestamps:
                ast.this.set("expressions", columns + [exp.to_identifier(name) for name in timestamps])
                rows = ast.expression.expressions if isinstance(ast.expression, exp.Values) else [ast.expression]
                for row in rows:
                    row.set("expressions", row.expressions + [exp.CurrentTimestamp() for _ in timestamps])
                columns = ast.this.expressions
        if isinstance(ast, exp.Insert):
            rows = ast.expression.expressions if isinstance(ast.expression, exp.Values) else [ast.expression] if isinstance(ast.expression, exp.Select) else []
            if target.name == "agent_task_queue":
                names = [column.name for column in columns]
                for row in rows:
                    values = dict(zip(names, row.expressions))
                    context = values.get("context", exp.Literal.string("{}")).sql(dialect="postgres")
                    comment = values.get("trigger_comment_id", exp.Null()).sql(dialect="postgres")
                    thread = expression(f"COALESCE(NULLIF(({context})::jsonb->>'wakeup_id','')::uuid,comment_thread_root_id({comment}))")
                    if "comment_thread_id" in names:
                        revised = list(row.expressions)
                        revised[names.index("comment_thread_id")] = thread
                        row.set("expressions", revised)
                    else:
                        row.set("expressions", row.expressions + [thread])
                if "comment_thread_id" not in names:
                    columns = columns + [exp.to_identifier("comment_thread_id")]
                    ast.this.set("expressions", columns)
            for row in rows:
                for col, value in zip(columns, row.expressions):
                    kind = next((c["type"] for c in TABLES.get(target.name, []) if c["column_name"] == col.name), "")
                    if kind == "jsonb":
                        for param in value.find_all(exp.Parameter):
                            bindings[int(param.this.this)] = "json"
    if isinstance(ast, exp.Update) and isinstance(ast.this, exp.Table):
        if ast.this.name == "chat_message":
            values = {assignment.this.name: assignment.expression for assignment in ast.expressions}
            if "task_id" in values:
                prefix = ast.this.alias_or_name
                task = values["task_id"].sql(dialect="postgres")
                role = values.get("role", exp.column("role", prefix)).sql(dialect="postgres")
                revision = values.get("channel_context_revision", exp.column("channel_context_revision", prefix)).sql(dialect="postgres")
                old = exp.column("task_id", prefix).sql(dialect="postgres")
                guard = f"""{old} IS NULL AND ({task}) IS NOT NULL AND ({role})='user' AND EXISTS(
SELECT 1 FROM agent_task_queue __bound_task WHERE __bound_task.id=({task})
AND COALESCE(({revision}),1)<>COALESCE(__bound_task.channel_context_revision,1))"""
                for assignment in ast.expressions:
                    current = exp.column(assignment.this.name, prefix).sql(dialect="postgres")
                    value = assignment.expression.sql(dialect="postgres")
                    assignment.set("expression", expression(f"CASE WHEN {guard} THEN {current} ELSE ({value}) END"))
        if ast.this.name == "agent_task_queue":
            assignments = {assignment.this.name: assignment.expression for assignment in ast.expressions}
            replacements = {}
            if "trigger_comment_id" in assignments:
                context = assignments.get("context", exp.column("context", ast.this.alias_or_name)).sql(dialect="postgres")
                comment = assignments["trigger_comment_id"].sql(dialect="postgres")
                replacements["comment_thread_id"] = expression(f"COALESCE(NULLIF(({context})::jsonb->>'wakeup_id','')::uuid,comment_thread_root_id({comment}))")
            if "status" in assignments:
                status = assignments["status"].sql(dialect="postgres")
                old = exp.column("status", ast.this.alias_or_name).sql(dialect="postgres")
                for column in ("runtime_mcp_overlay", "runtime_connected_apps"):
                    value = assignments.get(column, exp.column(column, ast.this.alias_or_name)).sql(dialect="postgres")
                    replacements[column] = expression(f"CASE WHEN ({status}) IN ('completed','failed','cancelled') AND ({old}) IS DISTINCT FROM ({status}) THEN NULL ELSE ({value}) END")
            ast.set("expressions", [assignment for assignment in ast.expressions if assignment.this.name not in replacements] + [
                exp.EQ(this=exp.column(column), expression=value) for column, value in replacements.items()
            ])
        for assignment in ast.expressions:
            if column_type(assignment.this, {**aliases, "": ast.this.name}) == "jsonb":
                for param in assignment.expression.find_all(exp.Parameter):
                    bindings[int(param.this.this)] = "json"
    if isinstance(ast, exp.Update) and ast.args.get("returning") and ast.args.get("from_"):
        target_names = {ast.this.name, ast.this.alias_or_name}
        returning = ast.args["returning"]
        auxiliary = [column for column in returning.find_all(exp.Column) if column.table and column.table not in target_names]
        if auxiliary:
            primary = next(constraint["definition"] for constraint in CATALOG["constraints"]
                           if constraint["table_name"] == ast.this.name and constraint["type"] == "p")
            keys = {name.strip().strip('"') for name in re.search(r"\((.*)\)", primary).group(1).split(",")}
            matches, covered = [], set()
            for equality in ast.args["where"].find_all(exp.EQ):
                if equality.find_ancestor(exp.Select) is not None:
                    continue
                columns = list(equality.find_all(exp.Column))
                owned = {column.name for column in columns if column.table in target_names and column.name in keys}
                if owned and any(column.table and column.table not in target_names for column in columns):
                    match = equality.copy()
                    for column in match.find_all(exp.Column):
                        if column.table in target_names:
                            column.set("table", exp.to_identifier(ast.this.name))
                    matches.append(match)
                    covered.update(owned)
            if covered != keys:
                raise ValueError("auxiliary RETURNING requires a complete immutable primary-key join")
            for value in list(returning.expressions):
                name = value.alias_or_name
                result = value.copy()
                changed = False
                for column in list(result.find_all(exp.Column)):
                    if column.table and column.table not in target_names:
                        lookup = exp.select(column.copy()).from_(ast.args["from_"].this.copy()).where(exp.and_(*[match.copy() for match in matches]))
                        replacement = lookup.subquery()
                        if column is result:
                            result = replacement
                        else:
                            column.replace(replacement)
                        changed = True
                if changed:
                    if not isinstance(result, exp.Alias):
                        result = exp.alias_(result, name)
                    value.replace(result)
    if isinstance(ast, exp.Insert) and ast.args.get("conflict"):
        conflict = ast.args["conflict"]
        constraint = conflict.args.get("constraint")
        if constraint:
            definition = next(item["definition"] for item in CATALOG["constraints"] if item["table_name"] == target.name and item["name"] == constraint.name)
            keys = re.search(r"\((.*)\)", definition).group(1)
            conflict.set("constraint", None)
            conflict.set("conflict_keys", expression("SELECT " + keys).expressions)

    for lock in list(ast.find_all(exp.Lock)):
        lock.pop()
    for cte in ast.find_all(exp.CTE):
        with_clause = cte.parent
        if not with_clause.args.get("recursive"):
            for table in cte.this.find_all(exp.Table):
                if table.name == cte.alias and not table.db and table.name in TABLES:
                    table.set("db", exp.to_identifier("main"))
    for values in list(ast.find_all(exp.Values)):
        alias = values.args.get("alias")
        if alias and alias.columns:
            names = [col.name for col in alias.columns]
            values.set("alias", None)
            selection = exp.select(*[
                exp.alias_(exp.column("column" + str(i + 1)), name)
                for i, name in enumerate(names)
            ]).from_(values.copy())
            values.replace(selection.subquery(alias.name))

    # Set-returning array functions become SQLite's JSON table functions.
    renames = {}
    for unnest in list(ast.find_all(exp.Unnest)):
        container = unnest.parent if isinstance(unnest.parent, exp.Lateral) else unnest
        alias = container.args.get("alias") or unnest.args.get("alias")
        name = alias.name if alias else "__array"
        names = [c.name for c in alias.columns] if alias and alias.columns else [alias.name if alias else "unnest"]
        arrays = unnest.expressions
        if len(arrays) == 1:
            table = exp.Table(this=function("json_each", arrays[0].copy()), alias=exp.TableAlias(this=exp.to_identifier(name)))
            renames[(name, names[0])] = exp.column("value", name)
            if alias and not alias.columns:
                renames[("", alias.name)] = exp.column("value", name)
            if len(names) > 1:
                renames[(name, names[1])] = exp.Add(this=exp.column("key", name), expression=exp.Literal.number(1))
            if unnest.args.get("offset"):
                renames[(name, unnest.args["offset"].name)] = exp.Add(this=exp.column("key", name), expression=exp.Literal.number(1))
            container.replace(table)
        else:
            longest = arrays[0].copy()
            for array in arrays[1:]:
                longest = exp.Case().when(
                    exp.GT(this=function("json_array_length", array.copy()), expression=function("json_array_length", longest.copy())),
                    array.copy(),
                ).else_(longest)
            selection = exp.select(*[
                exp.alias_(function("json_extract", array.copy(), function("printf", exp.Literal.string("$[%d]"), exp.column("key", "__zip"))), names[i])
                for i, array in enumerate(arrays)
            ]).from_(exp.Table(this=function("json_each", longest), alias=exp.TableAlias(this=exp.to_identifier("__zip"))))
            container.replace(selection.subquery(name))
    for table in list(ast.find_all(exp.Table)):
        if isinstance(table.this, exp.ExplodingGenerateSeries):
            series = table.this
            table.set("this", function("json_each", function(
                "native_series", series.args["start"], series.args["end"],
                series.args.get("step") or exp.Literal.number(1),
            )))
            continue
        if not isinstance(table.this, exp.Anonymous):
            continue
        if table.this.name.lower() not in ("jsonb_array_elements", "jsonb_array_elements_text", "jsonb_each", "jsonb_each_text"):
            continue
        alias = table.args.get("alias")
        name = alias.name if alias else table.this.name.lower()
        columns = alias.columns if alias else []
        is_object = "each" in table.this.name.lower()
        is_text = table.this.name.lower().endswith("_text")
        aliases[name] = {"value": "text" if is_text else "jsonb", "key": "text" if is_object else "integer"}
        defaults = ["key", "value"] if is_object else ["value"]
        def json_value(field):
            if field == "key":
                return exp.column("key", name)
            return function("native_json_element_text" if is_text else "native_json_element", exp.column("value", name), exp.column("type", name))
        renames[(name, "value")] = json_value("value")
        if not columns and not is_object:
            renames[("", name)] = json_value("value")
        for i, column in enumerate(columns):
            value = json_value(defaults[i]) if i < len(defaults) else exp.Add(this=exp.column("key", name), expression=exp.Literal.number(1))
            renames[(name, column.name)] = value
            renames[("", column.name)] = value
        table.set("this", function("json_each", *table.this.expressions))
        table.set("alias", exp.TableAlias(this=exp.to_identifier(name)))
        table.set("ordinality", None)
    for column in list(ast.find_all(exp.Column)):
        replacement = renames.get((column.table, column.name))
        if replacement is not None:
            column.replace(replacement.copy())
    for selection in list(ast.find_all(exp.Select)):
        explosions = [node for node in selection.find_all(exp.Explode) if node.find_ancestor(exp.Select) is selection]
        if explosions:
            longest = explosions[0].this.copy()
            for node in explosions[1:]:
                longest = exp.Case().when(
                    exp.GT(this=function("json_array_length", node.this.copy()), expression=function("json_array_length", longest.copy())),
                    node.this.copy(),
                ).else_(longest)
            alias = "__expanded"
            table = exp.Table(this=function("json_each", longest), alias=exp.TableAlias(this=exp.to_identifier(alias)))
            if selection.args.get("from_"):
                selection.join(table, join_type="CROSS", copy=False)
            else:
                selection.from_(table, copy=False)
            for node in explosions:
                node.replace(function("json_extract", node.this.copy(), function("printf", exp.Literal.string("$[%d]"), exp.column("key", alias))))
    port_lateral_joins(ast, aliases)
    for _ in range(3):
        for cte in ast.find_all(exp.CTE):
            fields = source_fields(exp.to_table(cte.alias), cte, ast, aliases)
            if fields:
                aliases[cte.alias] = dict(fields)
        for table in ast.find_all(exp.Table):
            if table.name in aliases and isinstance(aliases[table.name], dict):
                aliases[table.alias_or_name] = aliases[table.name]

    def transform(node):
        if isinstance(node, exp.Coalesce) and column_type(node, aliases).endswith("[]"):
            for item in [node.this, *node.expressions]:
                if isinstance(item, exp.Literal) and item.is_string and item.this == "{}":
                    item.set("this", "[]")
        if isinstance(node, exp.CurrentTimestamp) and transaction_time:
            result = exp.select("value").from_("_native_setting").where("name='__transaction_now'").subquery()
            result.meta["native_type"] = "timestamptz"
            return result
        if isinstance(node, exp.Column) and node.name == "ctid":
            return exp.column("rowid", node.table or None)
        if isinstance(node, exp.Union):
            for key in ("this", "expression"):
                if isinstance(node.args.get(key), exp.Subquery):
                    node.set(key, exp.select("*").from_(node.args[key]))
        if isinstance(node, exp.Array) and len(node.expressions) == 1 and isinstance(node.expressions[0], (exp.Select, exp.Union)):
            values = node.expressions[0].copy()
            first = values.left if isinstance(values, exp.Union) else values
            value = first.expressions[0]
            if isinstance(value, exp.Alias):
                value = value.this
            first.set("expressions", [exp.alias_(value, "__item")])
            return exp.select(function("json_group_array", exp.column("__item"))).from_(values.subquery("__array_items")).subquery()
        if isinstance(node, exp.Bracket):
            return function("native_array_at", node.this, node.expressions[0])
        if isinstance(node, exp.AtTimeZone):
            naive = column_type(node.this, aliases) in ("timestamp", "timestamp without time zone", "date")
            result = function("native_at_timezone", node.this, node.args["zone"], exp.Literal.number(1 if naive else 0))
            result.meta["native_type"] = "timestamptz" if naive else "timestamp"
            return result
        if isinstance(node, exp.Interval):
            return function("native_interval", exp.Concat(expressions=[
                node.this, exp.Literal.string(" " + node.args["unit"].name.lower()),
            ]))
        if isinstance(node, exp.MakeInterval):
            factors = {"weeks": 604800, "days": 86400, "hours": 3600, "mins": 60, "secs": 1}
            values = []
            for name, value in node.args.items():
                if value is None:
                    continue
                if isinstance(value, exp.Kwarg):
                    name, value = value.this.name.lower(), value.expression
                if name not in factors:
                    raise ValueError("unsupported make_interval unit " + name)
                values.append(exp.Mul(this=value.copy(), expression=exp.Literal.number(factors[name])))
            result = exp.Literal.number(0)
            for value in values:
                result = exp.Add(this=result, expression=value)
            return result
        if isinstance(node, exp.TimestampTrunc):
            return function("native_date_trunc", exp.Literal.string(node.args["unit"].name.lower()), node.this)
        if isinstance(node, exp.Extract) and node.this.name.lower() == "epoch":
            return function("native_epoch", node.expression)
        if isinstance(node, exp.Extract):
            return function("native_extract", exp.Literal.string(node.this.name.lower()), node.expression)
        if isinstance(node, exp.Identifier) and node.name.lower() in ("exists", "values"):
            node.set("quoted", True)
        if isinstance(node, (exp.Add, exp.Sub)):
            left, right = column_type(node.this, aliases), column_type(node.expression, aliases)
            temporal = ("timestamptz", "timestamp with time zone", "timestamp", "date")
            if left in temporal and right == "interval":
                delta = exp.Neg(this=exp.Paren(this=node.expression)) if isinstance(node, exp.Sub) else node.expression
                return function("native_dateadd", node.this, delta)
            if isinstance(node, exp.Add) and left == "interval" and right in temporal:
                return function("native_dateadd", node.expression, node.this)
            if isinstance(node, exp.Sub) and left in temporal and right in temporal:
                difference = function("native_diff", node.this, node.expression)
                return exp.Div(this=difference, expression=exp.Literal.number(86400)) if left == right == "date" else difference
            if left == "date" and isinstance(unparen(node.expression), (exp.Literal, exp.Parameter)):
                delta = exp.Mul(this=node.expression, expression=exp.Literal.number(-86400 if isinstance(node, exp.Sub) else 86400))
                return function("substr", function("native_dateadd", node.this, delta), exp.Literal.number(1), exp.Literal.number(10))
        if isinstance(node, exp.Cast):
            kind = node.to.sql(dialect="postgres").lower()
            if kind.endswith("[]") and isinstance(node.this, exp.Literal) and node.this.is_string:
                value = node.this.this
                if value.startswith("{") and value.endswith("}"):
                    import csv
                    items = next(csv.reader([value[1:-1]])) if value != "{}" else []
                    return exp.Literal.string(json.dumps(items, ensure_ascii=True))
            if kind in ("timestamp with time zone", "timestamptz", "timestamp", "timestamp without time zone"):
                result = function("native_timestamp", node.this)
                result.meta["native_type"] = kind
                return result
            if kind == "uuid":
                return function("native_uuid", node.this)
            if kind in ("jsonb", "json", "text", "pg_snapshot") or kind.endswith("[]"):
                return node.this
            if kind == "boolean":
                return function("native_bool", node.this)
            if kind == "interval":
                return function("native_interval", node.this)
            if kind in ("xid8", "oid"):
                return exp.Cast(this=node.this, to=exp.DataType.build("INTEGER"))
        if isinstance(node, exp.EQ) and isinstance(node.expression, exp.Any):
            source = unparen(node.expression.this)
            if isinstance(source, exp.Cast):
                source = source.this
            if isinstance(source, exp.Array):
                return exp.In(this=node.this, expressions=source.expressions)
            return exp.In(this=node.this, query=exp.select("value").from_(exp.Table(this=function("json_each", source))).subquery())
        if isinstance(node, exp.NEQ) and isinstance(node.expression, exp.Anonymous) and node.expression.name.lower() == "all":
            source = unparen(node.expression.expressions[0])
            if isinstance(source, exp.Cast):
                source = source.this
            if isinstance(source, exp.Array):
                return exp.Not(this=exp.In(this=node.this, expressions=source.expressions))
            return exp.Not(this=exp.In(this=node.this, query=exp.select("value").from_(exp.Table(this=function("json_each", source))).subquery()))
        if isinstance(node, exp.DPipe) and (
            column_type(node.this, aliases) in ("jsonb", "json") or column_type(node.expression, aliases) in ("jsonb", "json")
            or any(isinstance(x, exp.Anonymous) and x.name.lower().startswith("jsonb_") for x in (node.this, node.expression))
        ):
            return function("native_json_concat", node.this, node.expression)
        if isinstance(node, exp.DPipe):
            left, right = column_type(node.this, aliases), column_type(node.expression, aliases)
            if left.endswith("[]") and right.endswith("[]"):
                return function("native_array_concat", node.this, node.expression)
            if left.endswith("[]"):
                return function("native_array_append", node.this, node.expression)
            if right.endswith("[]"):
                return function("native_array_prepend", node.this, node.expression)
        if isinstance(node, exp.Sub) and column_type(node.this, aliases) == "jsonb":
            return function("native_json_delete", node.this, node.expression)
        if isinstance(node, exp.Table) and node.db == "public":
            node.set("db", None)
        if isinstance(node, exp.Anonymous):
            name = node.name.lower()
            if name in SCALAR_FUNCTIONS:
                names, body = SCALAR_FUNCTIONS[name]
                if len(names) != len(node.expressions):
                    raise ValueError("invalid argument count for " + name)
                parameters = exp.select(*[
                    exp.alias_(value.copy(), parameter)
                    for parameter, value in zip(names, node.expressions)
                ]).subquery("__native_function_args")
                return exp.select(expression(body).subquery()).from_(parameters).subquery()
            if name == "row":
                return exp.Tuple(expressions=node.expressions)
            if name == "transaction_timestamp" and transaction_time:
                result = exp.select("value").from_("_native_setting").where("name='__transaction_now'").subquery()
                result.meta["native_type"] = "timestamptz"
                return result
            if name in ("clock_timestamp", "transaction_timestamp", "statement_timestamp"):
                return function("native_now")
            if name in ("pg_advisory_xact_lock", "pg_advisory_xact_lock_shared", "pg_try_advisory_xact_lock"):
                return exp.Literal.number(1)
            if name == "current_setting":
                key = node.expressions[0]
                return exp.select("value").from_("_native_setting").where(exp.EQ(this=exp.column("name"), expression=key)).subquery()
            if name in ("jsonb_build_object", "jsonb_build_array"):
                values = []
                for i, value in enumerate(node.expressions):
                    is_value = name.endswith("array") or i % 2
                    if is_value:
                        composite = row_json(value, ast, aliases)
                        value = function("json", composite) if composite else json_argument(value, column_type(value, aliases))
                    values.append(value)
                return function("json_object" if name.endswith("object") else "json_array", *values)
            if name == "jsonb_agg":
                values = []
                for value in node.expressions:
                    raw = value.this if isinstance(value, exp.Order) else value
                    composite = row_json(raw, ast, aliases)
                    converted = function("json", composite) if composite else json_argument(raw, column_type(raw, aliases))
                    if isinstance(value, exp.Order):
                        value = value.copy()
                        value.set("this", converted)
                    else:
                        value = converted
                    values.append(value)
                return function("json_group_array", *values)
            if name == "jsonb_typeof":
                return function("native_json_typeof", *node.expressions)
            if name in ("jsonb_array_length", "array_length"):
                return function("json_array_length", node.expressions[0])
            if name == "jsonb_set":
                values = list(node.expressions)
                if isinstance(values[1], exp.Literal) and values[1].this.startswith("{"):
                    import csv
                    keys = next(csv.reader([values[1].this[1:-1]])) if values[1].this != "{}" else []
                    values[1] = exp.Array(expressions=[exp.Literal.string(key) for key in keys])
                return function("native_json_set", *values)
            if name == "to_jsonb":
                value = node.expressions[0]
                composite = row_json(value, ast, aliases)
                if composite:
                    return composite
                table_name = aliases.get(value.table if isinstance(value, exp.Column) and value.is_star else value.name, value.name)
                if isinstance(table_name, str) and table_name in TABLES:
                    prefix = value.table if isinstance(value, exp.Column) and value.is_star else value.name
                    values = []
                    for column in TABLES[table_name]:
                        col = exp.column(column["column_name"], prefix)
                        values.extend([exp.Literal.string(column["column_name"]), function("json", col) if column["type"] == "jsonb" else col])
                    return function("json_object", *values)
                return value
            if name == "cardinality":
                return function("json_array_length", *node.expressions)
            if name in ("btrim", "octet_length"):
                return function("trim" if name == "btrim" else "length", *node.expressions)
            if name == "pg_column_size":
                return function("length", exp.Cast(this=node.expressions[0], to=exp.DataType.build("BLOB")))
            if name == "date_trunc":
                return function("native_date_trunc", *node.expressions)
            if name == "pg_current_xact_id":
                return exp.select("sequence").from_("_native_transaction").where("id=1").subquery()
            if name in ("pg_visible_in_snapshot",):
                return function("native_snapshot_visible", *node.expressions)
            if name in ("pg_snapshot_xmin", "pg_snapshot_xmax"):
                return function("native_snapshot_bound", node.expressions[0], exp.Literal.number(0 if name.endswith("xmin") else 1))
            if name == "pg_current_snapshot":
                return expression("SELECT (sequence+1)||':'||(sequence+1)||':' FROM _native_transaction WHERE id=1").subquery()
        if isinstance(node, exp.Returning):
            target = ast.this
            if isinstance(target, exp.Schema):
                target = target.this
            table = target.name if isinstance(target, exp.Table) else ""
            values = []
            for value in node.expressions:
                if isinstance(value, exp.Star) or isinstance(value, exp.Column) and value.is_star:
                    values.extend(exp.column(c["column_name"]) for c in TABLES.get(table, []))
                else:
                    value = value.copy()
                    for col in value.find_all(exp.Column):
                        if isinstance(target, exp.Table) and col.table in (target.alias_or_name, target.name):
                            col.set("table", exp.to_identifier(target.name) if col.find_ancestor(exp.Select) is not None else None)
                    values.append(value)
            node.set("expressions", values)
        return node

    # Revisit newly introduced child expressions as well as the original AST.
    for _ in range(16):
        previous = ast
        ast = ast.transform(transform)
        if ast == previous:
            break
    else:
        raise ValueError("native SQL rewrite did not converge")
    if isinstance(ast, exp.Delete) and ast.args.get("using"):
        using = ast.args["using"]
        tables = using if isinstance(using, list) else [using]
        selection = exp.select(exp.Literal.number(1)).from_(tables[0])
        for table in tables[1:]:
            selection.join(table, join_type="CROSS", copy=False)
        if ast.args.get("where"):
            selection.where(ast.args["where"].this, copy=False)
        ast.set("using", None)
        ast.set("where", exp.Where(this=exp.Exists(this=selection)))
    if isinstance(ast, exp.Insert):
        if ast.args.get("conflict") and isinstance(ast.expression, exp.Select) and not ast.expression.args.get("where"):
            ast.expression.where(exp.true(), copy=False)
        target = ast.this.this if isinstance(ast.this, exp.Schema) else ast.this
        nullable = NULL_EQUAL_COLUMNS.get(target.name, set())
        conflict = ast.args.get("conflict")
        if nullable and conflict:
            conflict.set("conflict_keys", [
                function("coalesce", key, function("char", exp.Literal.number(0))) if isinstance(key, exp.Column) and key.name in nullable else key
                for key in conflict.args.get("conflict_keys", [])
            ])
    for cte in ast.find_all(exp.CTE):
        if not cte.args["alias"].columns:
            cte.meta["native_columns"] = output_columns(cte.this, ast, aliases)
    return ast, bindings


def render(ast):
    return ast.sql(dialect=NativeSQLite, unsupported_level=sqlglot.ErrorLevel.RAISE, comments=False)


def emit_plan(plan):
    if plan.get("steps") or plan.get("lock"):
        return "-- native-sqlite:" + base64.b64encode(json.dumps(plan, separators=(",", ":")).encode()).decode()
    bindings = plan.get("args")
    header = "/*native-bind:" + json.dumps(bindings, separators=(",", ":")) + "*/" if bindings else ""
    return header + plan["sql"]


def arm_blocker_statements(workspace, issue):
    return [
        f"""UPDATE issue_wakeup SET next_fire_at=clock_timestamp()
WHERE workspace_id={workspace} AND issue_id={issue} AND system_rule='blockers_done'
AND NOT issue_has_open_blockers({workspace},{issue})""",
        f"""INSERT INTO issue_wakeup
(id,workspace_id,issue_id,instruction,kind,mode,event_types,timezone,condition,condition_state,enabled,system_rule,next_fire_at)
SELECT gen_random_uuid(),{workspace},{issue},'','event','continuous',ARRAY['issue.status_changed'],'UTC',
jsonb_build_object('type','blockers_done','blockers',(
 SELECT jsonb_agg(jsonb_build_object('id',i.id,'identifier',w.issue_prefix||'-'||i.number,
 'title',i.title,'status',i.status,'via',b.via,'project_id',i.project_id,
 'private',EXISTS(SELECT 1 FROM project p WHERE p.id=i.project_id AND p.visibility='private')))
 FROM effective_issue_blocker b JOIN issue i ON i.id=b.blocker_issue_id AND i.workspace_id={workspace}
 JOIN workspace w ON w.id={workspace} WHERE b.workspace_id={workspace} AND b.issue_id={issue}
)),'',true,'blockers_done',clock_timestamp()
WHERE issue_has_open_blockers({workspace},{issue})
ON CONFLICT(issue_id,system_rule) WHERE system_rule IS NOT NULL
DO UPDATE SET condition=excluded.condition,condition_state='',next_fire_at=clock_timestamp()""",
    ]


def rollup_window_plan(start, end):
    definition = next(function["definition"] for function in CATALOG["functions"]
                      if function["name"] == "rollup_task_usage_hourly_window")
    begin = definition.index("    WITH\n")
    finish = definition.index("    DELETE FROM task_usage_hourly_dirty", begin)
    body = re.sub(r"\s+INTO v_rows\b", "", definition[begin:finish]).strip()
    start = "(" + start + ")"
    end = f"(CASE WHEN {start}>=({end}) THEN NULL ELSE ({end}) END)"
    tree = expression(body)
    for column in list(tree.find_all(exp.Column)):
        if not column.table and column.name in ("p_from", "p_to"):
            column.replace(expression(start if column.name == "p_from" else end))
    plan = compile_query(tree.sql(dialect="postgres"))
    plan["steps"].append({"name": "__native_rollup_result", "columns": ["affected"], "sql": plan["sql"]})
    cleanup, bindings = compile_ast(expression("DELETE FROM task_usage_hourly_dirty WHERE enqueued_at<" + end))
    plan["steps"].append({"name": "", "sql": render(cleanup)})
    plan.setdefault("args", {}).update(bindings)
    plan["sql"] = "SELECT affected FROM __native_rollup_result"
    return plan


def native_function_plan(ast):
    if not isinstance(ast, exp.Select) or len(ast.expressions) != 1:
        return None
    call = ast.expressions[0]
    call = call.this if isinstance(call, exp.Alias) else call
    if not isinstance(call, exp.Anonymous):
        return None
    name = call.name.lower()
    arguments = ["(" + value.sql(dialect="postgres") + ")" for value in call.expressions]
    if name == "arm_issue_blocker_wakeup":
        result = {"steps": [], "sql": "SELECT NULL", "args": {}}
        for statement in arm_blocker_statements(*arguments):
            port = compile_query(statement)
            result["steps"].extend(port.get("steps", []))
            result["steps"].append({"name": "", "sql": port["sql"]})
            result["args"].update(port.get("args", {}))
        return result
    if name == "rollup_task_usage_hourly_window":
        return rollup_window_plan(*arguments)
    if name != "rollup_task_usage_hourly":
        return None
    result = rollup_window_plan(
        "SELECT watermark_at FROM __native_rollup_bounds",
        "SELECT next_watermark FROM __native_rollup_bounds",
    )
    bounds, bindings = compile_ast(expression("""SELECT watermark_at,
LEAST(now()-interval '5 minutes',watermark_at+interval '1 day') AS next_watermark
FROM task_usage_hourly_rollup_state WHERE id=1"""))
    started, _ = compile_ast(expression("""UPDATE task_usage_hourly_rollup_state
SET last_run_started_at=now(),last_error=NULL WHERE id=1"""))
    result["steps"] = [
        {"name": "", "sql": render(started)},
        {"name": "__native_rollup_bounds", "columns": ["watermark_at", "next_watermark"], "sql": render(bounds)},
        *result["steps"],
    ]
    finished, _ = compile_ast(expression("""UPDATE task_usage_hourly_rollup_state SET
watermark_at=CASE WHEN watermark_at<(SELECT next_watermark FROM __native_rollup_bounds)
 THEN (SELECT next_watermark FROM __native_rollup_bounds) ELSE watermark_at END,
last_run_finished_at=now(),last_run_rows=(SELECT affected FROM __native_rollup_result) WHERE id=1"""))
    prune, _ = compile_ast(expression("DELETE FROM task_usage_hourly_dirty WHERE enqueued_at<now()-interval '7 days'"))
    result["steps"].extend([{"name": "", "sql": render(finished)}, {"name": "", "sql": render(prune)}])
    result.setdefault("args", {}).update(bindings)
    return result


def compile_query(sql):
    if re.match(r"\s*-- name:\s*HealIssueCounter\b", sql):
        return {
            "steps": [
                {"name": "__native_counter_snapshot", "columns": ["id", "previous_counter", "max_number"],
                 "sql": "SELECT w.id,w.issue_counter AS previous_counter,COALESCE((SELECT MAX(i.number) FROM issue i WHERE i.workspace_id=w.id),0) AS max_number FROM workspace w WHERE w.id=?1"},
                {"name": "__native_counter_updated", "columns": ["issue_counter"],
                 "sql": "UPDATE workspace SET issue_counter=(SELECT max_number FROM __native_counter_snapshot) WHERE id=?1 AND issue_counter<(SELECT max_number FROM __native_counter_snapshot) RETURNING issue_counter"},
            ],
            "sql": "SELECT u.issue_counter,s.previous_counter,s.max_number FROM __native_counter_updated u CROSS JOIN __native_counter_snapshot s",
        }
    if re.match(r"\s*SET\b", sql, re.I):
        setting = re.match(r"\s*SET\s+(?:LOCAL\s+)?(multica\.[a-z0-9_]+)\s*(?:=|TO)\s*(.*?)\s*$", sql, re.I | re.S)
        if setting:
            value = setting.group(2)
            if value.lower() in ("on", "off"):
                value = "'" + value + "'"
            write = "INSERT INTO _native_setting(name,value) VALUES(" + "'" + setting.group(1) + "'," + value + ") ON CONFLICT(name) DO UPDATE SET value=excluded.value"
            return {"steps": [{"name": "", "sql": render(compile_ast(expression(write))[0])}], "sql": "SELECT 1"}
        return {"sql": "SELECT 1", "steps": []}
    ast = expression(sql)
    native = native_function_plan(ast)
    if native is not None:
        return native
    if isinstance(ast, exp.Select) and len(ast.expressions) == 1:
        call = ast.expressions[0]
        call = call.this if isinstance(call, exp.Alias) else call
        actions = {"pg_advisory_lock": "lock", "pg_try_advisory_lock": "try", "pg_advisory_unlock": "unlock"}
        if isinstance(call, exp.Anonymous) and call.name.lower() in actions:
            key = exp.select(*[value.copy() for value in call.expressions])
            return {"sql": "", "steps": [], "lock": {"action": actions[call.name.lower()], "sql": render(compile_ast(key)[0])}}
    if isinstance(ast, (exp.Set, exp.Show)):
        return {"sql": "SELECT 1", "steps": []}
    steps = []
    for call in list(ast.find_all(exp.Anonymous)):
        if call.name.lower() != "set_config":
            continue
        args = call.expressions
        if not isinstance(args[2], exp.Boolean) or not args[2].this:
            raise ValueError("native settings must be transaction-scoped")
        write = exp.insert(exp.select(args[0].copy(), args[1].copy()), "_native_setting", columns=["name", "value"], overwrite=False)
        steps.append({"name": "", "sql": render(compile_ast(write)[0]) + " ON CONFLICT(name) DO UPDATE SET value=excluded.value"})
        call.replace(args[1].copy())
    ast, bindings = compile_ast(ast)
    system_columns = [col for col in ast.find_all(exp.Column) if col.name == "xmax"]
    if system_columns:
        target = ast.this
        values = dict(zip([col.name for col in target.expressions], ast.expression.expressions[0].expressions))
        conflict = ast.args["conflict"]
        predicate = None
        for key in conflict.args["conflict_keys"]:
            value = key.transform(lambda part: values[part.name].copy() if isinstance(part, exp.Column) else part)
            equality = exp.EQ(this=key.copy(), expression=value)
            predicate = equality if predicate is None else exp.and_(predicate, equality)
        if conflict.args.get("index_predicate"):
            predicate = exp.and_(predicate, conflict.args["index_predicate"].this.copy())
        snapshot = exp.select(exp.alias_(exp.Literal.number(1), "present")).from_(target.this.copy()).where(predicate)
        steps.append({"name": "__native_existing", "columns": ["present"], "sql": render(snapshot)})
        for column in system_columns:
            column.replace(exp.Case().when(exp.Exists(this=exp.select("1").from_("__native_existing")), exp.Literal.number(1)).else_(exp.Literal.number(0)))
    with_clause = ast.args.get("with_")
    if with_clause and any(isinstance(cte.this, (exp.Insert, exp.Update, exp.Delete)) for cte in with_clause.expressions):
        ast.set("with_", None)
        for cte in with_clause.expressions:
            statement = cte.this.copy()
            if with_clause.args.get("recursive") and any(t.name == cte.alias for t in statement.find_all(exp.Table)):
                statement = exp.select("*").from_(cte.alias).with_(cte.alias, as_=statement, recursive=True)
                statement.args["with_"].expressions[0].set("alias", cte.args["alias"].copy())
            steps.append({
                "name": "" if isinstance(cte.this, (exp.Insert, exp.Update, exp.Delete)) and cte.this.args.get("returning") is None else cte.alias,
                "columns": [c.name for c in cte.args["alias"].columns] or cte.meta.get("native_columns", []),
                "sql": render(statement),
            })
    return {"steps": steps, "sql": render(ast), "args": bindings}


FORMAT_SPECIFIER = re.compile(r"%(?:\[[0-9]+\])?[-+#0 ]*(?:[0-9]+)?(?:\.[0-9]+)?[sdv]")


def compile_template(sql):
    if sql in ("SET LOCAL statement_timeout = %d", "SET LOCAL statement_timeout = '%dms'"):
        return "native:statement-timeout:%d"
    if sql in ("SET LOCAL work_mem = '%s'", "SET LOCAL lock_timeout = %d"):
        return "/*native-noop*/SELECT 1"
    replacements = []
    next_argument = 1

    def protect(match):
        nonlocal next_argument
        if match.group() == "%%":
            return "%%"
        index = len(replacements)
        marker = str(9000000000 + index) if match.group().endswith("d") else "__native_format_" + str(index)
        positional = re.match(r"%\[([0-9]+)\](.*)", match.group())
        argument = int(positional.group(1)) if positional else next_argument
        suffix = positional.group(2) if positional else match.group()[1:]
        next_argument = argument + 1
        replacements.append((marker, "%[" + str(argument) + "]" + suffix))
        return marker

    protected = re.sub(r"%%|" + FORMAT_SPECIFIER.pattern, protect, sql)
    cte_markers = set()

    def cte_placeholder(match):
        marker = match.group(2)
        cte_markers.add(marker)
        return match.group(1) + marker + " AS (SELECT 1)"

    protected = re.sub(r"(?i)(\bWITH\s+(?:RECURSIVE\s+)?)(__native_format_[0-9]+)", cte_placeholder, protected)
    protected = re.sub(r"(,\s*)(__native_format_[0-9]+)(?=\s*(?:,|SELECT\b))", cte_placeholder, protected)
    case_markers = set()

    def case_placeholder(match):
        marker = match.group(1)
        case_markers.add(marker)
        return "CASE WHEN TRUE THEN '" + marker + "'"

    protected = re.sub(r"\bCASE\s+(__native_format_[0-9]+)(?=\s+ELSE)", case_placeholder, protected)
    protected = re.sub(
        r"('(?:__native_format_[0-9]+)')(__native_format_[0-9]+)(?=\s+END\b)",
        lambda match: match.group(1) + " WHEN TRUE THEN '" + match.group(2) + "'",
        protected,
    )
    optional_markers = set()
    def optional_cte(match):
        optional_markers.add(match.group(1))
        return "), " + match.group(1) + " AS (SELECT 1)"
    protected = re.sub(r"\)\s*(__native_format_[0-9]+)(?=\s*,)", optional_cte, protected)
    head_marker = None
    head = re.match(r"^(__native_format_[0-9]+)(?=[a-z_][a-z_0-9]*\s+AS\b)", protected, re.I)
    if head:
        head_marker = head.group(1)
        protected = "WITH " + head_marker + " AS (SELECT 1), " + protected[len(head_marker):]

    def restore(value):
        if isinstance(value, str):
            for marker, specifier in replacements:
                for label in (identifier(marker), marker):
                    if marker == head_marker:
                        value = value.replace("WITH " + label + " AS (SELECT 1), ", specifier)
                    elif marker in optional_markers:
                        value = value.replace(", " + label + " AS (SELECT 1)", specifier)
                    elif marker in cte_markers:
                        value = value.replace(label + " AS (SELECT 1)", specifier)
                    elif marker in case_markers:
                        value = value.replace("WHEN TRUE THEN '" + marker + "'", specifier)
                    value = value.replace(label, specifier)
            return value
        if isinstance(value, list):
            return [restore(item) for item in value]
        if isinstance(value, dict):
            return {restore(str(key)): restore(item) for key, item in value.items()}
        return value
    try:
        plan = compile_query(protected)
        if plan.get("steps"):
            return emit_plan(restore(plan))
    except Exception:
        pass
    return restore(compile_fragment(protected))


def compile_fragment(sql):
    leading = sql[:len(sql) - len(sql.lstrip())]
    trailing = sql[len(sql.rstrip()):]
    body = sql.strip()
    if not body:
        return sql
    attempts = [(body, "query")]
    upper = body.upper()
    if upper.startswith(("AND ", "OR ")):
        attempts.append(("SELECT 1 WHERE TRUE " + body, "condition"))
    elif upper.startswith(("WHERE ", "FROM ", "ORDER BY ", "GROUP BY ", "LIMIT ", "OFFSET ")):
        attempts.append(("SELECT 1 " + body, "clause"))
    else:
        attempts.append(("SELECT " + body, "expression"))
    if upper.startswith("WHEN "):
        attempts.append(("SELECT CASE " + body + " ELSE NULL END", "when"))
    cte_fragment = re.match(r"^(,\s*)?[a-z_][a-z_0-9]*\s+AS\s+(?:(?:NOT\s+)?MATERIALIZED\s+)?\(", body, re.I)
    if cte_fragment:
        prefix = "WITH " + (body[1:] if body.startswith(",") else body)
        attempts.append((prefix + (" __native_tail_cte AS (SELECT 1)" if body.endswith(",") else "") + " SELECT 1", "cte_comma" if body.startswith(",") else "cte"))
    if upper.startswith("WITH "):
        attempts.append((body + (" __native_tail_cte AS (SELECT 1)" if body.endswith(",") else "") + " SELECT 1", "with_definition"))
    tail = body
    open_string = bool(re.search(r"=\s*'$", tail))
    if open_string:
        tail += "__native_open_string'"
    else:
        tail += " __native_tail"
    unquoted = re.sub(r"'(?:[^']|'')*'", "", tail)
    closing = max(0, unquoted.count("(") - unquoted.count(")"))
    tail += ")" * closing
    attempts.append((tail, "tail_string" if open_string else "tail"))
    errors = []
    for candidate, kind in attempts:
        try:
            query = compile_query(candidate)
            if query["steps"]:
                raise ValueError("a formatted SQL fragment cannot contain a materialized mutation")
            result = query["sql"]
            if kind == "expression":
                result = result[len("SELECT "):]
            elif kind == "condition":
                result = result[len("SELECT 1 WHERE TRUE "):]
            elif kind == "clause":
                result = result[len("SELECT 1 "):]
            elif kind == "when":
                result = result[len("SELECT CASE "):-len(" ELSE NULL END")]
            elif kind in ("cte", "cte_comma"):
                result = result[len("WITH "):-len(" SELECT 1")]
                result = result.removesuffix("__native_tail_cte AS (SELECT 1)")
                if kind == "cte_comma":
                    result = ", " + result
            elif kind == "with_definition":
                result = result[:-len(" SELECT 1")].removesuffix("__native_tail_cte AS (SELECT 1)")
            elif kind in ("tail", "tail_string"):
                if closing:
                    result = result[:-closing]
                if kind == "tail_string":
                    result = result.removesuffix("__native_open_string'")
                else:
                    result = result.removesuffix("__native_tail")
            query["sql"] = result
            return leading + ("/*native-fragment*/" if kind != "query" else "") + emit_plan(query) + trailing
        except Exception as error:
            errors.append(error)
    # Incomplete concatenation boundaries contain no database-specific syntax.
    if body in ("::text", "::uuid"):
        return ""
    if body == "::numeric":
        return " + 0.0"
    if not re.search(r"::|\b(?:ILIKE|ANY|ALL)\s*\(|\bILIKE\b|\bARRAY\s*\[", body, re.I):
        parts = re.split(r"('(?:[^']|'')*')", sql)
        for index in range(0, len(parts), 2):
            parts[index] = re.sub(r"\$([0-9]+)", r"?\1", parts[index])
        return "".join(parts)
    raise errors[0]


def schema(output):
    statements = [
        "CREATE TABLE _native_setting(name TEXT PRIMARY KEY, value TEXT) STRICT;",
        "CREATE TABLE _native_transaction(id INTEGER PRIMARY KEY CHECK(id=1), sequence INTEGER NOT NULL) STRICT; INSERT INTO _native_transaction VALUES(1,0);",
        "CREATE TABLE _native_schema(version INTEGER PRIMARY KEY, checksum TEXT NOT NULL) STRICT;",
        "CREATE TABLE _native_function(name TEXT PRIMARY KEY, definition TEXT NOT NULL) STRICT;",
    ]
    for table, columns in TABLES.items():
        definitions = []
        for col in columns:
            kind = col["type"]
            affinity = "BLOB" if kind == "bytea" else "REAL" if kind == "double precision" else "INTEGER" if kind in ("integer", "bigint", "smallint", "boolean", "xid8") else "TEXT"
            definition = identifier(col["column_name"]) + " " + affinity
            if col["not_null"]:
                definition += " NOT NULL"
            if col["default_value"]:
                default = col["default_value"]
                if default in ("now()", "clock_timestamp()"):
                    default = "native_now()"
                elif default == "gen_random_uuid()":
                    default = "gen_random_uuid()"
                elif default == "'\\x'::bytea":
                    default = "X''"
                elif default.startswith("'{}'::") and kind.endswith("[]"):
                    default = "'[]'"
                elif default == "(now() + '7 days'::interval)":
                    default = "native_dateadd(native_now(),604800)"
                else:
                    default = render(compile_ast(expression(default), transaction_time=False)[0])
                definition += " DEFAULT (" + default + ")"
            definitions.append(definition)
        for constraint in CATALOG["constraints"]:
            if constraint["table_name"] != table:
                continue
            if constraint["type"] in ("p", "u"):
                definitions.append("CONSTRAINT " + identifier(constraint["name"]) + " " + constraint["definition"].replace("NULLS NOT DISTINCT ", ""))
            elif constraint["type"] == "c":
                definition = re.sub(r"\s+NOT VALID$", "", constraint["definition"], flags=re.I)
                check = expression("SELECT " + definition[6:]).expressions[0]
                definitions.append("CONSTRAINT " + identifier(constraint["name"]) + " CHECK (" + render(compile_ast(check, transaction_time=False)[0]) + ")")
        statements.append("CREATE TABLE " + identifier(table) + " (\n  " + ",\n  ".join(definitions) + "\n) STRICT;")
    for view in CATALOG.get("views", []):
        statements.append("CREATE VIEW " + identifier(view["name"]) + " AS " + render(compile_ast(expression(view["definition"]))[0]) + ";")
    # Unique and lookup indexes are compiled separately from PostgreSQL's
    # access-method-specific search acceleration indexes.
    for index in CATALOG["indexes"]:
        if index["primary_key"] or any(c["name"] == index["name"] and c["type"] == "u" for c in CATALOG["constraints"]):
            continue
        definition = re.sub(r" USING btree ", " ", index["definition"], flags=re.I)
        definition = re.sub(r"\s+INCLUDE\s*\([^)]*\)", "", definition, flags=re.I)
        definition = definition.replace("public.", "").replace(" NULLS NOT DISTINCT", "")
        if "NULLS NOT DISTINCT" in index["definition"]:
            for column in NULL_EQUAL_COLUMNS[index["table_name"]]:
                definition = re.sub(r"\b" + re.escape(column) + r"\b", "COALESCE(" + column + ", CHAR(0))", definition)
        if re.search(r"\bUSING (gin|gist|brin|hash)\b", definition, re.I):
            continue
        compiled = render(compile_ast(expression(definition), transaction_time=False)[0])
        compiled = re.sub(r" NULLS (FIRST|LAST)", "", compiled)
        statements.append(compiled + ";")
    statements.extend(build_triggers(CATALOG, lambda sql: render(compile_ast(expression(sql))[0]), arm_blocker_statements))
    output.write_text("\n\n".join(statements) + "\n")
    output.with_name("seeds.json").write_text(json.dumps(CATALOG["seeds"], indent=2) + "\n")
    output.with_name("types.json").write_text(json.dumps({
        table: {column["column_name"]: column["type"] for column in columns}
        for table, columns in TABLES.items()
    }, indent=2) + "\n")
    output.with_name("functions.json").write_text(json.dumps({
        name: render(compile_ast(expression(body))[0])
        for name, (_, body) in SCALAR_FUNCTIONS.items()
    }, indent=2) + "\n")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("input", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--schema", type=Path)
    args = parser.parse_args()
    if args.schema:
        schema(args.schema)
    translations = {}
    errors = []
    for item in json.loads(args.input.read_text()):
        sql = item["sql"]
        if sql in translations:
            continue
        # Diagnostic messages are not SQL, even when they start with "update".
        if not sql.startswith("-- name:") and not re.match(r"\s*(SELECT|WITH|INSERT|UPDATE\s+\w+\s+SET|DELETE|SET|SHOW)\b", sql) and not re.search(r"::|\$(?:[0-9]+|%.*d)|\bILIKE\b|\bjsonb_", sql, re.I):
            continue
        try:
            if FORMAT_SPECIFIER.search(sql):
                translations[sql] = compile_template(sql)
            elif not sql.startswith("-- name:") and not re.match(r"\s*(SELECT|WITH|INSERT|UPDATE|DELETE|SET|SHOW)\b", sql):
                translations[sql] = compile_fragment(sql)
            else:
                plan = compile_query(sql)
                translations[sql] = emit_plan(plan)
        except Exception as error:
            if not sql.startswith("-- name:"):
                try:
                    translations[sql] = compile_fragment(sql)
                    continue
                except Exception:
                    pass
            errors.append({"file": item["file"], "sql": sql, "error": str(error)})
    args.output.write_text(json.dumps(translations, indent=2) + "\n")
    args.output.with_suffix(".errors.json").write_text(json.dumps(errors, indent=2) + "\n")
    print(f"Compiled {len(translations)} query plans; {len(errors)} queries need explicit ports")


if __name__ == "__main__":
    main()
