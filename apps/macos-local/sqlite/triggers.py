"""SQLite trigger programs for the standalone database's domain side effects."""
import re


SOURCE_TASK = "NULLIF(current_setting('multica.source_task_id',true),'')::uuid"
SOURCE_AGENT = f"(SELECT agent_id FROM agent_task_queue WHERE id={SOURCE_TASK})"
ACTOR_AGENT = "CASE WHEN current_setting('multica.actor_type',true)='agent' THEN NULLIF(current_setting('multica.actor_id',true),'')::uuid END"
SOURCE_OR_ACTOR = f"COALESCE({SOURCE_AGENT},{ACTOR_AGENT})"
NOT_TEARDOWN = "current_setting('multica.workspace_teardown',true) IS DISTINCT FROM 'on'"


def closed(row):
    return f"""({row}.status IN ('done','cancelled') OR EXISTS(
SELECT 1 FROM issue_status s WHERE s.workspace_id={row}.workspace_id
AND s.key={row}.status AND s.category IN ('done','closed')))"""


def capture(issue, event_type, payload, agent=SOURCE_OR_ACTOR, task=SOURCE_TASK, key="gen_random_uuid()::text"):
    return f"""INSERT INTO issue_wakeup_receipt
(id,wakeup_id,revision,event_key,event_type,payload,coalesce_key)
SELECT gen_random_uuid(),w.id,w.revision,e.event_key,e.event_type,
e.evidence||jsonb_build_object('coalesced_count',1,'first_occurred_at',e.evidence->'occurred_at'),e.event_type
FROM (
 SELECT r.*,jsonb_build_object('event_id',r.event_key,'event_type',r.event_type,'version',1,
 'occurred_at',clock_timestamp(),'workspace_id',i.workspace_id,'issue_id',r.issue_id,
 'source_task_id',r.task_id,'agent_id',r.agent_id,
 'actor_type',COALESCE(NULLIF(current_setting('multica.actor_type',true),''),
 CASE WHEN r.agent_id IS NOT NULL THEN 'agent' ELSE 'system' END),
 'actor_id',COALESCE(NULLIF(current_setting('multica.actor_id',true),''),r.agent_id::text))||r.source_payload::jsonb AS evidence
 FROM (
  SELECT {issue} AS issue_id,{event_type} AS event_type,{key} AS event_key,
  COALESCE(({agent}),{ACTOR_AGENT}) AS agent_id,{task} AS task_id,{payload} AS source_payload LIMIT 1
 ) r JOIN issue i ON i.id=r.issue_id
 WHERE NOT {closed('i')} LIMIT 1
) e JOIN issue_wakeup w ON w.issue_id=e.issue_id AND w.enabled AND w.kind='event'
JOIN issue owner ON owner.id=e.issue_id AND owner.workspace_id=w.workspace_id
WHERE e.event_type=ANY(w.event_types)
AND (w.filter_actor_type IS NULL OR (w.filter_actor_type=e.evidence->>'actor_type' AND w.filter_actor_id::text=e.evidence->>'actor_id'))
AND (w.filter_agent_id IS NULL OR w.filter_agent_id=e.agent_id)
AND (w.filter_task_id IS NULL OR w.filter_task_id=e.task_id)
AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id)
AND NOT EXISTS(SELECT 1 FROM agent_task_queue t WHERE t.id=e.task_id AND t.context->>'wakeup_id'=w.id::text)
AND (e.event_type NOT LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NULLIF(current_setting('multica.handed_to_agent',true),'')::uuid)
AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt retained WHERE retained.wakeup_id=w.id AND retained.revision=w.revision AND retained.event_key=e.event_key)
ON CONFLICT(wakeup_id,revision,coalesce_key) WHERE processed_at IS NULL AND coalesce_key IS NOT NULL
DO UPDATE SET id=excluded.id,payload=excluded.payload||jsonb_build_object(
'coalesced_count',COALESCE((issue_wakeup_receipt.payload->>'coalesced_count')::bigint,1)+1,
'first_occurred_at',issue_wakeup_receipt.payload->'first_occurred_at')
WHERE issue_wakeup_receipt.event_key<>excluded.event_key
AND issue_wakeup_receipt.payload->>'event_id' IS DISTINCT FROM excluded.event_key"""


