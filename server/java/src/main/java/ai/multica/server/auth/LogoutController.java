package ai.multica.server.auth;

import java.net.URI;
import java.net.URISyntaxException;
import java.util.Map;
import java.util.regex.Pattern;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.HttpHeaders;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class LogoutController {
    private static final Pattern DOMAIN_LABEL = Pattern.compile("[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?");
    private final String cookieAttributes;
    private final String policy;

    LogoutController(@Value("${COOKIE_DOMAIN:}") String domain, @Value("${FRONTEND_ORIGIN:}") String origin) {
        // Preserve net/http's attribute order and its MaxAge=-1 wire representation.
        cookieAttributes = "=; Path=/" + domainAttribute(domain.strip())
                + "; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Max-Age=0";
        policy = (secure(origin.strip()) ? "; Secure" : "") + "; SameSite=Strict";
    }

    @PostMapping("/auth/logout")
    ResponseEntity<Map<String, String>> logout() {
        return ResponseEntity.ok()
                .header(HttpHeaders.SET_COOKIE,
                        "multica_auth" + cookieAttributes + "; HttpOnly" + policy,
                        "multica_csrf" + cookieAttributes + policy,
                        "multica_csrf_session" + cookieAttributes + policy)
                .body(Map.of("message", "logged out"));
    }

    private static boolean secure(String origin) {
        try {
            return "https".equalsIgnoreCase(new URI(origin).getScheme());
        } catch (URISyntaxException e) {
            return false;
        }
    }

    private static String domainAttribute(String raw) {
        // A DNS name must contain a letter. This also excludes IPv4 literals.
        if (raw.length() > 255 || raw.chars().noneMatch(Character::isLetter)) {
            return "";
        }
        String domain = raw.startsWith(".") ? raw.substring(1) : raw;
        String labels = domain.endsWith(".") ? domain.substring(0, domain.length() - 1) : domain;
        for (String label : labels.split("\\.", -1)) {
            if (!DOMAIN_LABEL.matcher(label).matches()) {
                return "";
            }
        }
        return "; Domain=" + domain;
    }
}
