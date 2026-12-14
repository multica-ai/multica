package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.UTF_8;

import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.io.IOException;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.time.Clock;
import java.time.DateTimeException;
import java.time.Duration;
import java.time.Instant;
import java.util.Base64;
import java.util.HexFormat;
import java.util.Optional;
import java.util.TreeMap;
import java.util.UUID;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.HttpHeaders;
import org.springframework.stereotype.Service;

@Service
public final class SessionTokens {
    public static final String USER_ID = "multica.userId";
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final HexFormat HEX = HexFormat.of();
    private static final Base64.Encoder ENCODE = Base64.getUrlEncoder().withoutPadding();
    private static final Base64.Decoder DECODE = Base64.getUrlDecoder();
    private static final String HEADER = ENCODE.encodeToString("{\"alg\":\"HS256\",\"typ\":\"JWT\"}".getBytes(UTF_8));
    private static final ObjectMapper JSON = new ObjectMapper().enable(DeserializationFeature.FAIL_ON_TRAILING_TOKENS);
    private final byte[] secret;
    private final Duration lifetime;
    private final Clock clock;
    private final SessionCookies cookies;
    private final CloudFrontCookies cdn;

    @Autowired
    public SessionTokens(@Value("${JWT_SECRET:}") String key, @Value("${AUTH_TOKEN_TTL:}") String ttl,
                         @Value("${COOKIE_DOMAIN:}") String domain, @Value("${FRONTEND_ORIGIN:}") String origin,
                         CloudFrontCookies cdn) {
        this(key, ttl, domain, origin, Clock.systemUTC(), cdn);
    }

    public SessionTokens(String key, String ttl, String domain, String origin) {
        this(key, ttl, domain, origin, Clock.systemUTC());
    }

    SessionTokens(String key, String ttl, String domain, String origin, Clock clock) {
        this(key, ttl, domain, origin, clock, null);
    }

    SessionTokens(String key, String ttl, String domain, String origin, Clock clock, CloudFrontCookies cdn) {
        // Reject the placeholders denied by the Go server. Never supply a local signing key.
        if (key.strip().equals("change-me-in-production") || key.strip().equals("multica-dev-secret-change-in-production")) {
            throw new IllegalArgumentException("JWT_SECRET is a known insecure placeholder");
        }
        secret = key.isBlank() ? null : key.getBytes(UTF_8);
        lifetime = SessionLifetime.parse(ttl);
        cookies = new SessionCookies(domain, origin);
        this.clock = clock;
        this.cdn = cdn;
    }

    public record Credential(String token, boolean fromCookie) {
        @Override public String toString() { return "Credential[redacted]"; }
    }

    public record Claims(String userId, String email, String name, String sessionId, Instant expiresAt) {
        @Override public String toString() { return "Claims[redacted]"; }
    }

    record Renewal(String token, Instant expiresAt) {
        @Override public String toString() { return "Renewal[redacted]"; }
    }

    public boolean enabled() {
        return secret != null;
    }

    public Credential extract(HttpServletRequest request) {
        String header = request.getHeader(HttpHeaders.AUTHORIZATION);
        if (header != null && header.startsWith("Bearer ")) {
            return new Credential(header.substring(7), false);
        }
        String cookie = authCookie(request);
        return new Credential(cookie, !cookie.isEmpty());
    }

    private static String authCookie(HttpServletRequest request) {
        var values = request.getCookies();
        if (values != null) {
            for (var cookie : values) {
                if (SessionCookies.AUTH.equals(cookie.getName())) {
                    return cookie.getValue() == null ? "" : cookie.getValue();
                }
            }
        }
        return "";
    }

    public Optional<Claims> parse(String token) {
        var payload = verifiedPayload(token);
        if (payload == null) {
            return Optional.empty();
        }
        try {
            Instant now = clock.instant();
            Instant expires = date(payload.get("exp"));
            Instant notBefore = date(payload.get("nbf"));
            if ((expires != null && !expires.isAfter(now)) || (notBefore != null && notBefore.isAfter(now))) {
                return Optional.empty();
            }
            return Optional.of(new Claims(text(payload, "sub"), text(payload, "email"), text(payload, "name"),
                    text(payload, "sid"), expires));
        } catch (DateTimeException e) {
            return Optional.empty();
        }
    }

