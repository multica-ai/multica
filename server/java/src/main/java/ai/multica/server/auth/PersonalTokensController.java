package ai.multica.server.auth;

import ai.multica.server.RequestJson;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import com.fasterxml.jackson.core.io.JsonStringEncoder;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.security.ProviderException;
import java.security.SecureRandom;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;
import java.time.format.DateTimeFormatter;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.EmptyResultDataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/tokens")
class PersonalTokensController {
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final Pattern EDGE_SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final DateTimeFormatter RFC3339 =
            DateTimeFormatter.ofPattern("uuuu-MM-dd'T'HH:mm:ssXXX").withZone(ZoneId.systemDefault());
    private static final Duration RENEW_WINDOW = Duration.ofDays(7);
    private static final Duration EXTENSION = Duration.ofDays(90);
    private final JdbcTemplate jdbc;
    private final PersonalTokenRevocations revocations;

    PersonalTokensController(JdbcTemplate jdbc, PersonalTokenRevocations revocations) {
        this.jdbc = jdbc;
        this.revocations = revocations;
    }

    record Create(String name, Long expiresInDays, List<String> scopes, String workspaceId) {}

    private record Workspace(String slug, String name) {}

    record Token(UUID id, String name, String tokenPrefix, List<String> scopes, UUID workspaceId,
            @JsonInclude(JsonInclude.Include.NON_NULL) String workspaceSlug,
            @JsonInclude(JsonInclude.Include.NON_NULL) String workspaceName,
            String expiresAt, String lastUsedAt, String createdAt) {}

    record Created(@JsonUnwrapped Token metadata, String token) {
        @Override public String toString() { return "Created[redacted]"; }
    }

    private record Current(UUID id, UUID userId, Timestamp expiresAt) {}

    record Renewal(String expiresAt, boolean renewed) {}

    @GetMapping({"", "/"})
    ResponseEntity<?> list(HttpServletRequest request) {
        if (!(request.getAttribute(SessionTokens.USER_ID) instanceof UUID user)) {
            return error(401, "user not authenticated");
        }
        try {
            var tokens = jdbc.query("""
                    SELECT t.id, t.name, t.token_prefix, t.scopes, t.workspace_id, t.expires_at,
                           t.last_used_at, t.created_at, w.slug AS workspace_slug, w.name AS workspace_name
                    FROM personal_access_token t
                    LEFT JOIN member m ON m.workspace_id = t.workspace_id AND m.user_id = t.user_id
                      AND m.role IN ('owner', 'admin', 'member', 'guest')
                    LEFT JOIN workspace w ON w.id = m.workspace_id
                    WHERE t.user_id = ? AND NOT t.revoked
                    ORDER BY t.created_at DESC
                    """, (rs, row) -> token(rs, new Workspace(rs.getString("workspace_slug"),
                    rs.getString("workspace_name"))), user);
            return ResponseEntity.ok(tokens);
        } catch (DataAccessException e) {
            return error(500, "failed to list tokens");
        }
    }

    @PostMapping({"", "/"})
    ResponseEntity<?> create(HttpServletRequest request) {
        if (request.getAttribute(Authentication.WORKSPACE) != null) {
            return error(403, "workspace-scoped tokens cannot create new personal access tokens");
        }
        if (!(request.getAttribute(SessionTokens.USER_ID) instanceof UUID user)) {
            return error(401, "user not authenticated");
        }
        Create input;
        try {
            input = RequestJson.read(request, Create.class);
        } catch (IOException e) {
            return error(400, "invalid request body");
        }
        if (input == null || input.name() == null || input.name().isEmpty()) {
            return error(400, "name is required");
        }
        List<String> scopes;
        try {
            scopes = normalize(input.scopes());
        } catch (IllegalArgumentException e) {
            return error(400, e.getMessage());
        }
        String target = trim(input.workspaceId());
        UUID workspace = target.isEmpty() ? null : parseId(target);
        Workspace metadata;
        if (!target.isEmpty()) {
            if (workspace == null) {
                return error(400, "invalid workspace_id");
            }
            try {
                metadata = jdbc.queryForObject("""
                        SELECT w.slug, w.name FROM member m LEFT JOIN workspace w ON w.id = m.workspace_id
                        WHERE m.workspace_id = ? AND m.user_id = ? AND m.role IN ('owner', 'admin', 'member', 'guest')
                        """, (rs, row) -> new Workspace(rs.getString("slug"), rs.getString("name")), workspace, user);
            } catch (EmptyResultDataAccessException e) {
                return error(403, "you are not a member of the requested workspace");
            } catch (DataAccessException e) {
                return error(500, "failed to verify workspace membership");
            }
        } else {
            metadata = new Workspace(null, null);
        }
        byte[] bytes = new byte[20];
        try {
            RANDOM.nextBytes(bytes);
        } catch (ProviderException e) {
            return error(500, "failed to generate token");
        }
        String raw = "mul_" + HexFormat.of().formatHex(bytes);
        Timestamp expiresAt = null;
        if (input.expiresInDays() != null && input.expiresInDays() > 0) {
            // Go computes the requested lifetime as a signed duration in nanoseconds.
            expiresAt = Timestamp.from(Instant.now().plusNanos(input.expiresInDays() * Duration.ofDays(1).toNanos()));
        }
        try {
            var saved = jdbc.queryForObject("""
                    INSERT INTO personal_access_token (user_id, name, token_hash, token_prefix, expires_at, scopes, workspace_id)
                    VALUES (?, ?, ?, ?, ?, ?, ?)
                    RETURNING id, name, token_prefix, scopes, workspace_id, expires_at, last_used_at, created_at
                    """, (rs, row) -> token(rs, metadata), user, input.name(), AccountPolicy.hash(raw),
                    raw.substring(0, 12), expiresAt, scopes.isEmpty() ? null : new SqlArrayValue("text", scopes.toArray()),
                    workspace);
            return ResponseEntity.status(201).body(new Created(saved, raw));
        } catch (DataAccessException e) {
            return error(500, "failed to create token");
        }
    }

