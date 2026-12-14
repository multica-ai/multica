package ai.multica.server.reads;

import ai.multica.server.auth.TaskActor;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class AgentStatsPrivacy {
    // Archived user agents retain history. System carriers never appear on the agents page.
    private static final String VISIBILITY = """
            SELECT a.id, (:all_users OR a.owner_id = :user OR (a.permission_mode = 'public_to' AND EXISTS (
                SELECT 1 FROM agent_invocation_target t WHERE t.agent_id = a.id
                  AND (t.target_type = 'workspace' OR (t.target_type = 'member' AND t.target_id = :user))
            ))) AS visible
            FROM agent a WHERE a.workspace_id = :workspace AND a.kind = 'user'
            """;
    private static final String CHATS = SqlcQueries.load("chat.sql").statement("ListChatSessionCreators")
            .replaceFirst(";$", "")
            + " AND workspace_id = :workspace_id";
    private static final String DOCS = SqlcQueries.load("doc.sql").statement("ListDocVisibilityByIDs");
    private static final String ISSUES = SqlcQueries.load("issue.sql").statement("ListIssueRefsInWorkspace");
    private static final String AUTOPILOTS = SqlcQueries.load("project_member.sql").statement("ListAutopilotRunProjectIDs")
            .replaceFirst(";$", "")
            + " AND a.workspace_id = :workspace_id";
    private static final UUID UNRESOLVED = new UUID(-1L, -1L);
    private final JdbcClient jdbc;
    private final ObjectMapper json;
    private final TaskResponses responses;

    AgentStatsPrivacy(JdbcClient jdbc, ObjectMapper json, TaskResponses responses) {
        this.jdbc = jdbc;
        this.json = json;
        this.responses = responses;
    }

    record Run(ObjectNode task, Timestamp created, UUID originator, UUID quickProject, UUID parent) {
        UUID id(String key) {
            return ReadContext.parseId(task.path(key).textValue());
        }
    }

    Run read(ReadContext ctx, ResultSet rs) throws SQLException {
        var task = responses.task(rs, ctx.workspaceId(), false);
        UUID project = null;
        UUID parent = null;
        if (!ctx.hiddenProjectIds().isEmpty() && task.path("issue_id").asText().isEmpty()
                && !task.has("chat_session_id") && !task.has("autopilot_run_id") && rs.getString("context") != null) {
            try {
                var payload = json.readTree(rs.getString("context"));
                if ("quick_create".equals(payload.path("type").textValue())) {
                    project = ReadContext.parseId(payload.path("project_id").textValue());
                    parent = ReadContext.parseId(payload.path("parent_issue_id").textValue());
                }
            } catch (JsonProcessingException e) {
                throw new SQLException("Invalid task context", e);
            }
        }
        return new Run(task, rs.getTimestamp("created_at"), rs.getObject("originator_user_id", UUID.class), project, parent);
    }

    private record Doc(boolean personal, UUID owner) {}
    private record Issue(UUID project, int number, String title) {}

    void apply(ReadContext ctx, TaskActor actor, List<Run> rows, boolean snapshot) {
        if (rows.isEmpty()) {
            return;
        }
        UUID viewer = privateViewer(ctx, actor);
        var chats = new HashSet<UUID>();
        var docs = new HashSet<UUID>();
        var issues = new HashSet<UUID>();
        var autopilots = new HashSet<UUID>();
        var hidden = new HashSet<>(ctx.hiddenProjectIds());
        for (var row : rows) {
            add(chats, row.id("chat_session_id"));
            add(docs, row.id("doc_id"));
            if (snapshot || !hidden.isEmpty()) {
                add(issues, row.id("issue_id"));
                add(issues, row.parent());
            }
            if (!hidden.isEmpty() && row.id("issue_id") == null && row.id("chat_session_id") == null) {
                add(autopilots, row.id("autopilot_run_id"));
            }
        }

        Map<UUID, UUID> creators = new HashMap<>();
        Map<UUID, Doc> visibility = new HashMap<>();
        Map<UUID, UUID> projects = new HashMap<>();
        Map<UUID, Issue> refs = new HashMap<>();
        if (!chats.isEmpty()) {
            query(CHATS, ctx, chats).query(rs -> {
                creators.put(rs.getObject("id", UUID.class), rs.getObject("creator_id", UUID.class));
            });
        }
        if (!docs.isEmpty()) {
            query(DOCS, ctx, docs).query(rs -> {
                visibility.put(rs.getObject("id", UUID.class), new Doc("private".equals(rs.getString("visibility")),
                        rs.getObject("owner_id", UUID.class)));
            });
        }
        if (!autopilots.isEmpty()) {
            query(AUTOPILOTS, ctx, autopilots).query(rs -> {
                projects.put(rs.getObject("id", UUID.class), rs.getObject("project_id", UUID.class));
            });
        }
        if (!issues.isEmpty()) {
            try {
                query(ISSUES, ctx, issues).query(rs -> {
                    refs.put(rs.getObject("id", UUID.class), new Issue(rs.getObject("project_id", UUID.class),
                            rs.getInt("number"), rs.getString("title")));
                });
            } catch (DataAccessException e) {
                // Titles are optional. A visibility check is mandatory for a viewer missing any project.
                if (!hidden.isEmpty()) {
                    throw e;
                }
                refs.clear();
            }
        }
        String prefix = snapshot && !refs.isEmpty() ? issuePrefix(ctx.workspaceId()) : null;
        for (var row : rows) {
            ObjectNode task = row.task();
            UUID chat = row.id("chat_session_id");
            if (chat != null && (viewer == null || !viewer.equals(creators.get(chat)))) {
                task.putNull("result").putNull("error");
            }
            UUID docId = row.id("doc_id");
            if (docId != null && !canReadDoc(visibility.get(docId), viewer, row.originator())) {
                TaskResponses.restrict(task);
                continue;
            }
            UUID issueId = row.id("issue_id");
            var ref = refs.get(issueId);
            if (!hidden.isEmpty()) {
                UUID project;
                if (issueId != null) {
                    project = ref == null ? UNRESOLVED : ref.project();
                } else if (chat != null) {
                    project = null;
                } else if (row.id("autopilot_run_id") != null) {
                    project = projects.get(row.id("autopilot_run_id"));
                } else {
                    var parent = refs.get(row.parent());
                    project = parent == null ? null : parent.project();
                }
                if (UNRESOLVED.equals(project) || hidden.contains(project)
                        || UNRESOLVED.equals(row.quickProject()) || hidden.contains(row.quickProject())) {
                    TaskResponses.restrict(task);
                    continue;
                }
            }
            if (prefix != null && ref != null) {
                task.put("issue_identifier", prefix + ref.number());
                if (!ref.title().isEmpty()) {
                    task.put("issue_title", ref.title());
                }
            }
        }
    }

    private static boolean canReadDoc(Doc doc, UUID viewer, UUID originator) {
        if (doc == null) {
            return viewer != null && viewer.equals(originator);
        }
        return !doc.personal() || (viewer != null && viewer.equals(doc.owner()));
    }

    static UUID privateViewer(ReadContext ctx, TaskActor actor) {
        if (actor == null) {
            return ctx.userId();
        }
        // A workspace read never records the agent run on behalf of its trigger.
        UUID owner = actor.userId();
        return owner.equals(actor.originatorId()) && (actor.agentOwnerId() == null || owner.equals(actor.agentOwnerId()))
                ? owner : null;
    }

    Set<UUID> visibleAgents(ReadContext ctx, TaskActor actor) {
        return new HashSet<>(visibility(ctx, actor, null).query(UUID.class).list());
    }

    Boolean agentAccess(ReadContext ctx, TaskActor actor, UUID id) {
        if (id == null) {
            return null;
        }
        return visibility(ctx, actor, id).query((rs, i) -> rs.getBoolean("visible")).optional().orElse(null);
    }

    boolean visibleAgent(ReadContext ctx, TaskActor actor, UUID id) {
        return Boolean.TRUE.equals(agentAccess(ctx, actor, id));
    }

    private JdbcClient.StatementSpec visibility(ReadContext ctx, TaskActor actor, UUID agent) {
        boolean allUsers = actor != null || "owner".equals(ctx.role()) || "admin".equals(ctx.role());
        var query = agent == null ? jdbc.sql("SELECT id FROM (" + VISIBILITY + ") agents WHERE visible")
                : jdbc.sql(VISIBILITY + " AND a.id = :agent").param("agent", agent);
        return query.param("workspace", ctx.workspaceId()).param("user", ctx.userId()).param("all_users", allUsers);
    }

    private JdbcClient.StatementSpec query(String sql, ReadContext ctx, Set<UUID> ids) {
        return jdbc.sql(sql).param("workspace_id", ctx.workspaceId()).param("ids", new SqlArrayValue("uuid", ids.toArray()));
    }

    private String issuePrefix(UUID workspace) {
        try {
            String prefix = jdbc.sql("SELECT issue_prefix FROM workspace WHERE id = ?").param(workspace)
                    .query(String.class).optional().orElse("");
            return prefix.isEmpty() ? "#" : prefix + "-";
        } catch (DataAccessException ignored) {
            return null;
        }
    }

    private static void add(Set<UUID> ids, UUID id) {
        if (id != null) {
            ids.add(id);
        }
    }
}