def graph_checks(workspace, issue):
    return [
        f"""SELECT RAISE(ABORT,'native-pg:23514:issue_blocker_cycle:Blockers cannot form a cycle (including stages)')
WHERE EXISTS(WITH RECURSIVE chain(id) AS (
SELECT blocker_issue_id FROM effective_issue_blocker WHERE workspace_id={workspace} AND issue_id={issue}
UNION SELECT b.blocker_issue_id FROM effective_issue_blocker b JOIN chain c ON b.issue_id=c.id WHERE b.workspace_id={workspace}
) SELECT 1 FROM chain WHERE id={issue})""",
        f"""SELECT RAISE(ABORT,'native-pg:23514:issue_blocker_ancestor:Parent and child issues cannot block each other')
WHERE EXISTS(WITH RECURSIVE ancestors(id) AS (
SELECT {issue} UNION SELECT i.parent_issue_id FROM issue i JOIN ancestors a ON i.id=a.id
WHERE i.workspace_id={workspace} AND i.parent_issue_id IS NOT NULL
),descendants(id) AS (
SELECT {issue} UNION SELECT i.id FROM issue i JOIN descendants d ON i.parent_issue_id=d.id WHERE i.workspace_id={workspace}
)
SELECT 1 FROM issue_blocker b JOIN ancestors a ON a.id=b.issue_id JOIN descendants d ON d.id=b.blocker_issue_id WHERE b.workspace_id={workspace}
UNION ALL
SELECT 1 FROM issue_blocker b JOIN ancestors a ON a.id=b.blocker_issue_id JOIN descendants d ON d.id=b.issue_id WHERE b.workspace_id={workspace})""",
    ]


