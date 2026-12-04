"""Native source ports for runtime-composed SQL and database introspection."""
from pathlib import Path


def apply(source: Path):
    for filename in ("issue.go", "issue_table_query.go", "issue_table_rows.go", "issue_table_group.go"):
        file = source / "internal/handler" / filename
        file.write_text(file.read_text().replace('"$" + strconv.Itoa(', '"?" + strconv.Itoa('))

    def replace(relative, before, after):
        filename = source / relative
        text = filename.read_text()
        if text.count(before) != 1:
            raise RuntimeError("native SQL port no longer matches: " + relative)
        filename.write_text(text.replace(before, after))

    relative = "internal/handler/issue_table_facets.go"
    replace(relative, '''\tmarkerCases := make([]string, 0, len(facets))
\tvalueCases := make([]string, 0, len(facets))
\tgroupingSets := make([]string, 0, len(facets)+1)''',
            "\tselections := make([]string, 0, len(facets)+1)")
    replace(relative, '''\t\tmarkerCases = append(markerCases, fmt.Sprintf("WHEN GROUPING(%s) = 0 THEN '%s'", expression, identity))
\t\tvalueCases = append(valueCases, fmt.Sprintf("WHEN GROUPING(%s) = 0 THEN (%s)::text", expression, expression))
\t\tgroupingSets = append(groupingSets, "("+expression+")")''',
            '''\t\tselections = append(selections, fmt.Sprintf(
\t\t\t"SELECT '%s', (%s)::text, COUNT(*)::bigint FROM issue i WHERE %s GROUP BY %s",
\t\t\tidentity, expression, base.where, expression))''')
    replace(relative, '\t\tgroupingSets = append(groupingSets, "()")',
            '''\t\tselections = append(selections, fmt.Sprintf(
\t\t\t"SELECT '__total__', '', COUNT(*)::bigint FROM issue i WHERE %s", base.where))''')
    replace(relative, '''\tquery := fmt.Sprintf(`SELECT CASE %s ELSE '__total__' END,
       CASE %s ELSE '' END,
       COUNT(*)::bigint
FROM issue i
WHERE %s
GROUP BY GROUPING SETS (%s)`, strings.Join(markerCases, " "), strings.Join(valueCases, " "), base.where, strings.Join(groupingSets, ", "))''',
            '''\tif len(selections) == 0 {
\t\treturn responses, 0, true
\t}
\tquery := strings.Join(selections, " UNION ALL ")''')
    replace("internal/handler/project_access.go",
            '''return "(NOT (COALESCE(" + column + ", '" + noProjectSQL + "'::uuid) = ANY(" + param + "::uuid[])))"''',
            '''return "(NOT (COALESCE(" + column + ", '" + noProjectSQL + "') IN (SELECT value FROM JSON_EACH(" + param + "))))"''')
    replace("internal/taskusagebackfill/backfill.go",
            """SELECT 1 FROM information_schema.tables
\t\t\t WHERE table_schema = 'public'
\t\t\t   AND table_name = 'task_usage_hourly_rollup_state'""",
            """SELECT 1 FROM sqlite_schema
\t\t\t WHERE type = 'table' AND name = 'task_usage_hourly_rollup_state'""")
    replace("internal/maintenance/job.go",
            """SELECT count(*) FROM pg_index i
 WHERE i.indrelid='maintenance_job'::regclass AND i.indexrelid IN
 (to_regclass('idx_maintenance_job_id'),to_regclass('idx_maintenance_job_idempotency'),to_regclass('idx_maintenance_job_active'))
 AND i.indisvalid AND i.indisunique""",
            """SELECT count(*) FROM pragma_index_list('maintenance_job')
 WHERE name IN ('idx_maintenance_job_id','idx_maintenance_job_idempotency','idx_maintenance_job_active')
 AND "unique" = 1""")
    replace("internal/maintenance/status_category.go",
            """SELECT pg_get_expr(conbin,conrelid) FROM pg_constraint
  WHERE conrelid='issue_status'::regclass AND conname=$1 AND contype='c'""",
            """SELECT native_check_definition(sql,$1) FROM sqlite_schema
  WHERE name='issue_status' AND type='table'""")
    replace("internal/maintenance/status_category.go",
            "SELECT pg_get_functiondef('issue_effective_status(uuid,text)'::regprocedure)",
            "SELECT definition FROM _native_function WHERE name='issue_effective_status'")