    @PostMapping("/current/renew")
    ResponseEntity<?> renew(HttpServletRequest request) {
        if (!(request.getAttribute(SessionTokens.USER_ID) instanceof UUID user)) {
            return error(401, "user not authenticated");
        }
        String header = request.getHeader("Authorization");
        if (header == null || !header.startsWith("Bearer mul_")) {
            return error(400, "only personal access tokens can be renewed");
        }
        String hash = AccountPolicy.hash(header.substring("Bearer ".length()));
        Current token;
        try {
            token = current(hash);
        } catch (EmptyResultDataAccessException e) {
            return error(401, "token is no longer valid");
        } catch (DataAccessException e) {
            return error(500, "failed to look up token");
        }
        if (!user.equals(token.userId())) {
            return error(401, "token does not belong to caller");
        }
        if (token.expiresAt() == null) {
            return ResponseEntity.ok(new Renewal("", false));
        }
        Instant now = Instant.now();
        Timestamp threshold = Timestamp.from(now.plus(RENEW_WINDOW));
        if (token.expiresAt().after(threshold)) {
            return ResponseEntity.ok(new Renewal(timestamp(token.expiresAt()), false));
        }
        try {
            // A racing renewal has moved the row outside this window by the time we acquire the lock.
            Timestamp updated = jdbc.queryForObject("""
                    UPDATE personal_access_token SET expires_at = ?
                    WHERE id = ? AND user_id = ? AND NOT revoked AND expires_at > now() AND expires_at <= ?
                    RETURNING expires_at
                    """, Timestamp.class, Timestamp.from(now.plus(EXTENSION)), token.id(), user, threshold);
            return ResponseEntity.ok(new Renewal(timestamp(updated), true));
        } catch (EmptyResultDataAccessException e) {
            try {
                var expiry = current(hash).expiresAt();
                return ResponseEntity.ok(new Renewal(expiry == null ? "" : timestamp(expiry), false));
            } catch (DataAccessException missing) {
                return error(401, "token is no longer valid");
            }
        } catch (DataAccessException e) {
            return error(500, "failed to renew token");
        }
    }

    @DeleteMapping("/{id}")
    ResponseEntity<?> revoke(HttpServletRequest request, @PathVariable String id) {
        if (!(request.getAttribute(SessionTokens.USER_ID) instanceof UUID user)) {
            return error(401, "user not authenticated");
        }
        UUID tokenId = parseId(id);
        if (tokenId == null) {
            return error(400, "invalid token id");
        }
        try {
            var hashes = jdbc.queryForList("""
                    UPDATE personal_access_token SET revoked = TRUE
                    WHERE id = ? AND user_id = ? RETURNING token_hash
                    """, String.class, tokenId, user);
            hashes.forEach(revocations::invalidate);
            return ResponseEntity.noContent().build();
        } catch (DataAccessException e) {
            return error(500, "failed to revoke token");
        }
    }

    private Current current(String hash) {
        return jdbc.queryForObject("""
                SELECT id, user_id, expires_at FROM personal_access_token
                WHERE token_hash = ? AND NOT revoked AND (expires_at IS NULL OR expires_at > now())
                """, (rs, row) -> new Current(rs.getObject("id", UUID.class), rs.getObject("user_id", UUID.class),
                rs.getTimestamp("expires_at")), hash);
    }

    private static Token token(ResultSet rs, Workspace workspace) throws SQLException {
        var array = rs.getArray("scopes");
        List<String> scopes = List.of("full");
        if (array != null) {
            try {
                var stored = (String[]) array.getArray();
                if (stored.length > 0) {
                    scopes = List.of(stored);
                }
            } finally {
                array.free();
            }
        }
        return new Token(rs.getObject("id", UUID.class), rs.getString("name"), rs.getString("token_prefix"),
                scopes, rs.getObject("workspace_id", UUID.class), workspace.slug(), workspace.name(),
                timestamp(rs.getTimestamp("expires_at")), timestamp(rs.getTimestamp("last_used_at")),
                timestamp(rs.getTimestamp("created_at")));
    }

    private static List<String> normalize(List<String> scopes) {
        if (scopes == null || scopes.isEmpty()) {
            return List.of();
        }
        boolean full = false;
        boolean write = false;
        for (String scope : scopes) {
            switch (trim(scope)) {
                case "full" -> full = true;
                case "mcp:write" -> write = true;
                case "mcp:read" -> { }
                default -> {
                    char[] quoted = JsonStringEncoder.getInstance().quoteAsString(scope == null ? "" : scope);
                    throw new IllegalArgumentException("unsupported token scope \"" + new String(quoted) + "\"");
                }
            }
        }
        if (full) {
            return List.of("full");
        }
        return write ? List.of("mcp:read", "mcp:write") : List.of("mcp:read");
    }

    private static String trim(String value) {
        return value == null ? "" : EDGE_SPACE.matcher(value).replaceAll("");
    }

    private static UUID parseId(String value) {
        if (value.length() == 32) {
            value = value.substring(0, 8) + "-" + value.substring(8, 12) + "-" + value.substring(12, 16)
                    + "-" + value.substring(16, 20) + "-" + value.substring(20);
        }
        return Authentication.parseId(value);
    }

    private static String timestamp(Timestamp value) {
        return value == null ? null : RFC3339.format(value.toInstant());
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
