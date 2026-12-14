package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;

import com.fasterxml.jackson.databind.JsonNode;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;

@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
class IssueSearchDatabaseTest extends IssueListFixture {
    private JsonNode search(String query, String... filters) throws Exception {
        var request = get("/api/issues/search").queryParam("q", query);
        for (int i = 0; i < filters.length; i += 2) {
            request.queryParam(filters[i], filters[i + 1]);
        }
        return response(request, 200);
    }

    private void comment(UUID issue, String text, int second) {
        jdbc.update("""
                INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, created_at)
                VALUES (?, ?, 'member', ?, ?, '2026-01-01 00:00:00+00'::timestamptz + ? * interval '1 second')
                """, workspace, issue, user, text, second);
    }

    @Test
    void onlyTheCurrentPrefixTakesThePointLookupPath() throws Exception {
        UUID target = issue(7, "Target", "todo", project);
        jdbc.update("UPDATE issue SET metadata='{\"live\":true}', description_revision=9 WHERE id=?", target);
        issue(8, "Closed", "done", project);
        issue(9, "References LST-7 and ZZ-7 and LST-404", "todo", project);
        issue(10, "Hidden", "todo", hidden);
        var direct = search("  lst-7 ");
        assertThat(identifiers(direct)).containsExactly("LST-7");
        assertThat(direct.has("total")).isFalse();
        assertThat(direct.requiredAt("/issues/0/metadata/live").asBoolean()).isTrue();
        assertThat(direct.requiredAt("/issues/0/description_revision").longValue()).isEqualTo(9);
        assertThat(direct.requiredAt("/issues/0/match_source").asText()).isEqualTo("title");
        assertThat(direct.requiredAt("/issues/0").has("labels")).isFalse();
        assertThat(identifiers(search("LST-7", "offset", "1"))).isEmpty();
        assertThat(identifiers(search("LST-7", "project_id", hidden.toString()))).isEmpty();
        assertThat(identifiers(search("LST-404"))).isEmpty();
        assertThat(identifiers(search("LST-8"))).isEmpty();
        assertThat(identifiers(search("LST-8", "include_closed", "true"))).containsExactly("LST-8");
        assertThat(identifiers(search("LST-10"))).isEmpty();
        var foreign = search("ZZ-7");
        assertThat(identifiers(foreign)).containsExactly("LST-7", "LST-9");
        assertThat(foreign.requiredAt("/issues/0/description_revision").longValue()).isZero();
        assertThat(foreign.requiredAt("/issues/0/metadata").isEmpty()).isTrue();
    }

    @Test
    void rankingAndSnippetsConsiderTitlesDescriptionsAndTheLatestMatchingComment() throws Exception {
        UUID exact = issue(1, "Search hit", "todo", project);
        UUID description = issue(2, "Description", "todo", project);
        UUID comment = issue(3, "Comment", "todo", project);
        UUID cross = issue(4, "Cross", "todo", project);
        issue(5, "Search hit later", "cancelled", project);
        issue(6, "Search hit hidden", "todo", hidden);
        jdbc.update("UPDATE issue SET description=? WHERE id=?", "📌".repeat(52) + "Search HIT" + "字".repeat(95), exact);
        jdbc.update("UPDATE issue SET description='hit and search' WHERE id=?", description);
        comment(exact, "Search hit also in a comment", 1);
        comment(comment, "Old Search hit", 2);
        comment(comment, "New Search hit", 3);
        comment(cross, "Search", 4);
        comment(cross, "Hit", 5);
        var result = search("SEARCH hit", "include_closed", "true");
        assertThat(identifiers(result)).containsExactly("LST-1", "LST-2", "LST-3", "LST-4", "LST-5");
        var rows = result.required("issues");
        assertThat(rows.required(0).required("matched_description_snippet").asText())
                .isEqualTo("..." + "📌".repeat(40) + "Search HIT" + "字".repeat(80) + "...");
        assertThat(rows.required(0).required("matched_comment_snippet").asText()).isEqualTo("Search hit also in a comment");
        assertThat(rows.required(0).has("matched_snippet")).isFalse();
        assertThat(rows.required(1).required("match_source").asText()).isEqualTo("description");
        assertThat(rows.required(1).required("matched_description_snippet").asText()).isEqualTo("hit and search");
        assertThat(rows.required(2).required("matched_snippet").asText()).isEqualTo("New Search hit");
        assertThat(rows.required(2).required("matched_comment_snippet")).isEqualTo(rows.required(2).required("matched_snippet"));
        assertThat(rows.required(3).required("match_source").asText()).isEqualTo("comment");
        assertThat(rows.required(3).has("matched_snippet")).isFalse();
        assertThat(identifiers(search("search hit", "offset", "2", "limit", "2"))).containsExactly("LST-3", "LST-4");
    }

    @Test
    void numericQueriesSkipCommentMatchesAndLiteralPatternsNeverCrossTheProjectBoundary() throws Exception {
        UUID one = issue(1, "Literal 50%_done", "todo", project);
        issue(2, "Literal 501done", "todo", null);
        issue(3, "Hidden literal 50%_done", "todo", hidden);
        comment(one, "Digits 1518", 1);
        assertThat(identifiers(search("1518"))).isEmpty();
        assertThat(identifiers(search("Digits 1518"))).containsExactly("LST-1");
        assertThat(identifiers(search("50%_"))).containsExactly("LST-1");
        assertThat(identifiers(search("Literal", "project_id", project.toString()))).containsExactly("LST-1");
        assertThat(identifiers(search("Literal", "project_id", hidden.toString()))).isEmpty();
        assertThat(response(get("/api/issues/search"), 400).required("error").asText()).isEqualTo("q parameter is required");
        assertThat(response(get("/api/issues/search").queryParam("q", "x").queryParam("project_id", "bad"), 400)
                .required("error").asText()).isEqualTo("invalid project_id");
        jdbc.update("UPDATE member SET role='guest' WHERE user_id=? AND workspace_id=?", user, workspace);
        assertThat(identifiers(search("Literal"))).isEmpty();
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, project, user);
        assertThat(identifiers(search("Literal"))).containsExactly("LST-1");
    }
}
