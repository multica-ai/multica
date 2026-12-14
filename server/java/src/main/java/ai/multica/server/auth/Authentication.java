package ai.multica.server.auth;

import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.io.IOException;
import java.util.Map;
import java.util.UUID;
import org.springframework.boot.autoconfigure.web.servlet.error.BasicErrorController;
import org.springframework.context.annotation.Configuration;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.web.method.HandlerMethod;
import org.springframework.web.servlet.HandlerInterceptor;
import org.springframework.web.servlet.config.annotation.InterceptorRegistry;
import org.springframework.web.servlet.config.annotation.WebMvcConfigurer;

@Configuration(proxyBeanMethods = false)
class Authentication implements WebMvcConfigurer, HandlerInterceptor {
    static final String PAT = "multica.pat";
    static final String WORKSPACE = "multica.patWorkspaceId";
    private final TaskAccess tasks;
    private final SessionTokens sessions;
    private final JdbcClient jdbc;
    private final AccountPolicy policy;
    private final ObjectMapper json;

    Authentication(SessionTokens sessions, JdbcClient jdbc, AccountPolicy policy, ObjectMapper json, TaskAccess tasks) {
        this.tasks = tasks;
        this.sessions = sessions;
        this.jdbc = jdbc;
        this.policy = policy;
        this.json = json;
    }

    @Override
    public void addInterceptors(InterceptorRegistry registry) {
        registry.addInterceptor(this);
    }

    private record Account(String email, boolean deleted) {}
    record PersonalToken(UUID id, UUID userId, UUID workspaceId, boolean rest) {}

    @Override
    public boolean preHandle(HttpServletRequest request, HttpServletResponse response, Object handler) throws IOException {
        if (!(handler instanceof HandlerMethod method)
                || method.getBeanType().isAnnotationPresent(NoSessionRequired.class)
                || method.hasMethodAnnotation(NoSessionRequired.class)
                || BasicErrorController.class.isAssignableFrom(method.getBeanType())) {
            return true;
        }
        if (!sessions.enabled()) {
            return error(response, 503, "session authentication unavailable");
        }
        var credential = sessions.extract(request);
        if (credential.token().isEmpty()) {
            return plain(response, 401, "missing authorization");
        }
        if (credential.fromCookie() && !sessions.validateCsrf(request)) {
            return plain(response, 403, "CSRF validation failed");
        }
        if (credential.token().startsWith("mat_")) {
            return taskToken(request, response, credential.token(), method);
        }
        if (credential.token().startsWith("mul_")) {
            return personalToken(request, response, credential.token());
        }
        var claims = sessions.parse(credential.token());
        if (claims.isEmpty()) {
            return plain(response, 401, "invalid token");
        }
        UUID id = parseId(claims.get().userId());
        if (id == null) {
            return plain(response, 401, "invalid claims");
        }
        if (!checkAccount(response, id, claims.get().email())) {
            return false;
        }
        // No authorization decision reads caller-supplied X-User-ID, X-Actor-Source or task headers.
        request.setAttribute(SessionTokens.USER_ID, id);
        if (!credential.fromCookie() || sessions.renewCookieIfNeeded(request, response, claims.get()) == null) {
            sessions.refreshCloudFrontIfMissing(request, response);
        }
        return true;
    }

    static UUID parseId(String value) {
        if (value == null || value.length() != 36) {
            return null;
        }
        try {
            UUID result = UUID.fromString(value);
            return result.toString().equalsIgnoreCase(value) ? result : null;
        } catch (IllegalArgumentException e) {
            return null;
        }
    }

