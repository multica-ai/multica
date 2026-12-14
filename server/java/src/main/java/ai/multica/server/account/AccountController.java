package ai.multica.server.account;

import ai.multica.server.auth.TaskPermission;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.Timestamp;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.EmptyResultDataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.web.bind.annotation.ExceptionHandler;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PatchMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestAttribute;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/me")
class AccountController {
    private static final Set<String> LANGUAGES = Set.of("en", "zh-Hans", "zh-Hant", "ko", "ja", "fr", "es", "ru", "pt-BR");
    private static final Set<String> TIMEZONES = ZoneId.getAvailableZoneIds();
    private static final Pattern VERSION = Pattern.compile("[0-9]{1,6}\\.[0-9]{1,6}\\.[0-9]{1,6}");
    private final Accounts accounts;
    private final AvatarUrls avatars;
    private final Onboarding onboarding;
    private final JdbcClient jdbc;
    private final ObjectMapper json;

    AccountController(Accounts accounts, AvatarUrls avatars, Onboarding onboarding, JdbcClient jdbc, ObjectMapper json) {
        this.accounts = accounts;
        this.avatars = avatars;
        this.onboarding = onboarding;
        this.jdbc = jdbc;
        this.json = json;
    }

    @TaskPermission
    @GetMapping
    ResponseEntity<?> get(@RequestAttribute("multica.userId") UUID userId) {
        try {
            return ResponseEntity.ok(accounts.get(userId));
        } catch (EmptyResultDataAccessException e) {
            return error(401, "user not found");
        } catch (DataAccessException e) {
            return error(500, "failed to load user");
        }
    }

    @TaskPermission(TaskPermission.Mode.SELF)
    @PatchMapping
    ResponseEntity<?> update(@RequestAttribute("multica.userId") UUID userId, HttpServletRequest request) {
        var body = AccountInput.read(request, json, "name", "avatar_url", "language", "profile_description",
                "timezone", "git_name", "git_email");
        record Profile(String name, String avatar) {}
        Profile current;
        try {
            current = jdbc.sql("SELECT name, avatar_url FROM \"user\" WHERE id = ?").param(userId)
                    .query((rs, row) -> new Profile(rs.getString("name"), rs.getString("avatar_url"))).single();
        } catch (DataAccessException e) {
            return error(404, "user not found");
        }
        String name = body.trimmed("name");
        if ("".equals(name)) {
            return error(400, "name is required");
        }
        String avatar = body.text("avatar_url");
        if (avatar != null) {
            avatar = avatars.accept(avatar, current.avatar());
        }
        String language = body.trimmed("language");
        if (language != null && !LANGUAGES.contains(language)) {
            return error(400, "unsupported language");
        }
        String description = bounded(body, "profile_description", 2000);
        String timezone = body.trimmed("timezone");
        if (timezone != null && !timezone.isEmpty() && !"Local".equals(timezone) && !TIMEZONES.contains(timezone)) {
            return error(400, "invalid timezone");
        }
        String gitName = bounded(body, "git_name", 255);
        if (gitName != null && gitName.chars().anyMatch(c -> "\r\n\0<>".indexOf(c) >= 0)) {
            return error(400, "git_name contains disallowed characters");
        }
        String gitEmail = bounded(body, "git_email", 255);
        if (gitEmail != null && !gitEmail.isEmpty() && (gitEmail.chars().anyMatch(c -> "\r\n\0<> \t".indexOf(c) >= 0)
                || !AccountInput.validAddress(gitEmail, true))) {
            return error(400, "invalid git_email");
        }
        try {
            var updated = jdbc.sql("""
                    UPDATE "user" SET name = ?, avatar_url = COALESCE(?, avatar_url),
                        language = COALESCE(?, language), profile_description = COALESCE(?, profile_description),
                        timezone = CASE WHEN ?::text IS NULL THEN timezone ELSE NULLIF(?, '') END,
                        git_name = CASE WHEN ?::text IS NULL THEN git_name ELSE NULLIF(?, '') END,
                        git_email = CASE WHEN ?::text IS NULL THEN git_email ELSE NULLIF(?, '') END,
                        updated_at = now()
                    WHERE id = ? AND deleted_at IS NULL RETURNING *
                    """).params(name == null ? current.name() : name, avatar, language, description,
                            timezone, timezone, gitName, gitName, gitEmail, gitEmail, userId)
                    .query(accounts::map).single();
            return ResponseEntity.ok(updated);
        } catch (DataAccessException e) {
            return error(500, "failed to update user");
        }
    }

    private static String bounded(AccountInput body, String field, int limit) {
        String value = body.trimmed(field);
        if (value != null && value.codePointCount(0, value.length()) > limit) {
            throw new AccountInput.Failure(400, field + " exceeds " + limit + " characters");
        }
        return value;
    }

