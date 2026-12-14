package ai.multica.server.reads;

import static ai.multica.server.reads.IssueWorkflowMutationsRules.*;

import ai.multica.server.auth.TaskActor;
import ai.multica.server.reads.IssueWorkflowReads.Handler;
import ai.multica.server.reads.IssueWorkflowReads.Step;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import java.util.stream.Collectors;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class IssueWorkflowMutationsHandlers {
    private static final Pattern CONTROL = Pattern.compile("[\\x00-\\x08\\x0B-\\x1F\\x7F-\\x9F\\u2028\\u2029]");
    private final JdbcClient jdbc;

    IssueWorkflowMutationsHandlers(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    void validate(ReadContext ctx, TaskActor task, List<Step> steps, List<Step> previous, boolean preview) {
        var known = previous.stream().map(Step::handler).collect(Collectors.toSet());
        for (var step : steps) {
            var handler = step.handler();
            if (!CONCRETE.contains(handler.type()) || known.contains(handler)) {
                continue;
            }
            try {
                validate(ctx, handler, task == null ? ctx.userId() : task.originatorId());
            } catch (Failure failure) {
                if (preview) {
                    throw new Failure(failure.response.getStatusCode().value(), failure.getMessage());
                }
                throw failure;
            }
        }
    }

    private void validate(ReadContext ctx, Handler handler, UUID invoker) {
        UUID id = ReadContext.parseId(handler.id());
        if (id == null) {
            throw new Failure(400, "invalid_handoff", "invalid handler id");
        }
        if ("member".equals(handler.type())) {
            if (jdbc.sql("SELECT 1 FROM member WHERE workspace_id = ? AND user_id = ?")
                    .params(ctx.workspaceId(), id).query(Integer.class).optional().isEmpty()) {
                throw new Failure(400, "invalid_handoff", "assignee_id does not refer to a member of this workspace");
            }
            return;
        }
        boolean squad = "squad".equals(handler.type());
        if (squad) {
            record Squad(UUID leader, boolean archived) {}
            var row = jdbc.sql("SELECT leader_id, archived_at FROM squad WHERE workspace_id = ? AND id = ?")
                    .params(ctx.workspaceId(), id).query((rs, i) ->
                            new Squad(rs.getObject("leader_id", UUID.class), rs.getTimestamp("archived_at") != null))
                    .optional().orElseThrow(() -> new Failure(400, "invalid_handoff",
                            "assignee_id does not refer to a squad in this workspace"));
            if (row.archived()) {
                throw new Failure(400, "invalid_handoff", "cannot assign to an archived squad");
            }
            id = row.leader();
        }
        // An admin can view an agent without being allowed to assign work to it.
        record Agent(boolean archived, boolean allowed) {}
        var agent = jdbc.sql("""
                SELECT a.archived_at, a.owner_id = :user OR (a.permission_mode = 'public_to' AND EXISTS (
                    SELECT 1 FROM agent_invocation_target t WHERE t.agent_id = a.id
                      AND (t.target_type = 'workspace' OR (t.target_type = 'member' AND t.target_id = :user))
                )) AS allowed FROM agent a
                WHERE a.workspace_id = :workspace AND a.id = :agent AND a.kind = 'user'
                """).param("workspace", ctx.workspaceId()).param("agent", id).param("user", invoker)
                .query((rs, i) -> new Agent(rs.getTimestamp("archived_at") != null, rs.getBoolean("allowed")))
                .optional().orElse(null);
        if (squad && (agent == null || agent.archived())) {
            throw new Failure(400, "invalid_handoff", "squad leader is archived; cannot assign to this squad");
        }
        if (agent == null) {
            throw new Failure(400, "invalid_handoff", "assignee_id does not refer to an agent of this workspace");
        }
        if (agent.archived()) {
            throw new Failure(400, "invalid_handoff", "cannot assign to archived agent");
        }
        if (!agent.allowed()) {
            throw new Failure(403, "invalid_handoff", "you do not have permission to assign work to this " + handler.type());
        }
    }

    private String displayName(ReadContext ctx, Handler handler) {
        String sql;
        switch (handler.type()) {
            case "project_lead" -> { return "the project lead"; }
            case "creator" -> { return "the issue creator"; }
            case "agent" -> sql = "SELECT name FROM agent WHERE workspace_id = ? AND id = ? AND kind = 'user'";
            case "squad" -> sql = "SELECT name FROM squad WHERE workspace_id = ? AND id = ?";
            case "member" -> sql = """
                    SELECT u.name FROM "user" u JOIN member m ON m.user_id = u.id
                    WHERE m.workspace_id = ? AND m.user_id = ?
                    """;
            default -> { return ""; }
        }
        return line(jdbc.sql(sql).params(ctx.workspaceId(), ReadContext.parseId(handler.id()))
                .query(String.class).optional().orElse(handler.type()));
    }

    private static String clean(String value) {
        return trim(CONTROL.matcher(text(value).replace("\r\n", "\n")).replaceAll(""));
    }

    private static String line(String value) {
        return clean(value).replaceAll("(?U)\\s+", " ");
    }

    private static String firstLine(String value) {
        String hint = line(clean(value).split("\n", 2)[0]);
        return length(hint) > 160 ? hint.substring(0, hint.offsetByCodePoints(0, 159)) + "…" : hint;
    }

    private static String name(String key, Map<String, IssueStatusMutations.Entry> catalog) {
        var entry = catalog.get(key);
        String custom = entry == null || IssueStatusReads.CATEGORIES.contains(key) ? "" : line(entry.status().name());
        return custom.isEmpty() ? key : custom;
    }

    private static String category(String key, Map<String, IssueStatusMutations.Entry> catalog) {
        if (IssueStatusReads.CATEGORIES.contains(key)) {
            return IssueStatusMutations.category(key);
        }
        var entry = catalog.get(key);
        return entry == null ? "" : IssueStatusMutations.category(entry.category());
    }

    private static String meaning(String key, Map<String, IssueStatusMutations.Entry> catalog) {
        if ("in_review".equals(key)) {
            return "Delivered; awaiting review.";
        }
        if ("done".equals(key)) {
            return "Finished and accepted.";
        }
        var entry = catalog.get(key);
        return entry == null || IssueStatusReads.CATEGORIES.contains(key) ? "" : line(entry.status().description());
    }

    private static String next(List<Step> steps, int index, Map<String, IssueStatusMutations.Entry> catalog) {
        Step step = steps.get(index);
        if (!text(step.nextStatusKey()).isEmpty()) {
            return step.nextStatusKey();
        }
        if (handsOff(step) && !Set.of("done", "closed").contains(category(step.statusKey(), catalog))) {
            for (int i = index + 1; i < steps.size(); i++) {
                String key = steps.get(i).statusKey();
                if (!key.equals("blocked") && !category(key, catalog).equals("closed")) {
                    return key;
                }
            }
        }
        return "";
    }

    String brief(ReadContext ctx, String workflow, String project, List<Step> steps, Step current,
                 Map<String, IssueStatusMutations.Entry> catalog) {
        String issue = ctx.issuePrefix(jdbc) + "-123";
        String key = current.statusKey();
        var out = new StringBuilder("This project's workflow — ").append(line(workflow));
        if (!line(project).isEmpty()) {
            out.append(" (").append(line(project)).append(")");
        }
        out.append('\n');
        boolean terminal = Set.of("done", "closed").contains(category(key, catalog))
                && text(current.nextStatusKey()).isEmpty() && text(current.backStatusKey()).isEmpty();
        if (terminal || handsOff(current)) {
            String name = name(key, catalog);
            if (terminal) {
                out.append(issue).append(" has reached the terminal status ").append(quote(name));
                if (!name.equals(key)) {
                    out.append(" (").append(key).append(")");
                }
                out.append(". Leave the issue at this status unless a member explicitly asks you to reopen it.\n");
            } else {
                out.append("You are handling the ").append(quote(name)).append(" step of ").append(issue).append(".\n");
            }
            String instructions = clean(current.instructions());
            if (!instructions.isEmpty()) {
                out.append("\nStep instructions:\n> ").append(instructions.replace("\n", "\n> ")).append('\n');
            }
        }
        out.append("\nStatus map for ").append(issue).append(":\n");
        for (int i = 0; i < steps.size(); i++) {
            Step step = steps.get(i);
            String status = step.statusKey();
            String name = name(status, catalog);
            String category = category(status, catalog);
            String meaning = meaning(status, catalog);
            out.append("- `").append(status).append('`');
            if (!name.equals(status)) {
                out.append(' ').append(name);
            }
            if (category.equals("done") || category.equals("closed")) {
                out.append(" (").append(category).append(')');
            }
            if (!meaning.isEmpty()) {
                out.append(" — ").append(meaning);
            }
            out.append(status.equals(key) ? "   ← current\n" : "\n");
            String who = displayName(ctx, step.handler());
            if (!who.isEmpty()) {
                out.append("    Hands off to ").append(who).append('.');
                String hint = firstLine(step.instructions());
                if (!status.equals(key) && !hint.isEmpty()) {
                    out.append(" Their step: ").append(hint);
                }
                out.append('\n');
            }
            String next = next(steps, i, catalog);
            String back = text(step.backStatusKey());
            if (!next.isEmpty() || !back.isEmpty()) {
                out.append("    Routes: ");
                if (!next.isEmpty()) {
                    out.append("next `").append(next).append('`');
                }
                if (!back.isEmpty()) {
                    out.append(next.isEmpty() ? "" : ", ").append("send back `").append(back).append('`');
                }
                out.append(".\n");
            }
        }
        return out.toString();
    }
}
