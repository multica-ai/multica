package ai.multica.server.reads;

import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=issue-reader-test", "ACCESS_ALLOWED_EMAILS=", "CLOUDFRONT_KEY_PAIR_ID=",
        "S3_BUCKET=", "COLLAB_INTERNAL_URL=", "MULTICA_PUBLIC_URL=https://api.example.test/"})
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@Transactional
abstract class IssueListFixture {
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired ObjectMapper json;
    @Autowired SessionTokens sessions;
    final UUID workspace = UUID.randomUUID();
    final UUID user = UUID.randomUUID();
    final UUID project = UUID.randomUUID();
    final UUID hidden = UUID.randomUUID();
    String token;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (?, 'List', ?, 'LST')",
                workspace, "list-" + workspace);
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Reader', ?)", user, user + "@example.test");
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, user);
        token = sessions.issue(user, user + "@example.test", "Reader");
        jdbc.update("""
                INSERT INTO project (id, workspace_id, title, visibility)
                VALUES (?, ?, 'Visible', 'workspace'), (?, ?, 'Private', 'private')
                """, project, workspace, hidden, workspace);
    }

    UUID issue(int number, String title, String state, UUID projectId) {
        return jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, status, project_id, number, position, creator_type, creator_id, created_at)
                VALUES (?, ?, ?, ?, ?, ?, 'member', ?, '2026-01-02T00:00:00Z') RETURNING id
                """, UUID.class, workspace, title, state, projectId, number, number, user);
    }

    JsonNode response(MockHttpServletRequestBuilder request, int expected) throws Exception {
        request.header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace)
                .header("X-User-ID", UUID.randomUUID());
        return json.readTree(mvc.perform(request).andExpect(status().is(expected)).andReturn().getResponse().getContentAsByteArray());
    }

    static List<String> identifiers(JsonNode page) {
        return page.required("issues").findValuesAsText("identifier");
    }
}