    @TaskPermission(TaskPermission.Mode.ACCOUNT_TRIGGER)
    @PostMapping("/whats-new/seen")
    ResponseEntity<?> seen(@RequestAttribute("multica.userId") UUID userId, HttpServletRequest request) {
        String version = AccountInput.read(request, json, "version").text("version");
        if (version == null || !VERSION.matcher(version).matches()) {
            return error(400, "version must be MAJOR.MINOR.PATCH");
        }
        try {
            var updated = jdbc.sql("""
                    UPDATE "user" SET whats_new_seen_version = ?, updated_at = now()
                    WHERE id = ? AND (whats_new_seen_version IS NULL
                        OR string_to_array(whats_new_seen_version, '.')::int[] < string_to_array(?, '.')::int[])
                    RETURNING *
                    """).params(version, userId, version).query(accounts::map).optional();
            return ResponseEntity.ok(updated.orElseGet(() -> accounts.get(userId)));
        } catch (EmptyResultDataAccessException e) {
            return error(401, "user not found");
        } catch (DataAccessException e) {
            return error(500, "failed to update what's new state");
        }
    }

    @PostMapping("/star-prompt/claim")
    ResponseEntity<?> claim(@RequestAttribute("multica.userId") UUID userId) {
        Instant now = Instant.now();
        try {
            var user = jdbc.sql("""
                    UPDATE "user" SET star_prompt_shown_count = star_prompt_shown_count + 1,
                        star_prompt_last_shown_at = now()
                    WHERE id = ? AND star_prompt_starred_at IS NULL AND star_prompt_shown_count < 2
                      AND created_at <= ? AND (star_prompt_last_shown_at IS NULL OR star_prompt_last_shown_at <= ?)
                    RETURNING *
                    """).params(userId, Timestamp.from(now.minus(Duration.ofDays(3))),
                            Timestamp.from(now.minus(Duration.ofDays(30)))).query(accounts::map).single();
            return ResponseEntity.ok(user);
        } catch (EmptyResultDataAccessException e) {
            return error(409, "star prompt is not due");
        } catch (DataAccessException e) {
            return error(500, "failed to claim star prompt");
        }
    }

    @PostMapping("/star-prompt/starred")
    ResponseEntity<?> starred(@RequestAttribute("multica.userId") UUID userId) {
        try {
            return ResponseEntity.ok(jdbc.sql("""
                    UPDATE "user" SET star_prompt_starred_at = COALESCE(star_prompt_starred_at, now())
                    WHERE id = ? RETURNING *
                    """).param(userId).query(accounts::map).single());
        } catch (EmptyResultDataAccessException e) {
            return error(401, "user not found");
        } catch (DataAccessException e) {
            return error(500, "failed to update star prompt");
        }
    }

    @TaskPermission(TaskPermission.Mode.ACCOUNT_TRIGGER)
    @PatchMapping("/onboarding")
    ResponseEntity<?> questionnaire(@RequestAttribute("multica.userId") UUID userId, HttpServletRequest request) {
        var answers = AccountInput.questionnaire(request, json);
        try {
            return ResponseEntity.ok(onboarding.patch(userId, answers, request.getHeader("X-Client-Platform")));
        } catch (DataAccessException e) {
            return error(500, "failed to update onboarding");
        }
    }

    @TaskPermission(TaskPermission.Mode.ACCOUNT_TRIGGER)
    @PostMapping("/onboarding/complete")
    ResponseEntity<?> complete(@RequestAttribute("multica.userId") UUID userId, HttpServletRequest request) {
        var body = AccountInput.completion(request, json);
        String workspace = body.text("workspace_id");
        UUID workspaceId = null;
        if (workspace != null && !workspace.isEmpty()) {
            workspaceId = AccountInput.uuid(workspace);
            if (workspaceId == null) {
                return error(400, "invalid workspace_id");
            }
        }
        try {
            return ResponseEntity.ok(onboarding.complete(userId, workspaceId, body.text("completion_path")));
        } catch (DataAccessException e) {
            return error(500, "failed to complete onboarding");
        }
    }

    @TaskPermission(TaskPermission.Mode.ACCOUNT_TRIGGER)
    @PostMapping("/onboarding/cloud-waitlist")
    ResponseEntity<?> waitlist(@RequestAttribute("multica.userId") UUID userId, HttpServletRequest request) {
        var body = AccountInput.read(request, json, "email", "reason");
        try {
            return ResponseEntity.ok(onboarding.joinWaitlist(userId, body.trimmed("email"), body.trimmed("reason")));
        } catch (DataAccessException e) {
            return error(500, "failed to join waitlist");
        }
    }

    @ExceptionHandler(AccountInput.Failure.class)
    ResponseEntity<?> invalid(AccountInput.Failure failure) {
        return error(failure.status, failure.getMessage());
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
