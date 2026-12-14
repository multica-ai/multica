package ai.multica.server.auth;

import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonProperty;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.time.Instant;
import java.util.Map;
import java.util.UUID;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class SessionRefreshController {
    private final SessionTokens sessions;

    SessionRefreshController(SessionTokens sessions) {
        this.sessions = sessions;
    }

    record Refresh(@JsonInclude(JsonInclude.Include.NON_NULL) String token,
                   @JsonProperty("expires_at") String expiresAt, boolean renewed,
                   @JsonProperty("check_again_in_seconds") long checkAgainInSeconds) {
        @Override public String toString() { return "Refresh[redacted]"; }
    }

    @PostMapping("/api/auth/refresh")
    ResponseEntity<?> refresh(HttpServletRequest request, HttpServletResponse response) {
        if (!(request.getAttribute(SessionTokens.USER_ID) instanceof UUID userId)) {
            return ResponseEntity.status(401).body(Map.of("error", "user not authenticated"));
        }
        var credential = sessions.extract(request);
        var claims = sessions.parse(credential.token()).orElse(null);
        if (claims == null) {
            return ResponseEntity.badRequest().body(Map.of("error", "only interactive sessions can be refreshed"));
        }
        if (!userId.toString().equals(claims.userId())) {
            return ResponseEntity.status(401).body(Map.of("error", "token does not belong to caller"));
        }
        try {
            var renewal = sessions.renew(claims);
            if (renewal != null) {
                if (credential.fromCookie()) {
                    sessions.setAuthCookies(response, renewal.token());
                }
                return result(credential.fromCookie() ? null : renewal.token(), renewal.expiresAt(), true);
            }
        } catch (SecurityException e) {
            return ResponseEntity.status(403).body(Map.of("error", "account disabled"));
        } catch (IllegalStateException e) {
            // The client can retry while the original session is still alive.
        }
        return result(null, claims.expiresAt(), false);
    }

    private ResponseEntity<Refresh> result(String token, Instant expiry, boolean renewed) {
        return ResponseEntity.ok(new Refresh(token, expiry == null ? "" : expiry.toString(), renewed,
                sessions.checkAgainInSeconds()));
    }
}
