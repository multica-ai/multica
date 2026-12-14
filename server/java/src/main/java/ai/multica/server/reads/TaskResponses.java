package ai.multica.server.reads;

import ai.multica.server.account.AvatarUrls;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

/** Issue-facing fields only. Never serialize the task context or the runtime's claim payload. */
@Service
class TaskResponses {
    private static final String USERS = SqlcQueries.load("user.sql").statement("GetUsersByIDs");
    private static final Set<String> PRECISE = Set.of(
            "direct_human", "delegation", "comment_source", "trigger_owner", "rule_owner");
    private static final Pattern HOME = Pattern.compile("(?i)^(?:[a-z]:)?/(?:Users|home)/[^/]+(?:/(.*))?$");
    private final ObjectMapper json;
    private final AvatarUrls avatars;
    private final JdbcClient jdbc;

    TaskResponses(ObjectMapper json, AvatarUrls avatars, JdbcClient jdbc) {
        this.json = json;
        this.avatars = avatars;
        this.jdbc = jdbc;
    }

    ObjectNode task(ResultSet rs, UUID workspace, boolean restricted) throws SQLException {
        var task = json.createObjectNode();
        var context = parse(rs.getString("context"));
        String id = rs.getString("id");
        task.put("id", id).put("workspace_id", workspace.toString());
        for (String field : List.of("agent_id", "runtime_id", "issue_id", "status")) {
            String value = rs.getString(field);
            task.put(field, value == null ? "" : value);
        }
        for (String field : List.of("priority", "attempt", "max_attempts")) {
            task.put(field, rs.getInt(field));
        }
        for (String field : List.of("created_at", "dispatched_at", "started_at", "completed_at")) {
            task.put(field, ReadContext.timestamp(rs.getTimestamp(field)));
        }
        optional(task, "failure_reason", rs.getString("failure_reason"));
        optional(task, "parent_task_id", rs.getString("parent_task_id"));
        if (rs.getBoolean("is_leader_task")) {
            task.put("is_leader_task", true);
        }
        task.put("kind", kind(rs, context));
        if (restricted) {
            String issueId = task.path("issue_id").asText();
            return restrict(task).put("issue_id", issueId);
        }
        task.set("result", parse(rs.getString("result")));
        task.put("error", rs.getString("error"));
        for (String field : List.of("branch_name", "transcript_purged_by", "trigger_comment_id", "comment_thread_id",
                "handoff_note", "chat_session_id", "autopilot_run_id", "doc_id", "doc_thread_id", "doc_comment_id")) {
            optional(task, field, rs.getString(field));
        }
        if (rs.getString("trigger_summary") != null) {
            task.put("trigger_summary", rs.getString("trigger_summary"));
        }
        optional(task, "squad_id", rs.getString("usage_squad_id") == null
                ? rs.getString("squad_id") : rs.getString("usage_squad_id"));
        optional(task, "transcript_purged_at", ReadContext.timestamp(rs.getTimestamp("transcript_purged_at")));
        for (String field : List.of("coalesced_comment_ids", "delivered_comment_ids")) {
            var array = rs.getArray(field);
            var ids = task.putArray(field);
            if (array != null) {
                for (var item : (Object[]) array.getArray()) {
                    if (item != null) {
                        ids.add(item.toString());
                    }
                }
            }
            if (ids.isEmpty() && field.equals("coalesced_comment_ids")) {
                task.remove(field);
            }
        }
        String work = rs.getString("work_dir");
        String durable = rs.getString("durable_work_dir");
        optional(task, "work_dir", work);
        optional(task, "relative_work_dir", relative(work, workspace.toString(), id));
        optional(task, "durable_work_dir", durable);
        optional(task, "relative_durable_work_dir", relative(durable, null, null));
        optional(task, "wakeup_id", context.path("wakeup_id").textValue());
        optional(task, "wakeup_system_rule", context.path("wakeup_system").textValue());
        var notes = new ArrayList<String>();
        for (var joined : context.path("wakeup_joined")) {
            String note = joined.path("note").textValue();
            if (note != null && !note.isBlank()) {
                notes.add(note.strip());
            }
        }
        optional(task, "wakeup_joined", String.join("\n\n", notes));
        if ("cancelled".equals(rs.getString("status"))) {
            cancellation(rs, context, task, id);
        }
        attribution(rs, task.putObject("attribution"));
        return task;
    }

    // Hidden runs keep their place and workload counts. Any new task field is private by default.
    static ObjectNode restrict(ObjectNode task) {
        task.retain(List.of("id", "agent_id", "runtime_id", "workspace_id", "workspace_slug", "status",
                "priority", "dispatched_at", "started_at", "completed_at", "failure_reason", "attempt",
                "max_attempts", "parent_task_id", "is_leader_task", "created_at", "kind", "usage"));
        task.put("restricted", true).put("issue_id", "").putNull("result").putNull("error");
        task.putArray("delivered_comment_ids");
        return task;
    }

    private JsonNode parse(String raw) throws SQLException {
        try {
            return raw == null ? json.nullNode() : json.readTree(raw);
        } catch (JsonProcessingException e) {
            throw new SQLException("Invalid task JSON", e);
        }
    }

    private static String kind(ResultSet rs, JsonNode context) throws SQLException {
        if (rs.getString("chat_session_id") != null) return "chat";
        if (rs.getString("autopilot_run_id") != null) return "autopilot";
        if (rs.getString("doc_id") != null) return "doc_comment";
        if (rs.getString("issue_id") == null || "quick_create".equals(context.path("type").textValue())) {
            return "quick_create";
        }
        return rs.getString("trigger_comment_id") == null ? "direct" : "comment";
    }