    private boolean taskToken(HttpServletRequest request, HttpServletResponse response, String raw, HandlerMethod method)
            throws IOException {
        TaskActor actor;
        try {
            actor = tasks.lookup(raw);
        } catch (DataAccessException e) {
            return plain(response, 503, "task token lookup unavailable");
        }
        if (actor == null) {
            return plain(response, 401, "invalid token");
        }
        if (!checkAccount(response, actor.userId(), null)) {
            return false;
        }
        try {
            tasks.validateTarget(request, actor);
        } catch (TaskAccess.Denied e) {
            return error(response, e.status(), e.getMessage());
        }
        TaskPermission permission = method.getMethodAnnotation(TaskPermission.class);
        if (permission == null || (!"GET".equals(request.getMethod())
                && (permission.value() == TaskPermission.Mode.READ || permission.value() == TaskPermission.Mode.PREFER_TRIGGER))) {
            return error(response, 403, "only a person signed in to Multica can do this, not an agent run or machine token; "
                    + "ask the user to do it themselves in Multica");
        }
        UUID userId = actor.userId();
        try {
            switch (permission.value()) {
                case DENY_INBOX_DELETE -> {
                    tasks.roles(actor);
                    return error(response, 403, "deleting notifications is only available to human actors");
                }
                case SELF, INBOX -> {
                    if (!tasks.requireSelf(actor)) {
                        if (permission.value() == TaskPermission.Mode.INBOX) {
                            tasks.roles(actor);
                            return error(response, 403, TaskAccess.INBOX_DENIED);
                        }
                        return error(response, 403, TaskAccess.SELF_DENIED);
                    }
                    request.setAttribute(TaskActor.RECORD_FOR, userId);
                }
                case TRIGGER, ACCOUNT_TRIGGER, PREFER_TRIGGER -> {
                    UUID trigger = tasks.trigger(actor);
                    if (trigger != null) {
                        userId = trigger;
                        request.setAttribute(TaskActor.RECORD_FOR, trigger);
                    } else if (permission.value() != TaskPermission.Mode.PREFER_TRIGGER) {
                        // The workspace middleware precedes the handler's trigger guard in Go.
                        if (permission.value() == TaskPermission.Mode.TRIGGER) {
                            tasks.roles(actor);
                        }
                        return error(response, 403, TaskAccess.TRIGGER_DENIED);
                    }
                }
                case READ, WORKSPACE -> { /* Workspace grants are capped by every run participant. */ }
            }
        } catch (TaskAccess.Denied e) {
            return error(response, e.status(), e.getMessage());
        }
        request.setAttribute(SessionTokens.USER_ID, userId);
        request.setAttribute(TaskActor.ATTRIBUTE, actor);
        sessions.refreshCloudFrontIfMissing(request, response);
        return true;
    }

    private boolean personalToken(HttpServletRequest request, HttpServletResponse response, String raw) throws IOException {
        PersonalToken token;
        try {
            token = jdbc.sql("""
                    SELECT id, user_id, workspace_id,
                        (coalesce(cardinality(scopes), 0) = 0 OR 'full' = ANY(scopes)) AS rest
                    FROM personal_access_token WHERE token_hash = ? AND NOT revoked
                      AND (expires_at IS NULL OR expires_at > now())
                    """).param(AccountPolicy.hash(raw)).query(PersonalToken.class).optional().orElse(null);
        } catch (DataAccessException e) {
            return plain(response, 503, "pat lookup unavailable");
        }
        if (token == null) {
            return plain(response, 401, "invalid token");
        }
        if (!checkAccount(response, token.userId(), null)) {
            return false;
        }
        if (!token.rest()) {
            return error(response, 403, "token scope does not allow REST API access");
        }
        request.setAttribute(SessionTokens.USER_ID, token.userId());
        request.setAttribute(PAT, token);
        request.setAttribute(WORKSPACE, token.workspaceId());
        try {
            jdbc.sql("""
                    UPDATE personal_access_token SET last_used_at = now()
                    WHERE id = ? AND (last_used_at IS NULL OR last_used_at < now() - interval '10 minutes')
                    """).param(token.id()).update();
        } catch (DataAccessException ignored) {
            // Usage telemetry is best effort. Authorization always consults the live token row.
        }
        sessions.refreshCloudFrontIfMissing(request, response);
        return true;
    }

    private boolean checkAccount(HttpServletResponse response, UUID id, String claimEmail) throws IOException {
        Account account;
        try {
            account = jdbc.sql("SELECT email, deleted_at IS NOT NULL AS deleted FROM \"user\" WHERE id = ?")
                    .param(id).query(Account.class).optional().orElse(null);
        } catch (DataAccessException e) {
            return error(response, 503, "failed to verify account access");
        }
        if (account != null && account.deleted()) {
            return coded(response, 401, "account deleted", "account_deleted");
        }
        String email = claimEmail == null || claimEmail.isEmpty() ? (account == null ? "" : account.email()) : claimEmail;
        if (AccountPolicy.disabled(id.toString(), email)) {
            return error(response, 403, "account disabled");
        }
        if (!policy.allows(email)) {
            return coded(response, 403, "this account is not allowed to access this instance", "access_not_allowed");
        }
        if (account == null) {
            return error(response, 401, "user not found");
        }
        return true;
    }

    private boolean plain(HttpServletResponse response, int status, String message) throws IOException {
        response.setHeader("X-Content-Type-Options", "nosniff");
        response.setContentType("text/plain; charset=utf-8");
        response.setStatus(status);
        response.getOutputStream().write(json.writeValueAsBytes(Map.of("error", message)));
        response.getOutputStream().write('\n');
        return false;
    }

    private boolean error(HttpServletResponse response, int status, String message) throws IOException {
        return coded(response, status, message, null);
    }

    private boolean coded(HttpServletResponse response, int status, String message, String code) throws IOException {
        response.setContentType("application/json");
        response.setStatus(status);
        response.getOutputStream().write(json.writeValueAsBytes(code == null ? Map.of("error", message)
                : Map.of("error", message, "code", code)));
        return false;
    }
}
