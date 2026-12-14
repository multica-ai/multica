package ai.multica.server.auth;

import java.time.Instant;
import java.util.Map;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.HttpHeaders;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@NoSessionRequired
class LogoutController {
    private final SessionCookies cookies;

    LogoutController(@Value("${COOKIE_DOMAIN:}") String domain, @Value("${FRONTEND_ORIGIN:}") String origin) {
        cookies = new SessionCookies(domain, origin);
    }

    @PostMapping("/auth/logout")
    ResponseEntity<Map<String, String>> logout() {
        return ResponseEntity.ok()
                .header(HttpHeaders.SET_COOKIE, cookies.headers("", "", "", Instant.EPOCH, 0))
                .body(Map.of("message", "logged out"));
    }
}
