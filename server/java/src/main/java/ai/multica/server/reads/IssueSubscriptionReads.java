package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueSubscriptionReads {
    static final SqlcQueries SUBSCRIPTIONS = SqlcQueries.load("subscriber.sql");
    private static final String DIRECT = SUBSCRIPTIONS.statement("ListIssueSubscribers", "issue_id");
    private static final String PROJECT = SqlcQueries.load("project_subscriber.sql").statement("ListProjectSubscribersForIssue");
    private static final String PREFERENCES = SqlcQueries.load("notification_preference.sql")
            .statement("ListNotificationPreferencesByUsers", "workspace_id");
    private static final Set<String> PASSIVE = Set.of("creator", "assignee", "commenter", "mentioned");
    private final JdbcClient jdbc;
    private final ObjectMapper json;

    IssueSubscriptionReads(JdbcClient jdbc, ObjectMapper json) {
        this.jdbc = jdbc;
        this.json = json;
    }

    record Subscriber(UUID issueId, String userType, UUID userId, String reason, String createdAt,
                      @JsonInclude(JsonInclude.Include.NON_DEFAULT) boolean projectCovered,
                      @JsonInclude(JsonInclude.Include.NON_NULL) String delivery) {}

    List<Subscriber> projectSubscribers(UUID issue) {
        return jdbc.sql(PROJECT).param("issue_id", issue).query((rs, i) ->
                new Subscriber(issue, "member", rs.getObject("user_id", UUID.class), "project",
                        ReadContext.timestamp(rs.getTimestamp("created_at")), false, "all")).list();
    }

    List<Subscriber> list(IssueDetails.Row issue) {
        var direct = jdbc.sql(DIRECT).param("issue_id", issue.id()).query((rs, i) ->
                new Subscriber(issue.id(), rs.getString("user_type"), rs.getObject("user_id", UUID.class),
                        rs.getString("reason"), ReadContext.timestamp(rs.getTimestamp("created_at")), false, null)).list();
        var watchers = projectSubscribers(issue.id());
        var covered = new HashSet<UUID>();
        watchers.forEach(watcher -> covered.add(watcher.userId()));
        var members = new HashSet<UUID>();
        direct.stream().filter(row -> "member".equals(row.userType())).forEach(row -> members.add(row.userId()));
        var full = fullDelivery(issue.workspaceId(), members);
        var result = new ArrayList<Subscriber>(direct.size() + watchers.size());
        Owner owner = null;
        for (Subscriber row : direct) {
            if (!"member".equals(row.userType())) {
                result.add(row);
                continue;
            }
            boolean project = covered.contains(row.userId());
            String delivery = "all";
            if (!project && "delegated".equals(row.reason())) {
                delivery = "delegated";
            } else if (!project && PASSIVE.contains(row.reason()) && !full.contains(row.userId())) {
                if (owner == null) {
                    owner = owner(issue);
                }
                if (owner.assigned() && !row.userId().equals(owner.id())) {
                    delivery = "key_updates";
                }
            }
            result.add(new Subscriber(issue.id(), "member", row.userId(), row.reason(), row.createdAt(), project, delivery));
        }
        // Direct rows retain their original reason even if their project grants full delivery.
        watchers.stream().filter(row -> !members.contains(row.userId())).forEach(result::add);
        return result;
    }

    private Set<UUID> fullDelivery(UUID workspace, Set<UUID> members) {
        if (members.isEmpty()) {
            return Set.of();
        }
        var full = new HashSet<UUID>();
        try {
            jdbc.sql(PREFERENCES).param("workspace_id", workspace)
                    .param("user_ids", new SqlArrayValue("uuid", members.toArray())).query(rs -> {
                        if (wantsAll(rs.getString("preferences"))) {
                            full.add(rs.getObject("user_id", UUID.class));
                        }
                    });
        } catch (DataAccessException e) {
            // The notification fanout uses default preferences after a failed read.
            return Set.of();
        }
        return full;
    }

    private boolean wantsAll(String preferences) {
        if (preferences == null) {
            return false;
        }
        try {
            var prefs = json.readTree(preferences);
            if (!"all".equals(prefs.path("others_issues").textValue())) {
                return false;
            }
            // Go decodes the whole object into map[string]string. Invalid rows are ignored.
            for (var value : prefs) {
                if (!value.isTextual() && !value.isNull()) {
                    return false;
                }
            }
            return true;
        } catch (JsonProcessingException e) {
            return false;
        }
    }

    private record Owner(boolean assigned, UUID id) {}

    private Owner owner(IssueDetails.Row issue) {
        if (issue.assigneeId() == null) {
            return new Owner(false, null);
        }
        if ("member".equals(issue.assigneeType())) {
            return new Owner(true, issue.assigneeId());
        }
        if (!"agent".equals(issue.assigneeType())) {
            return new Owner(true, null);
        }
        try {
            return jdbc.sql("SELECT owner_id FROM agent WHERE id = ? AND workspace_id = ?")
                    .params(issue.assigneeId(), issue.workspaceId())
                    .query((rs, i) -> new Owner(true, rs.getObject("owner_id", UUID.class))).single();
        } catch (DataAccessException e) {
            // An unreadable agent leaves full delivery in effect.
            return new Owner(false, null);
        }
    }
}
