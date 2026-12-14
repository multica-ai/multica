package ai.multica.server.auth;

import java.net.URI;
import java.net.URISyntaxException;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.util.Locale;
import java.util.regex.Pattern;

final class SessionCookies {
    static final String AUTH = "multica_auth";
    private static final Pattern DOMAIN_LABEL = Pattern.compile("[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?");
    private static final DateTimeFormatter EXPIRES =
            DateTimeFormatter.ofPattern("EEE, dd MMM uuuu HH:mm:ss 'GMT'", Locale.US).withZone(ZoneOffset.UTC);
    private final String path;
    private final String policy;

    SessionCookies(String domain, String origin) {
        path = "; Path=/" + domainAttribute(domain.strip());
        policy = (secure(origin.strip()) ? "; Secure" : "") + "; SameSite=Strict";
    }

    // Keep net/http's attribute order for login, renewal and logout. Older sessions have no sid.
    String[] headers(String token, String csrf, String sessionCsrf, Instant expires, long maxAge) {
        String attributes = path + "; Expires=" + EXPIRES.format(expires) + "; Max-Age=" + maxAge;
        String auth = AUTH + "=" + token + attributes + "; HttpOnly" + policy;
        String legacy = "multica_csrf=" + csrf + attributes + policy;
        return sessionCsrf == null ? new String[]{auth, legacy}
                : new String[]{auth, legacy, "multica_csrf_session=" + sessionCsrf + attributes + policy};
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
