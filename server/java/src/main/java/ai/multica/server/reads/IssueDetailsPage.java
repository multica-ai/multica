package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.reads.IssueDetails.Row;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class IssueDetailsPage {
    private static final String REACTIONS = SqlcQueries.load("issue_reaction.sql").statement("ListIssueReactions", "issue_id");
    private static final SqlcQueries AUTOPILOTS = SqlcQueries.load("autopilot.sql");
    private static final String RULE = AUTOPILOTS.statement("GetAutopilotInWorkspace", "id", "workspace_id");
    private static final String RUN = AUTOPILOTS.statement("GetLatestAutopilotRunForIssueAttribution");
    private final JdbcClient jdbc;
    private final IssueDetails issues;
    private final IssueDetailsProjection projection;
    private final IssueDetailsAttachments files;
    private final IssueDetailsSource source;
    private final IssueDetailsCollaboration collaboration;

    IssueDetailsPage(JdbcClient jdbc, IssueDetails issues, IssueDetailsProjection projection, IssueDetailsAttachments files,
                     IssueDetailsSource source, IssueDetailsCollaboration collaboration) {
        this.jdbc = jdbc;
        this.issues = issues;
        this.projection = projection;
        this.files = files;
        this.source = source;
        this.collaboration = collaboration;
    }

    record Reaction(UUID id, UUID issueId, String actorType, UUID actorId, String emoji, String createdAt) {}
    @JsonInclude(JsonInclude.Include.NON_EMPTY)
    record Origin(UUID autopilotId, String autopilotTitle, String triggerSource, String triggeredAt, String webhookEvent) {}
    private record Event(String event) {}
    record Page(@JsonUnwrapped IssueDetailsProjection.Item issue,
                @JsonInclude(JsonInclude.Include.NON_NULL) List<IssueDetailsProjection.Blocker> blocking,
                @JsonInclude(JsonInclude.Include.NON_EMPTY) List<Reaction> reactions,
                @JsonInclude(JsonInclude.Include.NON_EMPTY) List<IssueDetailsAttachments.File> attachments,
                @JsonInclude(JsonInclude.Include.NON_NULL) IssueDetailsSource.Detail sourceContext,
                @JsonInclude(JsonInclude.Include.NON_NULL) Origin autopilotOrigin) {}

    ResponseEntity<?> get(ReadContext ctx, Row issue, HttpServletRequest request) {
        try {
            if (collaboration.flush(request, issue.id())) {
                issue = issues.byId(ctx, issue.id());
                if (issue == null) {
                    return ResponseEntity.status(404).body(Map.of("error", "issue not found"));
                }
            }
        } catch (IssueDetailsCollaboration.ConfigurationUnavailable e) {
            return ResponseEntity.status(503).body(Map.of("error", "live issue description configuration unavailable"));
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to refresh issue"));
        }
        var item = projection.detail(ctx, issue);
        var blocking = projection.dependents(ctx, issue.id(), item.identifier());
        var reactions = reactions(ctx, issue.id());
        try {
            var attachments = files.list(ctx, issue.id(), request.getHeader("X-Client-Capabilities"));
            var context = source.detail(ctx, issue.id());
            return ResponseEntity.ok(new Page(item, blocking, reactions, attachments, context, origin(ctx, issue)));
        } catch (IssueDetailsAttachments.SigningUnavailable e) {
            return ResponseEntity.status(503).body(Map.of("error", "attachment signing unavailable"));
        } catch (DataAccessException | IOException e) {
            // Captured instructions are part of the issue, so a corrupt snapshot cannot be dropped.
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to load issue source context"));
        }
    }

    private List<Reaction> reactions(ReadContext ctx, UUID issue) {
        var result = new java.util.ArrayList<Reaction>();
        try {
            jdbc.sql(REACTIONS).param("issue_id", issue).query(rs -> {
                if (ctx.workspaceId().equals(rs.getObject("workspace_id", UUID.class))) {
                    result.add(new Reaction(rs.getObject("id", UUID.class), issue, rs.getString("actor_type"),
                            rs.getObject("actor_id", UUID.class), rs.getString("emoji"),
                            ReadContext.timestamp(rs.getTimestamp("created_at"))));
                }
            });
            return result;
        } catch (DataAccessException e) {
            return List.of();
        }
    }

    private Origin origin(ReadContext ctx, Row issue) {
        if (!"autopilot".equals(issue.originType())) {
            return null;
        }
        record Rule(String title, UUID projectId) {}
        record Run(String source, String triggeredAt, String payload) {}
        Rule rule = null;
        Run run = null;
        if (issue.originId() != null) {
            try {
                rule = jdbc.sql(RULE).param("workspace_id", ctx.workspaceId()).param("id", issue.originId())
                        .query((rs, n) -> new Rule(rs.getString("title"), rs.getObject("project_id", UUID.class)))
                        .optional().orElse(null);
            } catch (DataAccessException ignored) {
                // Attribution can survive deletion or loss of access to its automation.
            }
            try {
                run = jdbc.sql(RUN).param("workspace_id", ctx.workspaceId()).param("issue_id", issue.id())
                        .param("autopilot_id", issue.originId()).query((rs, n) -> new Run(rs.getString("source"),
                                ReadContext.timestamp(rs.getTimestamp("triggered_at")), rs.getString("trigger_payload")))
                        .optional().orElse(null);
            } catch (DataAccessException ignored) {
                // Without a run, the issue's creation time is the only known timestamp.
            }
        }
        boolean visible = rule != null && !ctx.hiddenProjectIds().contains(IssueDetails.project(rule.projectId()));
        String event = null;
        if (run != null && "webhook".equals(run.source()) && run.payload() != null) {
            try {
                Event envelope = RequestJson.reader(Event.class).readValue(run.payload());
                event = envelope == null ? null : envelope.event();
            } catch (IOException ignored) {
                // Never return the entire webhook payload.
            }
        }
        return new Origin(visible ? issue.originId() : null, visible ? rule.title() : null,
                run == null ? null : run.source(), run == null || run.triggeredAt() == null ? issue.createdAt() : run.triggeredAt(), event);
    }
}
