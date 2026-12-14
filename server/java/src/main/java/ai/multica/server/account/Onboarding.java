package ai.multica.server.account;

import com.fasterxml.jackson.databind.JsonNode;
import java.nio.charset.StandardCharsets;
import java.time.OffsetDateTime;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class Onboarding {
    private static final Set<String> PATHS =
            Set.of("full", "runtime_skipped", "cloud_waitlist", "skip_existing", "invite_accept");
    private final JdbcClient jdbc;
    private final Accounts accounts;
    private final ApplicationEventPublisher events;

    Onboarding(JdbcClient jdbc, Accounts accounts, ApplicationEventPublisher events) {
        this.jdbc = jdbc;
        this.accounts = accounts;
        this.events = events;
    }

    Accounts.User patch(UUID id, JsonNode answers, String platform) {
        // Read the prior state and write under a single row lock so concurrent retries share one transition.
        record Transition(JsonNode prior, Accounts.User user) {}
        var change = jdbc.sql("""
                WITH prior AS (
                    SELECT id, onboarding_questionnaire FROM "user" WHERE id = ? AND deleted_at IS NULL FOR UPDATE
                )
                UPDATE "user" u SET onboarding_questionnaire = COALESCE(?::jsonb, u.onboarding_questionnaire),
                    updated_at = now()
                FROM prior WHERE u.id = prior.id AND u.deleted_at IS NULL
                RETURNING u.*, prior.onboarding_questionnaire AS before_answers
                """).params(id, answers == null ? null : answers.toString())
                .query((rs, row) -> new Transition(accounts.questionnaire(rs.getString("before_answers")),
                        accounts.map(rs, row))).single();
        if (empty(change.prior()) && !empty(answers)) {
            events.publishEvent(new AccountEvent("onboarding_started", id, null,
                    platform == null || platform.isEmpty() ? Map.of() : Map.of("platform", platform), Map.of(), Map.of()));
        }
        var before = new Answers(change.prior());
        var after = new Answers(change.user().onboardingQuestionnaire());
        if (after.complete() && !before.complete()) {
            events.publishEvent(new AccountEvent("onboarding_questionnaire_submitted", id, null,
                    Map.of("role", after.role(), "use_case", after.useCases(),
                            "source_skipped", after.skipped("source"), "role_skipped", after.skipped("role"),
                            "use_case_skipped", after.skipped("use_case"), "source_has_other", after.other("source"),
                            "role_has_other", after.other("role"), "use_case_has_other", after.other("use_case")),
                    Map.of("source", after.sources(), "role", after.role(), "use_case", after.useCases()), Map.of()));
        }
        if (after.versionTwo() && after.sourceResolved() && !before.sourceResolved()) {
            events.publishEvent(new AccountEvent("onboarding_source_submitted", id, null,
                    Map.of("acquisition_source", after.sources(), "source_skipped", after.skipped("source"),
                            "source_has_other", after.other("source")),
                    after.sources().isEmpty() ? Map.of() : Map.of("source", after.sources()), Map.of()));
        }
        return change.user();
    }

    private static boolean empty(JsonNode value) {
        return value == null || value.isNull() || (value.isObject() && value.isEmpty());
    }

    private record Answers(JsonNode raw, String role, List<String> sources, List<String> useCases) {
        Answers(JsonNode raw) {
            this(raw, text(raw.path("role")), values(raw.path("source")), values(raw.path("use_case")));
        }

        private static String text(JsonNode value) {
            return value.isTextual() ? value.textValue() : "";
        }

        private static List<String> values(JsonNode value) {
            if (!value.isArray()) {
                String single = text(value);
                return single.isEmpty() ? List.of() : List.of(single);
            }
            var answers = new ArrayList<String>();
            for (var item : value) {
                if (!item.isTextual() && !item.isNull()) {
                    return List.of();
                }
                answers.add(text(item));
            }
            return List.copyOf(answers);
        }

        boolean versionTwo() {
            var version = raw.path("version");
            return version.isIntegralNumber() && version.canConvertToInt() && version.intValue() == 2;
        }

        boolean skipped(String field) {
            return raw.path(field + "_skipped").booleanValue();
        }

        boolean other(String field) {
            return !text(raw.path(field + "_other")).isEmpty();
        }

        boolean sourceResolved() {
            return !sources.isEmpty() || skipped("source");
        }

        boolean complete() {
            return versionTwo() && (!role.isEmpty() || skipped("role")) && (!useCases.isEmpty() || skipped("use_case"));
        }
    }

    Accounts.User complete(UUID id, UUID workspaceId, String path) {
        record Completion(Accounts.User user, boolean first, boolean waitlisted) {}
        var result = jdbc.sql("""
                WITH prior AS (
                    SELECT id, onboarded_at FROM "user" WHERE id = ? FOR UPDATE
                )
                UPDATE "user" u SET onboarded_at = COALESCE(u.onboarded_at, now()), updated_at = now()
                FROM prior WHERE u.id = prior.id
                RETURNING u.*, prior.onboarded_at IS NULL AS first_completion
                """).param(id).query((rs, row) -> new Completion(accounts.map(rs, row),
                        rs.getBoolean("first_completion"), rs.getString("cloud_waitlist_email") != null)).single();
        if (result.first()) {
            String completion = path != null && PATHS.contains(path) ? path : "unknown";
            var time = OffsetDateTime.parse(result.user().onboardedAt()).toInstant().toString();
            events.publishEvent(new AccountEvent("onboarding_completed", id, workspaceId,
                    Map.of("completion_path", completion, "joined_cloud_waitlist", result.waitlisted()),
                    Map.of(), Map.of("onboarded_at", time)));
        }
        return result.user();
    }

    Accounts.User joinWaitlist(UUID id, String rawEmail, String reason) {
        if (rawEmail == null || rawEmail.isEmpty()) {
            throw new AccountInput.Failure(400, "email is required");
        }
        int[] lower = rawEmail.codePoints().map(Character::toLowerCase).toArray();
        String email = new String(lower, 0, lower.length);
        if (email.getBytes(StandardCharsets.UTF_8).length > 254) {
            throw new AccountInput.Failure(400, "email is too long");
        }
        if (!AccountInput.validAddress(email, false)) {
            throw new AccountInput.Failure(400, "email is invalid");
        }
        if (reason != null && reason.getBytes(StandardCharsets.UTF_8).length > 500) {
            throw new AccountInput.Failure(400, "reason is too long");
        }
        boolean hasReason = reason != null && !reason.isEmpty();
        var user = jdbc.sql("""
                UPDATE "user" SET cloud_waitlist_email = ?, cloud_waitlist_reason = ?, updated_at = now()
                WHERE id = ? AND deleted_at IS NULL RETURNING *
                """).params(email, hasReason ? reason : null, id).query(accounts::map).single();
        events.publishEvent(new AccountEvent("cloud_waitlist_joined", id, null,
                Map.of("has_reason", hasReason), Map.of(), Map.of()));
        return user;
    }
}
