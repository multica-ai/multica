package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import org.junit.jupiter.api.Test;

class SqlcQueriesTest {
    @Test
    void rewritesOnlySqlCodeAndRejectsMissingStatementsAndParameters() {
        var source = new SqlcQueries("""
                -- name: Rows :many
                -- sqlc.arg(comment) $4
                SELECT sqlc.embed(t), 'it''s sqlc.arg(value) $1', "sqlc.arg(column)", $body$sqlc.arg(dollar)$body$
                FROM test t /* sqlc.arg(block) */
                WHERE t.id = $1 AND t.value = sqlc.arg('value') AND sqlc.narg(flag)::bool;
                -- name: Other :one
                SELECT 1;
                """);
        String sql = source.statement("Rows", "id");
        assertThat(sql).contains("SELECT t.*", "'it''s sqlc.arg(value) $1'", "\"sqlc.arg(column)\"",
                "$body$sqlc.arg(dollar)$body$", "t.id = :id", "t.value = :value", ":flag::bool")
                .doesNotContain("SELECT 1");
        assertThatThrownBy(() -> source.statement("Rows")).isInstanceOf(IllegalArgumentException.class);
        assertThatThrownBy(() -> source.statement("Missing")).isInstanceOf(IllegalArgumentException.class);
    }

    @Test
    void stripsOnlyCommentsAfterTheStatementTerminator() {
        var source = new SqlcQueries("""
                -- name: One :one
                SELECT ';', $$;$$, "a;b" /* ; */; -- trailing ; $2
                /* more context */
                -- name: Two :one
                SELECT 1; /* comment */ SELECT 2; /* comment */
                """);
        assertThat(source.statement("One")).isEqualTo("SELECT ';', $$;$$, \"a;b\" /* ; */;");
        assertThatThrownBy(() -> source.statement("Two")).isInstanceOf(IllegalArgumentException.class);
    }

    @Test
    void bindsShorthandParametersWithoutChangingOperatorsOrQuotedText() {
        var source = new SqlcQueries("""
                -- name: Find :many
                SELECT '@owner', "@column", $$@body$$ FROM test -- @ignored
                WHERE id = ANY(@ids::uuid[]) AND value @> @filter AND @query @@ document
                AND value <@ @other AND path @? '$.items';
                """);
        assertThat(source.statement("Find")).contains("'@owner'", "\"@column\"", "$$@body$$", "-- @ignored",
                "ANY(:ids::uuid[])", "value @> :filter", ":query @@ document", "value <@ :other", "path @? '$.items'");
    }

    @Test
    void readsTheBundledSqlcSources() {
        var list = SqlcQueries.load("inbox.sql").statement("ListInboxItems", "workspace_id", "recipient_type", "recipient_id");
        assertThat(list).contains("i.workspace_id = :workspace_id", ":hidden_project_ids::uuid[]", "LIMIT :row_limit");
        assertThat(SqlcQueries.load("inbox_archive.sql").statement("ListArchivedInboxPage"))
                .contains("SELECT i.*, selected.issue_status", ":before_id::uuid");
    }
}
