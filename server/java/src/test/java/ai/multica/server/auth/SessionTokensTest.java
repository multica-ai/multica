package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.security.MessageDigest;
import java.time.Clock;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.Base64;
import java.util.HexFormat;
import java.util.List;
import java.util.UUID;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.springframework.http.HttpHeaders;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.mock.web.MockHttpServletResponse;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;

class SessionTokensTest {
    private static final UUID USER = UUID.randomUUID();
    private static final String KEY = UUID.randomUUID().toString();
    private static final Instant NOW = Instant.parse("2026-01-01T00:00:00Z");
    private static final ObjectMapper JSON = new ObjectMapper();
    private final SessionTokens tokens = sessions("10m", NOW);

    private SessionTokens sessions(String ttl, Instant now) {
        return new SessionTokens(KEY, ttl, ".example.test", "https://app.example.test",
                Clock.fixed(now, ZoneOffset.UTC));
    }

    // Use an independent compact-JWS encoder for the payload layout emitted by golang-jwt.
    private static String signed(String algorithm, String claims) throws Exception {
        var encoder = Base64.getUrlEncoder().withoutPadding();
        String header = "{\"alg\":\"" + algorithm + "\",\"typ\":\"JWT\"}";
        String message = encoder.encodeToString(header.getBytes(UTF_8)) + "."
                + encoder.encodeToString(claims.getBytes(UTF_8));
        return message + "." + encoder.encodeToString(mac("HmacSHA" + algorithm.substring(2), KEY, message.getBytes(UTF_8)));
    }

    private static byte[] mac(String algorithm, String key, byte[] input) throws Exception {
        Mac mac = Mac.getInstance(algorithm);
        mac.init(new SecretKeySpec(key.getBytes(UTF_8), algorithm));
        return mac.doFinal(input);
    }

    private static String session(long seconds, boolean legacy) throws Exception {
        return signed("HS256", """
                {"email":"alice@example.test","exp":%d,"iat":%d,"name":"Alice",%s"sub":"%s"}
                """.formatted(NOW.plusSeconds(seconds).getEpochSecond(), NOW.minusSeconds(300).getEpochSecond(),
                legacy ? "" : "\"sid\":\"stable\",", USER).strip());
    }

    private static JsonNode verifyIssued(String token) throws Exception {
        String[] parts = token.split("\\.");
        assertThat(parts.length).isEqualTo(3);
        var decoder = Base64.getUrlDecoder();
        assertThat(JSON.readTree(decoder.decode(parts[0])).path("alg").asText()).isEqualTo("HS256");
        byte[] expected = mac("HmacSHA256", KEY, (parts[0] + "." + parts[1]).getBytes(UTF_8));
        assertThat(MessageDigest.isEqual(expected, decoder.decode(parts[2]))).isTrue();
        return JSON.readTree(decoder.decode(parts[1]));
    }

    @Test
    void signsFreshLoginsAndVerifiesEachGoHmacAlgorithm() throws Exception {
        String first = tokens.issue(USER, "alice@example.test", "Alice <阿>");
        String second = tokens.issue(USER, "alice@example.test", "Alice <阿>");
        JsonNode payload = verifyIssued(first);
        assertThat(payload.path("sub").asText()).isEqualTo(USER.toString());
        assertThat(payload.path("name").asText()).isEqualTo("Alice <阿>");
        assertThat(payload.path("iat").asLong()).isEqualTo(NOW.getEpochSecond());
        assertThat(payload.path("exp").asLong()).isEqualTo(NOW.plusSeconds(600).getEpochSecond());
        assertThat(payload.path("sid").asText().matches("[a-f0-9]{32}")).isTrue();
        assertThat(payload.path("sid").equals(verifyIssued(second).path("sid"))).isFalse();
        for (String alg : List.of("HS256", "HS384", "HS512")) {
            var claims = tokens.parse(signed(alg, payload.toString())).orElseThrow();
            assertThat(claims.userId()).isEqualTo(USER.toString());
            assertThat(claims.email()).isEqualTo("alice@example.test");
        }
    }

    @Test
    void rejectsMalformedExpiredNotYetValidAndWrongKeyTokens() throws Exception {
        String valid = session(60, false);
        var other = new SessionTokens(UUID.randomUUID().toString(), "10m", "", "", Clock.fixed(NOW, ZoneOffset.UTC));
        assertThat(other.parse(valid)).isEmpty();
        for (String invalid : List.of("", "garbage", "mul_example", "mat_example", "mcn_example",
                "e30.e30.", valid + ".extra", valid + "=", session(-1, false), session(0, false),
                signed("HS256", "{\"exp\":\"bad\"}"),
                signed("HS256", "{\"nbf\":" + NOW.plusSeconds(1).getEpochSecond() + "}"))) {
            assertThat(tokens.parse(invalid)).isEmpty();
        }
        var disabled = new SessionTokens("", "", "", "");
        assertThat(disabled.enabled()).isFalse();
        assertThat(disabled.parse(valid)).isEmpty();
        assertThatThrownBy(() -> disabled.issue(USER, "", "")).isInstanceOf(IllegalStateException.class);
    }