def build(catalog, compile_sql, arm_statements):
    statements, represented = [], set()

    def trigger(source, table, operation, body, when=None, timing="AFTER"):
        represented.add(source)
        name = "_native_" + source + "_" + operation.split()[0].lower()
        condition = ""
        if when:
            condition = " WHEN " + compile_sql("SELECT " + when).removeprefix("SELECT ")
        program = ";\n".join(compile_sql(sql).rstrip(";") for sql in body)
        statements.append(f'CREATE TRIGGER "{name}" {timing} {operation} ON "{table}"{condition} BEGIN\n{program};\nEND;')

    def arm_many(targets):
        _, insert = arm_statements("__native_target.workspace_id", "__native_target.id")
        marker = "\nWHERE issue_has_open_blockers("
        insert = insert.replace(marker, f"\nFROM ({targets}) __native_target\nWHERE issue_has_open_blockers(")
        return [
            f"""UPDATE issue_wakeup SET next_fire_at=clock_timestamp() WHERE system_rule='blockers_done'
AND EXISTS(SELECT 1 FROM ({targets}) nt WHERE nt.workspace_id=issue_wakeup.workspace_id AND nt.id=issue_wakeup.issue_id
AND NOT issue_has_open_blockers(nt.workspace_id,nt.id))""",
            insert,
        ]

    # The pool's immediate writer transaction provides the graph's row-lock fence.
    represented.update(("issue_stage_graph_insert", "issue_stage_graph_update", "issue_blocker_graph_lock"))
    represented.add("data_encryption_key_no_truncate")  # SQLite has no TRUNCATE statement.
    for operation in ("UPDATE", "DELETE"):
        trigger("data_encryption_key_no_update_delete", "data_encryption_key", operation, [
            "SELECT RAISE(ABORT,'native-pg:P0001::data_encryption_key is append-only: keys are never updated or deleted')"
        ], timing="BEFORE")

    thread = "COALESCE(NULLIF(NEW.context->>'wakeup_id','')::uuid,comment_thread_root_id(NEW.trigger_comment_id))"
    for operation in ("INSERT", "UPDATE OF trigger_comment_id"):
        trigger("agent_task_comment_thread", "agent_task_queue", operation, [
            f"UPDATE agent_task_queue SET comment_thread_id={thread} WHERE id=NEW.id"
        ], when=f"NEW.comment_thread_id IS DISTINCT FROM {thread}")
    trigger("trg_clear_runtime_mcp_overlay", "agent_task_queue", "UPDATE OF status", [
        "UPDATE agent_task_queue SET runtime_mcp_overlay=NULL,runtime_connected_apps=NULL WHERE id=NEW.id"
    ], when="""NEW.status IN ('completed','failed','cancelled') AND OLD.status IS DISTINCT FROM NEW.status
AND (NEW.runtime_mcp_overlay IS NOT NULL OR NEW.runtime_connected_apps IS NOT NULL)""")
    trigger("trg_enforce_channel_message_task_context_revision", "chat_message", "UPDATE OF task_id", [
        "SELECT RAISE(IGNORE)"
    ], when="""OLD.task_id IS NULL AND NEW.task_id IS NOT NULL AND NEW.role='user' AND EXISTS(
SELECT 1 FROM agent_task_queue task WHERE task.id=NEW.task_id
AND COALESCE(NEW.channel_context_revision,1)<>COALESCE(task.channel_context_revision,1))""", timing="BEFORE")

    for entry in catalog["triggers"]:
        if entry["function_name"] != "record_search_index_change":
            continue
        table, source = entry["table_name"], entry["name"]
        operations = ("UPDATE OF content,deleted_at,issue_id,created_at",) if "update_search" in source else ("INSERT", "DELETE", "UPDATE") if table != "comment" else ("INSERT", "DELETE")
        for operation in operations:
            row = "OLD" if operation == "DELETE" else "NEW"
            trigger(source, table, operation, [f"""INSERT INTO search_index_change
(entity_type,entity_id,workspace_id,change_xid,changed_at)
VALUES('{table}',{row}.id,{row}.workspace_id,pg_current_xact_id(),now())
ON CONFLICT(entity_type,entity_id) DO UPDATE SET workspace_id=excluded.workspace_id,change_xid=excluded.change_xid,changed_at=excluded.changed_at"""],
                    when=NOT_TEARDOWN)

    for operation in ("INSERT", "UPDATE OF enabled,issue_id,workspace_id"):
        changed = "" if operation == "INSERT" else " AND NOT (OLD.enabled AND OLD.issue_id=NEW.issue_id AND OLD.workspace_id=NEW.workspace_id)"
        trigger("guard_issue_wakeup_capacity", "issue_wakeup", operation, [
            """SELECT RAISE(ABORT,'native-pg:23514:issue_wakeup_active_limit:An issue can have at most 32 enabled wakeups')
WHERE (SELECT count(*) FROM issue_wakeup WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.issue_id AND enabled AND system_rule IS NULL AND id<>NEW.id)>=32""",
            """SELECT RAISE(ABORT,'native-pg:23514:issue_wakeup_active_limit:A workspace can have at most 1000 enabled wakeups')
WHERE (SELECT count(*) FROM issue_wakeup WHERE workspace_id=NEW.workspace_id AND enabled AND system_rule IS NULL AND id<>NEW.id)>=1000""",
        ], when="NEW.enabled AND NEW.system_rule IS NULL" + changed, timing="BEFORE")

    def child_event(row, kind, condition="TRUE"):
        return f"""INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id)
SELECT {row}.workspace_id,{row}.parent_issue_id,{row}.id,'{kind}',{SOURCE_TASK} WHERE {condition}"""

    trigger("issue_child_event_insert", "issue", "INSERT", [child_event("NEW", "attached")], when="NEW.parent_issue_id IS NOT NULL")
    parent_changed = "OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id"
    same_parent = "OLD.parent_issue_id IS NOT DISTINCT FROM NEW.parent_issue_id AND NEW.parent_issue_id IS NOT NULL"
    trigger("issue_child_event_update", "issue", "UPDATE OF status,parent_issue_id,stage", [
        child_event("OLD", "detached", parent_changed + " AND OLD.parent_issue_id IS NOT NULL"),
        child_event("NEW", "attached", parent_changed + " AND NEW.parent_issue_id IS NOT NULL"),
        child_event("NEW", "closed", f"{same_parent} AND OLD.status IS DISTINCT FROM NEW.status AND {closed('NEW')} AND NOT {closed('OLD')}"),
        child_event("NEW", "reopened", f"{same_parent} AND OLD.status IS DISTINCT FROM NEW.status AND {closed('OLD')} AND NOT {closed('NEW')}"),
        child_event("NEW", "restaged", same_parent + " AND OLD.stage IS DISTINCT FROM NEW.stage"),
    ])
    trigger("issue_child_event_delete", "issue", "DELETE", [
        child_event("OLD", "detached"),
        *arm_many("SELECT workspace_id,id FROM issue WHERE workspace_id=OLD.workspace_id AND parent_issue_id=OLD.parent_issue_id AND stage IS NOT NULL"),
    ], when="OLD.parent_issue_id IS NOT NULL AND EXISTS(SELECT 1 FROM issue WHERE id=OLD.parent_issue_id AND workspace_id=OLD.workspace_id)")
    for operation in ("INSERT", "UPDATE OF status,parent_issue_id,stage"):
        previous = "NULL" if operation == "INSERT" else "OLD.parent_issue_id"
        changed = "NEW.parent_issue_id IS NOT NULL" if operation == "INSERT" else "OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id OR OLD.stage IS DISTINCT FROM NEW.stage OR OLD.status IS DISTINCT FROM NEW.status"
        targets = f"""SELECT NEW.workspace_id AS workspace_id,NEW.id AS id UNION
SELECT workspace_id,issue_id FROM issue_blocker WHERE workspace_id=NEW.workspace_id AND blocker_issue_id=NEW.id UNION
SELECT workspace_id,id FROM issue WHERE workspace_id=NEW.workspace_id AND stage IS NOT NULL
AND (parent_issue_id=NEW.parent_issue_id OR parent_issue_id={previous})"""
        trigger("issue_stage_blockers", "issue", operation,
                [*graph_checks("NEW.workspace_id", "NEW.id"), *arm_many(targets)], when=changed)
    for operation in ("INSERT", "UPDATE", "DELETE"):
        row = "OLD" if operation == "DELETE" else "NEW"
        trigger("issue_blocker_change", "issue_blocker", operation, [
            *(graph_checks(row + ".workspace_id", row + ".issue_id") if operation != "DELETE" else []),
            *arm_statements(row + ".workspace_id", row + ".issue_id"),
        ])

    task_event = "CASE NEW.status WHEN 'running' THEN 'task.started' ELSE 'task.'||NEW.status END"
    task_key = "CASE WHEN NEW.status IN ('completed','failed','cancelled') THEN NEW.id::text||':'||NEW.status ELSE gen_random_uuid()::text END"
    for operation in ("INSERT", "UPDATE OF status"):
        old_status = "NULL" if operation == "INSERT" else "OLD.status"
        trigger("capture_task_wakeup", "agent_task_queue", operation, [
            capture("NEW.issue_id", task_event,
                    f"jsonb_build_object('task_id',NEW.id,'agent_id',NEW.agent_id,'status',NEW.status,'previous_status',{old_status},'retry_of_task_id',NEW.retry_of_task_id,'rerun_of_task_id',NEW.rerun_of_task_id)",
                    agent="NEW.agent_id", task="NEW.id", key=task_key)
        ], when="NEW.issue_id IS NOT NULL AND NEW.status IN ('queued','deferred','dispatched','running','waiting_local_directory','completed','failed','cancelled')" + ("" if operation == "INSERT" else " AND OLD.status IS DISTINCT FROM NEW.status"))

    for operation in ("INSERT", "UPDATE", "DELETE"):
        row = "OLD" if operation == "DELETE" else "NEW"
        if operation == "INSERT":
            event_type, condition = "'comment.created'", "TRUE"
            task = f"COALESCE({SOURCE_TASK},NEW.source_task_id)"
            agent = f"COALESCE((SELECT agent_id FROM agent_task_queue WHERE id={task}),CASE WHEN NEW.author_type='agent' THEN NEW.author_id END)"
        elif operation == "DELETE":
            event_type, condition = "'comment.deleted'", "OLD.deleted_at IS NULL"
            task, agent = SOURCE_TASK, SOURCE_OR_ACTOR
        else:
            event_type = """CASE WHEN OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL THEN 'comment.deleted'
WHEN OLD.resolved_at IS NULL AND NEW.resolved_at IS NOT NULL THEN 'comment.resolved'
WHEN OLD.resolved_at IS NOT NULL AND NEW.resolved_at IS NULL THEN 'comment.unresolved'
ELSE 'comment.updated' END"""
            condition = """(OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) OR
(NEW.deleted_at IS NULL AND (OLD.resolved_at IS DISTINCT FROM NEW.resolved_at OR OLD.content IS DISTINCT FROM NEW.content))"""
            task, agent = SOURCE_TASK, SOURCE_OR_ACTOR
        payload = f"jsonb_build_object('comment_id',{row}.id,'parent_comment_id',{row}.parent_id,'thread_id',COALESCE(comment_thread_root_id({row}.parent_id),{row}.id),'author_type',{row}.author_type,'author_id',{row}.author_id)"
        if operation == "INSERT":
            payload += "||jsonb_build_object('actor_type',NEW.author_type,'actor_id',NEW.author_id)"
        trigger("capture_comment_wakeup", "comment", operation, [
            capture(row + ".issue_id", event_type, payload, agent=agent, task=task)
        ], when=condition)

    for operation in ("INSERT", "DELETE"):
        row, action = ("NEW", "added") if operation == "INSERT" else ("OLD", "removed")
        trigger("capture_issue_label_wakeup", "issue_to_label", operation, [
            capture(row + ".issue_id", "'issue.labels_changed'",
                    f"jsonb_build_object('label_id',{row}.label_id,'action','{action}')")
        ])
        for table in ("comment_reaction", "issue_reaction"):
            target_type = "comment" if table == "comment_reaction" else "issue"
            target = row + (".comment_id" if target_type == "comment" else ".issue_id")
            issue = f"(SELECT issue_id FROM comment WHERE id={target} AND workspace_id={row}.workspace_id)" if target_type == "comment" else target
            payload = f"jsonb_build_object('reaction_id',{row}.id,'target_type','{target_type}','target_id',{target},'emoji',{row}.emoji,'reaction_actor_type',{row}.actor_type,'reaction_actor_id',{row}.actor_id)"
            agent = SOURCE_AGENT
            if operation == "INSERT":
                payload += f"||jsonb_build_object('actor_type',{row}.actor_type,'actor_id',{row}.actor_id)"
                agent = f"CASE WHEN {SOURCE_TASK} IS NOT NULL THEN {SOURCE_AGENT} WHEN {row}.actor_type='agent' THEN {row}.actor_id END"
            source = "capture_comment_reaction_wakeup" if target_type == "comment" else "capture_issue_reaction_wakeup"
            trigger(source, table, operation, [capture(issue, "'reaction." + action + "'", payload, agent=agent)])

    issue_fields = (
        "title", "description", "status", "priority", "assignee_type", "assignee_id",
        "parent_issue_id", "project_id", "due_date", "start_date", "stage", "properties",
        "metadata", "acceptance_criteria", "context_refs", "triage_state",
    )
    field_changes = " OR ".join(f"OLD.{field} IS DISTINCT FROM NEW.{field}" for field in issue_fields)
    field_values = ",".join(f"('{field}',OLD.{field} IS DISTINCT FROM NEW.{field})" for field in issue_fields)
    changed_fields = f"(SELECT jsonb_agg(k ORDER BY k) FROM (VALUES {field_values}) changes(k,changed) WHERE changed)"
    body = [capture("NEW.id", "'issue.updated'", f"jsonb_build_object('changed_fields',{changed_fields})")]
    for field, event_type in (
        ("status", "status_changed"), ("assignee_id", "assignee_changed"),
        ("parent_issue_id", "parent_changed"), ("project_id", "project_changed"),
        ("properties", "properties_changed"), ("metadata", "metadata_changed"),
    ):
        if field in ("properties", "metadata"):
            keys = f"""(SELECT jsonb_agg(k ORDER BY k) FROM (
SELECT key AS k FROM jsonb_each(OLD.{field}) UNION SELECT key AS k FROM jsonb_each(NEW.{field})
) keys WHERE OLD.{field}->k IS DISTINCT FROM NEW.{field}->k)"""
            payload = f"jsonb_build_object('changed_fields',{keys})"
        elif field == "status":
            payload = """jsonb_build_object('previous_status',OLD.status,'status',NEW.status,
'previous_category',(SELECT category FROM issue_status WHERE workspace_id=OLD.workspace_id AND key=OLD.status),
'category',(SELECT category FROM issue_status WHERE workspace_id=NEW.workspace_id AND key=NEW.status))"""
        elif field == "assignee_id":
            payload = """jsonb_build_object('previous_assignee_id',OLD.assignee_id,'assignee_id',NEW.assignee_id,
'previous_assignee_type',OLD.assignee_type,'assignee_type',NEW.assignee_type)"""
        else:
            payload = f"jsonb_build_object('previous_{field}',OLD.{field},'{field}',NEW.{field})"
        condition = f"OLD.{field} IS DISTINCT FROM NEW.{field}"
        if field == "assignee_id":
            condition += " OR OLD.assignee_type IS DISTINCT FROM NEW.assignee_type"
        statement = capture("NEW.id", "'issue." + event_type + "'", payload)
        statement = statement.replace("\nWHERE e.event_type=", "\nWHERE (" + condition + ") AND e.event_type=")
        body.append(statement)
    trigger("capture_issue_collaboration_wakeup", "issue", "UPDATE", body, when="(" + field_changes + ") AND EXISTS(SELECT 1 FROM issue_wakeup WHERE issue_id=NEW.id AND enabled AND kind='event')")

    for operation in ("INSERT", "DELETE", "UPDATE OF issue_id,comment_id"):
        body = []
        rows = ("NEW",) if operation == "INSERT" else ("OLD",) if operation == "DELETE" else ("OLD", "NEW")
        for row in rows:
            issue = f"CASE WHEN {row}.comment_id IS NOT NULL THEN (SELECT issue_id FROM comment WHERE id={row}.comment_id AND workspace_id={row}.workspace_id) ELSE {row}.issue_id END"
            payload = f"jsonb_build_object('attachment_id',{row}.id,'target_type',CASE WHEN {row}.comment_id IS NOT NULL THEN 'comment' ELSE 'issue' END,'target_id',COALESCE({row}.comment_id,{row}.issue_id))"
            statement = capture(issue, "'attachment." + ("detached" if row == "OLD" else "attached") + "'", payload)
            statement = statement.replace("\nWHERE e.event_type=", f"\nWHERE {row}.source_context_id IS NULL AND {row}.chat_session_id IS NULL AND e.event_type=")
            body.append(statement)
        condition = None if operation in ("INSERT", "DELETE") else "COALESCE(OLD.comment_id,OLD.issue_id) IS DISTINCT FROM COALESCE(NEW.comment_id,NEW.issue_id)"
        trigger("capture_attachment_wakeup", "attachment", operation, body, when=condition)

    functions = {function["name"]: function["definition"] for function in catalog["functions"]}

    def inserts(function, table):
        return [statement.rstrip(";") for statement in re.findall(r"INSERT INTO\s+" + table + r"\b[\s\S]+?;", functions[function], re.I)]

    def guarded_insert(statement, condition):
        return re.sub(r"(\s+ON\s+CONFLICT\b)", " AND (" + condition + r")\1", statement, count=1, flags=re.I)

    old, new, deleted = inserts("enqueue_task_usage_hourly_dirty_for_atq", "task_usage_hourly_dirty")
    trigger("trg_atq_dirty_hourly", "agent_task_queue", "UPDATE OF runtime_id,issue_id,squad_id,usage_squad_id", [
        guarded_insert(old, "OLD.runtime_id IS NOT NULL"),
        guarded_insert(new, "NEW.runtime_id IS NOT NULL"),
    ], when=NOT_TEARDOWN + """ AND (OLD.runtime_id IS DISTINCT FROM NEW.runtime_id OR OLD.issue_id IS DISTINCT FROM NEW.issue_id
OR COALESCE(OLD.usage_squad_id,OLD.squad_id) IS DISTINCT FROM COALESCE(NEW.usage_squad_id,NEW.squad_id))""", timing="BEFORE")
    trigger("trg_atq_dirty_hourly", "agent_task_queue", "DELETE", [
        guarded_insert(deleted, "OLD.runtime_id IS NOT NULL")
    ], when=NOT_TEARDOWN, timing="BEFORE")
    trigger("trg_issue_delete_dirty_hourly", "issue", "DELETE",
            inserts("enqueue_task_usage_hourly_dirty_for_issue_delete", "task_usage_hourly_dirty"), when=NOT_TEARDOWN, timing="BEFORE")
    trigger("trg_issue_project_dirty_hourly", "issue", "UPDATE OF project_id",
            inserts("enqueue_task_usage_hourly_dirty_for_issue_project", "task_usage_hourly_dirty"),
            when="OLD.project_id IS DISTINCT FROM NEW.project_id", timing="BEFORE")
    trigger("trg_tu_dirty_hourly", "task_usage", "DELETE",
            inserts("enqueue_task_usage_hourly_dirty_for_tu", "task_usage_hourly_dirty"), when=NOT_TEARDOWN, timing="BEFORE")

    identity, = inserts("mirror_dingtalk_group_presence_bot_identity", "dingtalk_bot_identity")
    for operation in ("INSERT", "UPDATE OF bot_name,bot_identity_issue"):
        trigger("mirror_dingtalk_group_presence_bot_identity", "dingtalk_group_presence", operation, [identity], when="""NOT (NEW.bot_name='' AND NEW.bot_identity_issue='') AND NOT EXISTS(
SELECT 1 FROM dingtalk_bot_identity identity WHERE identity.installation_id=NEW.installation_id AND identity.workspace_id=NEW.workspace_id
AND identity.bot_name=NEW.bot_name AND identity.bot_identity_issue=NEW.bot_identity_issue)""")
    presence, = inserts("mirror_legacy_dingtalk_group_route_presence", "dingtalk_group_presence")
    for operation in ("INSERT", "UPDATE"):
        activity = "TRUE" if operation == "INSERT" else "(NEW.revision=OLD.revision)"
        trigger("mirror_legacy_dingtalk_group_route_presence", "dingtalk_group_route", operation,
                [re.sub(r"\bis_activity\b", activity, presence)])

    expected = {entry["name"] for entry in catalog["triggers"]}
    missing = expected - represented
    if missing:
        raise ValueError("native trigger ports are incomplete: " + ", ".join(sorted(missing)))
    return statements