    private static void cancellation(ResultSet rs, JsonNode context, ObjectNode task, String id) throws SQLException {
        if (id.equals(context.path("comment_change_cancelled_task_id").textValue())) {
            task.put("cancelled_by_comment_change", true);
        }
        if (id.equals(context.path("reassigned_cancelled_task_id").textValue())) {
            for (String field : List.of("reassigned_to_agent_id", "reassigned_to_task_id")) {
                optional(task, field, context.path(field).textValue());
            }
        }
        String type = rs.getString("cancelled_by_type");
        if (type != null && !type.isEmpty()) {
            var actor = task.putObject("cancelled_by").put("type", type);
            optional(actor, "id", rs.getString("cancelled_by_id"));
            optional(actor, "name", rs.getString("cancelled_by_name"));
        }
    }

    private static void attribution(ResultSet rs, ObjectNode out) throws SQLException {
        String source = rs.getString("originator_source");
        source = source == null || source.isEmpty() ? "unattributed" : source;
        out.put("source", source).put("precise", PRECISE.contains(source));
        for (String field : List.of("rule_version_id", "delegated_from_task_id", "retry_of_task_id", "rerun_of_task_id")) {
            optional(out, field, rs.getString(field));
        }
        if (rs.getString("accountable_user_id") != null) {
            out.putObject("initiator").put("id", rs.getString("accountable_user_id"));
        }
        if (rs.getString("originator_user_id") != null) {
            out.putObject("originator").put("id", rs.getString("originator_user_id"));
        }
        String kind = rs.getString("trigger_evidence_kind");
        if (kind != null && !kind.isEmpty()) {
            String ref = rs.getString("trigger_evidence_ref_id");
            out.putObject("evidence").put("kind", kind).put("ref_id", ref == null ? "" : ref);
        }
    }

    // One lookup per response. A departed user retains their ID even if the account row is gone.
    void attribute(List<ObjectNode> tasks) {
        Map<UUID, List<ObjectNode>> targets = new HashMap<>();
        for (var task : tasks) {
            for (String role : List.of("initiator", "originator")) {
                if (task.path("attribution").get(role) instanceof ObjectNode ref) {
                    targets.computeIfAbsent(UUID.fromString(ref.get("id").textValue()), k -> new ArrayList<>()).add(ref);
                }
            }
        }
        if (targets.isEmpty()) {
            return;
        }
        try {
            var users = jdbc.sql(USERS).param("ids", new SqlArrayValue("uuid", targets.keySet().toArray()))
                    .query((rs, i) -> user(rs)).list();
            for (var user : users) {
                targets.get(UUID.fromString(user.get("id").textValue())).forEach(ref -> ref.setAll(user));
            }
        } catch (DataAccessException ignored) {
            // Attribution enrichment is best effort, as on the issue banner in Go.
        }
    }

    private ObjectNode user(ResultSet rs) throws SQLException {
        var result = json.createObjectNode().put("id", rs.getString("id"));
        String name = rs.getString("name");
        optional(result, "name", name);
        optional(result, "email", rs.getString("email"));
        optional(result, "avatar_url", avatars.resolve(rs.getString("avatar_url")));
        String login = rs.getString("github_login");
        login = login == null ? "" : login.strip();
        optional(result, "github_login", login);
        String email = rs.getString("git_email");
        long github = rs.getLong("github_user_id");
        if ((email == null || email.isBlank()) && github > 0 && !login.isEmpty()) {
            email = github + "+" + login + "@users.noreply.github.com";
        }
        if (email != null && !email.isBlank()) {
            String gitName = rs.getString("git_name");
            gitName = gitName == null || gitName.isBlank() ? name : gitName;
            optional(result, "git_email", email.strip());
            optional(result, "git_name", gitName == null || gitName.isBlank() ? login : gitName.strip());
        }
        return result;
    }

    private static void optional(ObjectNode out, String field, String value) {
        if (value != null && !value.isEmpty()) {
            out.put(field, value);
        }
    }

    static String relative(String raw, String workspace, String task) {
        if (raw == null || raw.isEmpty()) {
            return "";
        }
        String path = raw.replace('\\', '/');
        if (workspace != null && task != null) {
            String[] parts = path.split("/", -1);
            for (int i = 0; i < parts.length - 1; i++) {
                if (matches(parts[i], workspace, true) && matches(parts[i + 1], task, false)) {
                    return String.join("/", List.of(parts).subList(i, parts.length));
                }
            }
        }
        var home = HOME.matcher(path);
        if (home.matches()) {
            return home.group(1) == null ? "" : home.group(1);
        }
        int end = path.length();
        while (end > 0 && path.charAt(end - 1) == '/') {
            end--;
        }
        return path.substring(path.lastIndexOf('/', end - 1) + 1, end);
    }

    private static boolean matches(String segment, String id, boolean workspace) {
        String compact = id.replace("-", "");
        String legacy = compact.substring(0, 8);
        String current = compact.substring(compact.length() - 12);
        String value = segment.toLowerCase(Locale.ROOT);
        return (workspace ? value.equals(id) : value.equals(current) || value.equals(legacy))
                || value.endsWith("-" + current) || value.endsWith("-" + legacy);
    }
}