    @ParameterizedTest
    @CsvSource({"' ',2592000,259200", "invalid,2592000,259200", "-100,2592000,259200", "0,2592000,259200",
            "9999999999,2592000,259200", "720h30m,2593800,259380", "3600,3600,360", "1m,60,6", "1s,60,6",
            "60s500ms,60,6", "87600h,315360000,604800"})
    void ttlAndRenewalCadenceMatchGo(String raw, long lifetime, long cadence) {
        SessionTokens configured = sessions(raw, NOW);
        var claims = configured.parse(configured.issue(USER, "", "")).orElseThrow();
        assertThat(claims.expiresAt()).isEqualTo(NOW.plusSeconds(lifetime));
        assertThat(configured.checkAgainInSeconds()).isEqualTo(cadence);
    }

    private static MockHttpServletRequest cookieRequest(String method, String token, String csrf) {
        var request = new MockHttpServletRequest(method, "/api/me");
        request.setCookies(new jakarta.servlet.http.Cookie("multica_auth", token));
        if (csrf != null) {
            request.addHeader("X-CSRF-Token", csrf);
        }
        return request;
    }

    private static String cookie(MockHttpServletResponse response, String name) {
        return response.getCookie(name).getValue();
    }

    @Test
    void safeRequestsSlideOnlyInsideTheWindowAndPreserveTheSessionCsrfBinding() throws Exception {
        String old = session(300, false);
        var before = new MockHttpServletResponse();
        tokens.setAuthCookies(before, old);
        var response = new MockHttpServletResponse();
        var request = cookieRequest("GET", old, null);
        assertThat(tokens.extract(request).fromCookie()).isTrue();
        Instant expires = tokens.renewCookieIfNeeded(request, response, tokens.parse(old).orElseThrow());
        assertThat(expires).isEqualTo(NOW.plusSeconds(600));
        String next = cookie(response, "multica_auth");
        assertThat(verifyIssued(next).path("sid").asText()).isEqualTo("stable");
        assertThat(response.getCookie("multica_auth").isHttpOnly()).isTrue();
        for (String name : List.of("multica_csrf", "multica_csrf_session")) {
            var readable = response.getCookie(name);
            assertThat(readable.isHttpOnly()).isFalse();
            assertThat(readable.getSecure()).isTrue();
            assertThat(readable.getMaxAge()).isEqualTo(600);
            assertThat(readable.getDomain()).isEqualTo("example.test");
            assertThat(readable.getAttribute("SameSite")).isEqualTo("Strict");
            assertThat(tokens.validateCsrf(cookieRequest("POST", next, readable.getValue()))).isTrue();
        }
        String stable = cookie(before, "multica_csrf_session");
        String legacy = cookie(before, "multica_csrf");
        assertThat(tokens.validateCsrf(cookieRequest("PATCH", next, stable))).isTrue();
        assertThat(tokens.validateCsrf(cookieRequest("PATCH", next, legacy))).isFalse();
        assertThat(tokens.validateCsrf(cookieRequest("PATCH", old, legacy))).isTrue();
        assertThat(tokens.validateCsrf(cookieRequest("PATCH", tokens.issue(USER, "", ""), stable))).isFalse();
        // Expiry remains the authentication filter's 401 decision, even on a write.
        assertThat(tokens.validateCsrf(cookieRequest("POST", session(-1, false), stable))).isTrue();
    }

    @Test
    void csrfMatchesBothWireSignaturesAndRejectsBadInputs() throws Exception {
        String token = session(60, false);
        var response = new MockHttpServletResponse();
        tokens.setAuthCookies(response, token);
        for (String name : List.of("multica_csrf", "multica_csrf_session")) {
            String[] pieces = cookie(response, name).split("\\.");
            byte[] nonce = HexFormat.of().parseHex(pieces[0]);
            assertThat(nonce.length).isEqualTo(16);
            boolean legacy = name.equals("multica_csrf");
            byte[] message = legacy ? nonce : java.nio.ByteBuffer.allocate(7 + nonce.length)
                    .put("stable".getBytes(UTF_8)).put((byte) 0).put(nonce).array();
            byte[] expected = mac("HmacSHA256", legacy ? token : KEY, message);
            assertThat(MessageDigest.isEqual(expected, HexFormat.of().parseHex(pieces[1]))).isTrue();
        }
        for (String method : List.of("GET", "HEAD", "OPTIONS")) {
            assertThat(tokens.validateCsrf(new MockHttpServletRequest(method, "/api/me"))).isTrue();
        }
        for (String value : List.of("", "abcdef", "zz.00", "00.zz", "00.11.22", "00.11")) {
            assertThat(tokens.validateCsrf(cookieRequest("POST", token, value))).isFalse();
        }
        assertThat(tokens.validateCsrf(cookieRequest("DELETE", token, null))).isFalse();
        var noCookie = new MockHttpServletRequest("POST", "/api/me");
        noCookie.addHeader("X-CSRF-Token", cookie(response, "multica_csrf"));
        assertThat(tokens.validateCsrf(noCookie)).isFalse();
    }

