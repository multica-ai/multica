package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.UTF_8;

import ai.multica.server.RequestJson;
import ai.multica.server.account.Accounts;
import ai.multica.server.publicapi.PublicRateLimiter;
import ai.multica.server.publicapi.PublicRateLimiter.Route;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.io.IOException;
import java.net.URLDecoder;
import java.util.Map;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.ExceptionHandler;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class LoginController {
    private final SessionTokens sessions;
    private final Accounts accounts;
    private final LoginAccounts login;
    private final VerificationCodes codes;
    private final VerificationMail mail;
    private final GoogleLogin google;
    private final PublicRateLimiter limiter;

    LoginController(SessionTokens sessions, Accounts accounts, LoginAccounts login, VerificationCodes codes,
                    VerificationMail mail, GoogleLogin google, PublicRateLimiter limiter) {
        this.sessions = sessions;
        this.accounts = accounts;
        this.login = login;
        this.codes = codes;
        this.mail = mail;
        this.google = google;
        this.limiter = limiter;
    }

    private record Email(String email) {}
    private record Verify(String email, String code) {
        @Override public String toString() { return "Verify[redacted]"; }
    }
    private record OAuth(String code, String redirectUri) {
        @Override public String toString() { return "OAuth[redacted]"; }
    }

    private ResponseEntity<?> check(HttpServletRequest request, Route route) {
        if (!sessions.enabled()) {
            return error(503, "session authentication unavailable");
        }
        return limiter.checkLogin(request, route);
    }

    @NoSessionRequired
    @PostMapping("/auth/send-code")
    ResponseEntity<?> send(HttpServletRequest request) throws IOException {
        var limited = check(request, Route.LOGIN_SEND);
        if (limited != null) {
            return limited;
        }
        var input = RequestJson.read(request, Email.class);
        String email = AccountPolicy.normalize(input == null ? null : input.email());
        if (email.isEmpty()) {
            return error(400, "email is required");
        }
        try {
            login.checkSignup(email);
        } catch (DataAccessException e) {
            return error(500, "failed to lookup user");
        }
        if (!mail.configured() && !codes.hasLocalCode()) {
            return error(503, "verification email unavailable");
        }
        String code;
        try {
            code = codes.create(email);
        } catch (DataAccessException e) {
            return error(500, "failed to store verification code");
        }
        if (code == null) {
            return error(429, "please wait before requesting another code");
        }
        if (mail.configured()) {
            try {
                mail.send(email, code);
            } catch (VerificationMail.DeliveryFailed e) {
                return error(500, "failed to send verification code");
            }
        }
        codes.cleanup();
        return ResponseEntity.ok(Map.of("message", "Verification code sent"));
    }

    @NoSessionRequired
    @PostMapping("/auth/verify-code")
    ResponseEntity<?> verify(HttpServletRequest request, HttpServletResponse response) throws IOException {
        var limited = check(request, Route.LOGIN_VERIFY);
        if (limited != null) {
            return limited;
        }
        var input = RequestJson.read(request, Verify.class);
        String email = AccountPolicy.normalize(input == null ? null : input.email());
        String code = input == null || input.code() == null ? "" : input.code().strip();
        if (email.isEmpty() || code.isEmpty()) {
            return error(400, "email and code are required");
        }
        login.checkAccess(email);
        VerificationCodes.Check result;
        try {
            result = codes.consume(email, code);
        } catch (DataAccessException e) {
            return error(500, "failed to verify code");
        }
        if (result.retrySeconds() > 0) {
            return ResponseEntity.status(429).header("Retry-After", Integer.toString(result.retrySeconds()))
                    .body(Map.of("error", "too many failed attempts, please try again later"));
        }
        if (!result.accepted()) {
            return error(400, "invalid or expired code");
        }
        return complete(request, response, email, null);
    }

    @NoSessionRequired
    @PostMapping("/auth/google")
    ResponseEntity<?> google(HttpServletRequest request, HttpServletResponse response) throws IOException {
        var limited = check(request, Route.LOGIN_GOOGLE);
        if (limited != null) {
            return limited;
        }
        var input = RequestJson.read(request, OAuth.class);
        if (input == null || input.code() == null || input.code().isEmpty()) {
            return error(400, "code is required");
        }
        try {
            var profile = google.exchange(input.code(), input.redirectUri());
            return complete(request, response, AccountPolicy.normalize(profile.email()), profile);
        } catch (GoogleLogin.Failure e) {
            return e.code().isEmpty() ? error(e.status(), e.getMessage())
                    : ResponseEntity.status(e.status()).body(Map.of("error", e.getMessage(), "code", e.code()));
        } catch (LoginAccounts.Denied e) {
            return ResponseEntity.status(403).body(Map.of("error", e.getMessage(), "code", e.code));
        }
    }

    private ResponseEntity<?> complete(HttpServletRequest request, HttpServletResponse response,
                                       String email, GoogleLogin.Profile profile) {
        try {
            var user = login.signIn(email, profile, source(request));
            String token = sessions.issue(user.id(), user.email(), user.name());
            sessions.setLoginCookies(response, token, profile != null);
            return ResponseEntity.ok(Map.of("token", token, "user", user));
        } catch (DataAccessException e) {
            return error(500, "failed to create user");
        } catch (IllegalStateException e) {
            return error(500, "failed to generate token");
        }
    }

    @PostMapping("/api/cli-token")
    ResponseEntity<?> cli(HttpServletRequest request) {
        if (request.getAttribute(Authentication.WORKSPACE) != null) {
            return error(403, "workspace-scoped tokens cannot issue session tokens");
        }
        try {
            var user = accounts.get((UUID) request.getAttribute(SessionTokens.USER_ID));
            return ResponseEntity.ok(Map.of("token", sessions.issue(user.id(), user.email(), user.name())));
        } catch (DataAccessException e) {
            return error(404, "user not found");
        } catch (IllegalStateException e) {
            return error(500, "failed to generate token");
        }
    }

    private static String source(HttpServletRequest request) {
        if (request.getCookies() != null) {
            for (var cookie : request.getCookies()) {
                if ("multica_signup_source".equals(cookie.getName())) {
                    try {
                        String value = URLDecoder.decode(cookie.getValue(), UTF_8);
                        return value.getBytes(UTF_8).length <= 512 ? value : "";
                    } catch (IllegalArgumentException e) {
                        return "";
                    }
                }
            }
        }
        return "";
    }

    @ExceptionHandler(IOException.class)
    ResponseEntity<?> malformed() {
        return error(400, "invalid request body");
    }

    @ExceptionHandler(LoginAccounts.Denied.class)
    ResponseEntity<?> denied(LoginAccounts.Denied e) {
        return error(403, e.getMessage());
    }

    @ExceptionHandler(SecurityException.class)
    ResponseEntity<?> disabled() {
        return error(403, "account disabled");
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