    private static Instant date(JsonNode value) {
        if (value == null) {
            return null;
        }
        if (!value.isNumber() || !value.canConvertToLong()) {
            throw new DateTimeException("Invalid JWT date");
        }
        return value.doubleValue() == 0 ? null : Instant.ofEpochSecond(value.longValue());
    }

    private static String text(JsonNode payload, String key) {
        var value = payload.path(key);
        return value.isTextual() ? value.textValue() : "";
    }

    // The CSRF binding needs a verified sid even when authentication will reject an expired JWT.
    private JsonNode verifiedPayload(String token) {
        if (!enabled() || token == null || token.indexOf('=') >= 0) {
            return null;
        }
        int first = token.indexOf('.');
        int last = token.lastIndexOf('.');
        if (first <= 0 || last <= first + 1 || token.indexOf('.', first + 1) != last) {
            return null;
        }
        try {
            var header = JSON.readTree(DECODE.decode(token.substring(0, first)));
            String algorithm = switch (text(header, "alg")) {
                case "HS256" -> "HmacSHA256";
                case "HS384" -> "HmacSHA384";
                case "HS512" -> "HmacSHA512";
                default -> null;
            };
            if (algorithm == null || !MessageDigest.isEqual(
                    hmac(algorithm, secret, token.substring(0, last).getBytes(UTF_8)),
                    DECODE.decode(token.substring(last + 1)))) {
                return null;
            }
            var payload = JSON.readTree(DECODE.decode(token.substring(first + 1, last)));
            return payload.isObject() ? payload : null;
        } catch (IOException | IllegalArgumentException e) {
            return null;
        }
    }

    public String issue(UUID userId, String email, String name) {
        return sign(userId.toString(), email, name, "", clock.instant(), false).token();
    }

    private Renewal sign(String user, String email, String name, String sid, Instant now, boolean renewing) {
        if (!enabled()) {
            throw new IllegalStateException("Session authentication unavailable");
        }
        if (AccountPolicy.disabled(user, email)) {
            throw new SecurityException("account disabled");
        }
        Instant expires = Instant.ofEpochSecond(now.plus(lifetime).getEpochSecond());
        var fields = new TreeMap<String, Object>();
        fields.put("sub", user);
        fields.put("sid", sid.isEmpty() ? HEX.formatHex(randomBytes()) : sid);
        fields.put("exp", expires.getEpochSecond());
        fields.put("iat", now.getEpochSecond());
        if (!renewing || (email != null && !email.isEmpty())) {
            fields.put("email", email == null ? "" : email);
        }
        if (!renewing || (name != null && !name.isEmpty())) {
            fields.put("name", name == null ? "" : name);
        }
        try {
            String message = HEADER + "." + ENCODE.encodeToString(JSON.writeValueAsBytes(fields));
            String signature = ENCODE.encodeToString(hmac("HmacSHA256", secret, message.getBytes(UTF_8)));
            return new Renewal(message + "." + signature, expires);
        } catch (JsonProcessingException e) {
            throw new IllegalStateException("Cannot encode session");
        }
    }

    long checkAgainInSeconds() {
        // A minimum TTL of one minute keeps TTL/10 above the five-second floor and inside the renewal window.
        return Math.min(lifetime.dividedBy(10).getSeconds(), Duration.ofDays(7).getSeconds());
    }

    Renewal renew(Claims claims) {
        Instant now = clock.instant();
        if (claims.userId().isBlank() || claims.expiresAt() == null || !claims.expiresAt().isAfter(now)
                || claims.expiresAt().isAfter(now.plus(lifetime.dividedBy(2)))) {
            return null;
        }
        return sign(claims.userId(), claims.email(), claims.name(), claims.sessionId(), now, true);
    }