    @Test
    void neverSlidesWritesBearersEarlyOrExpiredSessions() throws Exception {
        for (String method : List.of("POST", "PATCH", "PUT", "DELETE", "GET", "HEAD", "OPTIONS")) {
            String token = session(method.equals("GET") ? 301 : 100, false);
            var request = cookieRequest(method, token, null);
            if (method.equals("HEAD") || method.equals("OPTIONS")) {
                request.addHeader("Authorization", "Bearer " + token);
                assertThat(tokens.extract(request).fromCookie()).isFalse();
            }
            var response = new MockHttpServletResponse();
            assertThat(tokens.renewCookieIfNeeded(request, response, tokens.parse(token).orElseThrow())).isNull();
            assertThat(response.getHeaders(HttpHeaders.SET_COOKIE)).isEmpty();
        }
        String token = session(1, false);
        var expired = sessions("10m", NOW.plusSeconds(1));
        assertThat(expired.renewCookieIfNeeded(cookieRequest("GET", token, null), new MockHttpServletResponse(),
                tokens.parse(token).orElseThrow())).isNull();
    }

    @Test
    void refreshMigratesLegacySessionsAndKeepsBrowserCredentialsOutOfTheBody() throws Exception {
        var mvc = MockMvcBuilders.standaloneSetup(new SessionRefreshController(tokens)).build();
        String legacy = session(1, true);
        var before = new MockHttpServletResponse();
        tokens.setAuthCookies(before, legacy);
        assertThat(before.getCookie("multica_csrf_session")).isNull();
        var browser = mvc.perform(post("/api/auth/refresh").requestAttr(SessionTokens.USER_ID, USER)
                        .cookie(before.getCookie("multica_auth")).header("X-CSRF-Token", cookie(before, "multica_csrf")))
                .andExpect(status().isOk()).andReturn().getResponse();
        JsonNode body = JSON.readTree(browser.getContentAsByteArray());
        assertThat(body.has("token")).isFalse();
        assertThat(body.path("renewed").asBoolean()).isTrue();
        assertThat(browser.getCookie("multica_auth").isHttpOnly()).isTrue();
        assertThat(browser.getCookie("multica_csrf_session") != null).isTrue();
        assertThat(verifyIssued(cookie(browser, "multica_auth")).path("sid").asText().isEmpty()).isFalse();

        var desktop = mvc.perform(post("/api/auth/refresh").requestAttr(SessionTokens.USER_ID, USER)
                        .header("Authorization", "Bearer " + session(150, false)).cookie(before.getCookie("multica_auth")))
                .andExpect(status().isOk()).andReturn().getResponse();
        body = JSON.readTree(desktop.getContentAsByteArray());
        assertThat(desktop.getHeaders(HttpHeaders.SET_COOKIE)).isEmpty();
        assertThat(body.path("renewed").asBoolean()).isTrue();
        assertThat(body.path("check_again_in_seconds").asLong()).isEqualTo(60);
        assertThat(body.path("expires_at").asText()).isEqualTo(NOW.plusSeconds(600).toString());
        assertThat(verifyIssued(body.path("token").asText()).path("sid").asText()).isEqualTo("stable");
    }

    @Test
    void refreshNeverExchangesAnOpaqueTokenOrAnUnverifiedIdentity() throws Exception {
        var mvc = MockMvcBuilders.standaloneSetup(new SessionRefreshController(tokens)).build();
        for (String value : List.of("", "mul_example", "mat_example", "mcn_example", session(-1, false))) {
            mvc.perform(post("/api/auth/refresh").requestAttr(SessionTokens.USER_ID, USER)
                            .header("Authorization", "Bearer " + value))
                    .andExpect(status().isBadRequest());
        }
        mvc.perform(post("/api/auth/refresh").header("X-User-ID", USER)
                        .header("Authorization", "Bearer " + session(1, false)))
                .andExpect(status().isUnauthorized());
        mvc.perform(post("/api/auth/refresh").requestAttr(SessionTokens.USER_ID, UUID.randomUUID())
                        .header("Authorization", "Bearer " + session(1, false)))
                .andExpect(status().isUnauthorized());
        for (String token : List.of(session(301, false), signed("HS256", "{\"sub\":\"" + USER + "\"}"))) {
            var result = mvc.perform(post("/api/auth/refresh").requestAttr(SessionTokens.USER_ID, USER)
                            .header("Authorization", "Bearer " + token))
                    .andExpect(status().isOk()).andReturn().getResponse();
            JsonNode body = JSON.readTree(result.getContentAsByteArray());
            assertThat(body.has("token")).isFalse();
            assertThat(body.required("renewed").asBoolean()).isFalse();
            assertThat(body.required("expires_at").asText()).isEqualTo(
                    tokens.parse(token).orElseThrow().expiresAt() == null ? "" : NOW.plusSeconds(301).toString());
        }
    }
}
