package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class DocReadsTest {
    @Autowired JdbcTemplate jdbc;
    @Autowired DocReads reads;
    @Autowired ObjectMapper mapper;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Docs', ?)", workspace, "docs-" + workspace);
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?), (?, 'Bob', ?)",
                user, user + "@example.test", other, other + "@example.test");
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'owner'), (?, ?, 'member')",
                workspace, user, workspace, other);
    }

    private ReadContext caller(String id) {
        return new ReadContext(user, workspace, "owner", id, null, List.of(), false);
    }

    private UUID folder(String title, UUID parent, UUID owner, Double position) {
        return jdbc.queryForObject("""
                INSERT INTO doc_folder (workspace_id, title, parent_id, visibility, owner_id, position,
                                        created_by_type, created_by_id)
                VALUES (?, ?, ?, ?, ?, ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, title, parent, owner == null ? "workspace" : "private",
                owner, position, owner == null ? user : owner);
    }

    private UUID doc(String title, UUID folder, UUID owner, Double position) {
        UUID author = owner == null ? user : owner;
        return jdbc.queryForObject("""
                INSERT INTO doc (workspace_id, title, content, folder_id, visibility, owner_id, position,
                                 created_by_type, created_by_id, updated_by_type, updated_by_id)
                VALUES (?, ?, ?, ?, ?, ?, ?, 'member', ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, title, "Content " + title, folder,
                owner == null ? "workspace" : "private", owner, position, author, author);
    }

    private JsonNode ok(ResponseEntity<?> response) {
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        return mapper.valueToTree(response.getBody());
    }

    private void error(ResponseEntity<?> response, int status, String message) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        assertThat(response.getBody()).isEqualTo(Map.of("error", message));
    }

    @Test
    void treeAndDetailsRespectPrivateOwnershipEvenForWorkspaceOwners() {
        UUID root = folder("Notes", null, user, 0.0);
        UUID child = folder("Drafts", root, user, 1.0);
        UUID mine = doc("研究 🧭", child, user, 0.5);
        UUID theirs = doc("Personal", folder("Other", null, other, 0.0), other, null);
        UUID shared = doc("Shared", null, null, null);
        var tree = ok(reads.list(caller(null), user, "all"));
        var folders = tree.required("folders");
        assertThat(folders.size()).isEqualTo(2);
        assertThat(folders.get(0).required("parent_id").isNull()).isTrue();
        assertThat(folders.get(1).required("parent_id").textValue()).isEqualTo(root.toString());
        var docs = tree.required("docs");
        assertThat(docs.size()).isEqualTo(2);
        assertThat(docs.get(0).required("id").textValue()).isEqualTo(mine.toString());
        assertThat(docs.get(0).required("folder_id").textValue()).isEqualTo(child.toString());
        assertThat(docs.get(0).required("position").doubleValue()).isEqualTo(0.5);
        assertThat(docs.get(0).has("content")).isFalse();
        assertThat(docs.get(1).required("id").textValue()).isEqualTo(shared.toString());
        assertThat(docs.get(1).required("owner_id").isNull()).isTrue();
        assertThat(docs.get(1).required("position").isNull()).isTrue();

        var detail = ok(reads.get(caller(mine.toString()), user));
        assertThat(detail.required("content").textValue()).isEqualTo("Content 研究 🧭");
        assertThat(detail.required("version_count").intValue()).isOne();
        assertThat(detail.required("revision").longValue()).isOne();
        assertThat(detail.required("owner_id").textValue()).isEqualTo(user.toString());
        error(reads.get(caller(theirs.toString()), user), 404, "doc not found");
    }

    @Test
    void onlyAnAuthorizedViewerCanUsePrivateScopeAndReadPrivateContent() {
        UUID mine = doc("Draft", null, user, null);
        UUID shared = doc("Manual", null, null, null);
        var caller = caller(mine.toString());
        var denied = ok(reads.list(caller, null, "private"));
        assertThat(denied.required("folders")).isEqualTo(mapper.createArrayNode());
        assertThat(denied.required("docs")).isEqualTo(mapper.createArrayNode());
        assertThat(ok(reads.list(caller, null, "all")).required("docs").size()).isOne();
        assertThat(ok(reads.list(caller, user, "workspace")).at("/docs/0/id").textValue()).isEqualTo(shared.toString());
        assertThat(ok(reads.list(caller, user, "private")).at("/docs/0/id").textValue()).isEqualTo(mine.toString());
        error(reads.get(caller, null), 404, "doc not found");
        error(reads.get(caller, other), 403, "insufficient permissions");
        error(reads.list(caller, other, "all"), 403, "insufficient permissions");
        jdbc.update("UPDATE doc SET content = '' WHERE id = ?", shared);
        assertThat(ok(reads.get(caller(shared.toString()), null)).required("content").textValue()).isEmpty();
    }

    @Test
    void treeOrdersByPositionThenCaseInsensitiveTitleAndExcludesOtherWorkspaces() {
        doc("Beta", null, null, null);
        doc("alpha", null, null, null);
        doc("Zulu", null, null, 1.0);
        UUID foreign = doc("Absent", null, null, 0.0);
        UUID elsewhere = jdbc.queryForObject("INSERT INTO workspace (name, slug) VALUES ('Other', ?) RETURNING id",
                UUID.class, "other-" + workspace);
        jdbc.update("UPDATE doc SET workspace_id = ? WHERE id = ?", elsewhere, foreign);
        var docs = ok(reads.list(caller(null), user, "all")).required("docs");
        assertThat(docs.findValuesAsText("title")).containsExactly("Zulu", "alpha", "Beta");
        error(reads.get(caller(foreign.toString()), user), 404, "doc not found");
        error(reads.get(caller("invalid"), user), 400, "invalid doc id");
        error(reads.list(caller(null), user, "unrecognized"), 400, "scope must be all, workspace, or private");
    }

    @Test
    void guestAndStaleMembershipCannotReadDocuments() {
        UUID shared = doc("Workspace", folder("Folder", null, null, null), null, null);
        var guest = new ReadContext(user, workspace, "guest", shared.toString(), null, List.of(), false);
        error(reads.list(guest, user, "all"), 403, "insufficient permissions");
        error(reads.get(guest, user), 403, "insufficient permissions");
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        var stale = caller(shared.toString());
        var tree = ok(reads.list(stale, user, "workspace"));
        assertThat(tree.required("folders").size()).isZero();
        assertThat(tree.required("docs").size()).isZero();
        error(reads.get(stale, user), 404, "doc not found");
    }
}