    public Instant renewCookieIfNeeded(HttpServletRequest request, HttpServletResponse response, Claims claims) {
        if (!safe(request.getMethod()) || !extract(request).fromCookie()) {
            return null;
        }
        try {
            var renewed = renew(claims);
            if (renewed != null) {
                setRenewedCookies(response, renewed);
                return renewed.expiresAt();
            }
        } catch (IllegalStateException | SecurityException e) {
            // A failed rotation must not invalidate the still-live cookie.
        }
        return null;
    }

    void refreshCloudFrontIfMissing(HttpServletRequest request, HttpServletResponse response) {
        if (cdn != null && cdn.enabled()) {
            cdn.refreshIfMissing(request, response, clock.instant().plus(lifetime));
        }
    }

    void setLoginCookies(HttpServletResponse response, String token, boolean google) {
        setAuthCookies(response, token);
        if (cdn != null) {
            // The Google callback in Go uses a fixed policy lifetime.
            cdn.sign(response, clock.instant().plus(google ? Duration.ofHours(72) : lifetime));
        }
    }

    void setRenewedCookies(HttpServletResponse response, Renewal renewal) {
        setAuthCookies(response, renewal.token());
        if (cdn != null) {
            cdn.sign(response, renewal.expiresAt());
        }
    }

    public void setAuthCookies(HttpServletResponse response, String token) {
        JsonNode payload = verifiedPayload(token);
        if (payload == null) {
            throw new IllegalArgumentException("Invalid session token");
        }
        String sid = text(payload, "sid");
        String tokenBound = csrf(token.getBytes(UTF_8), "");
        String sessionBound = sid.isEmpty() ? null : csrf(secret, sid);
        for (String header : cookies.headers(token, tokenBound, sessionBound, clock.instant().plus(lifetime),
                lifetime.getSeconds())) {
            response.addHeader(HttpHeaders.SET_COOKIE, header);
        }
    }

    public boolean validateCsrf(HttpServletRequest request) {
        if (safe(request.getMethod())) {
            return true;
        }
        String presented = request.getHeader("X-CSRF-Token");
        String token = authCookie(request);
        if (!enabled() || token.isEmpty() || presented == null || presented.length() != 97 || presented.charAt(32) != '.') {
            return false;
        }
        try {
            byte[] nonce = HEX.parseHex(presented, 0, 32);
            byte[] expected = HEX.parseHex(presented, 33, 97);
            var payload = verifiedPayload(token);
            String sid = payload == null ? "" : text(payload, "sid");
            if (!sid.isEmpty() && MessageDigest.isEqual(expected, csrfSignature(secret, sid, nonce))) {
                return true;
            }
            return MessageDigest.isEqual(expected, csrfSignature(token.getBytes(UTF_8), "", nonce));
        } catch (IllegalArgumentException e) {
            return false;
        }
    }

    private static boolean safe(String method) {
        return "GET".equals(method) || "HEAD".equals(method) || "OPTIONS".equals(method);
    }

    private static String csrf(byte[] key, String sid) {
        byte[] nonce = randomBytes();
        return HEX.formatHex(nonce) + "." + HEX.formatHex(csrfSignature(key, sid, nonce));
    }

    private static byte[] csrfSignature(byte[] key, String sid, byte[] nonce) {
        // Only the session binding prefixes the nonce with sid and a zero byte.
        return sid.isEmpty() ? hmac("HmacSHA256", key, nonce)
                : hmac("HmacSHA256", key, sid.getBytes(UTF_8), new byte[]{0}, nonce);
    }

    private static byte[] randomBytes() {
        byte[] bytes = new byte[16];
        RANDOM.nextBytes(bytes);
        return bytes;
    }

    private static byte[] hmac(String algorithm, byte[] key, byte[]... parts) {
        try {
            Mac mac = Mac.getInstance(algorithm);
            mac.init(new SecretKeySpec(key, algorithm));
            for (var part : parts) {
                mac.update(part);
            }
            return mac.doFinal();
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException("Session signature unavailable");
        }
    }
}
