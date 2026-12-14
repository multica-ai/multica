package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

import jakarta.servlet.http.Cookie;
import java.security.GeneralSecurityException;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.Signature;
import java.time.Clock;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.Base64;
import java.util.List;
import java.util.Locale;
import java.util.UUID;
import org.apache.tomcat.util.buf.Asn1Parser;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.http.HttpHeaders;
import org.springframework.mock.env.MockEnvironment;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.mock.web.MockHttpServletResponse;
import software.amazon.awssdk.services.secretsmanager.SecretsManagerClient;
import software.amazon.awssdk.services.secretsmanager.model.GetSecretValueRequest;
import software.amazon.awssdk.services.secretsmanager.model.GetSecretValueResponse;

class CloudFrontCookiesTest {
    private static final Instant NOW = Instant.parse("2026-01-01T00:00:00Z");
    private static final KeyPair KEYS = generate();
    private final MockEnvironment env = new MockEnvironment()
            .withProperty("CLOUDFRONT_KEY_PAIR_ID", "TESTKEY")
            .withProperty("CLOUDFRONT_DOMAIN", "cdn.example.test")
            .withProperty("COOKIE_DOMAIN", ".example.test")
            .withProperty("CLOUDFRONT_PRIVATE_KEY", encodedKey());

    private static KeyPair generate() {
        try {
            var generator = KeyPairGenerator.getInstance("RSA");
            generator.initialize(2048);
            return generator.generateKeyPair();
        } catch (GeneralSecurityException e) {
            throw new AssertionError(e);
        }
    }

    private static String pem(String type, byte[] der) {
        return "-----BEGIN " + type + "-----\n" + Base64.getMimeEncoder().encodeToString(der)
                + "\n-----END " + type + "-----\n";
    }

    static String encodedKey() {
        return Base64.getEncoder().encodeToString(pem("PRIVATE KEY", KEYS.getPrivate().getEncoded()).getBytes(UTF_8));
    }

    private static byte[] decode(String value) {
        return Base64.getDecoder().decode(value.replace('-', '+').replace('_', '=').replace('~', '/'));
    }

    static Instant verifyPolicy(MockHttpServletResponse response) throws Exception {
        var policy = decode(response.getCookie("CloudFront-Policy").getValue());
        var signature = Signature.getInstance("SHA1withRSA");
        signature.initVerify(KEYS.getPublic());
        signature.update(policy);
        assertThat(signature.verify(decode(response.getCookie("CloudFront-Signature").getValue()))).isTrue();
        assertThat(response.getCookie("CloudFront-Key-Pair-Id").getValue()).isEqualTo("TESTKEY");
        String json = new String(policy, UTF_8);
        long expiry = Long.parseLong(json.substring(json.lastIndexOf(':') + 1, json.indexOf('}')));
        assertThat(json).isEqualTo(String.format(Locale.ROOT, """
                {"Statement":[{"Resource":"https://cdn.example.test/*","Condition":{"DateLessThan":{"AWS:EpochTime":%d}}}]}
                """, expiry).strip());
        return Instant.ofEpochSecond(expiry);
    }

    private SessionTokens sessions() {
        return new SessionTokens(UUID.randomUUID().toString(), "1h", ".example.test", "https://app.example.test",
                Clock.fixed(NOW, ZoneOffset.UTC), new CloudFrontCookies(env));
    }

    @Test
    void signsExactlyThreeCookiesForTheConfiguredSessionLifetime() throws Exception {
        // Capture the wire format before MockHttpServletResponse normalizes dates and attribute order.
        var headers = new ArrayList<String>();
        var response = new MockHttpServletResponse() {
            @Override public void addHeader(String name, String value) {
                if (HttpHeaders.SET_COOKIE.equals(name)) {
                    headers.add(value);
                }
                super.addHeader(name, value);
            }
        };
        sessions().refreshCloudFrontIfMissing(new MockHttpServletRequest("GET", "/api/me"), response);
        assertThat(verifyPolicy(response)).isEqualTo(NOW.plusSeconds(3600));
        assertThat(headers.size()).isEqualTo(3);
        for (var header : headers) {
            assertThat(header.substring(header.indexOf(';'))).isEqualTo(
                    "; Path=/; Domain=example.test; Expires=Thu, 01 Jan 2026 01:00:00 GMT; HttpOnly; Secure; SameSite=None");
        }
    }

    @Test
    void signsOneObjectWithItsExactQueryAndValidatesTheAuthority() throws Exception {
        var signer = new CloudFrontCookies(env);
        for (String suffix : List.of("", "?v=2")) {
            String raw = "https://cdn.example.test/files/one.png" + suffix;
            String url = signer.signedUrl(raw, NOW);
            String prefix = raw + (suffix.isEmpty() ? "?" : "&") + "Policy=";
            assertThat(url).startsWith(prefix).endsWith("&Key-Pair-Id=TESTKEY");
            byte[] policy = decode(url.substring(prefix.length(), url.indexOf("&Signature=")));
            assertThat(new String(policy, UTF_8)).isEqualTo("""
                    {"Statement":[{"Resource":"%s","Condition":{"DateLessThan":{"AWS:EpochTime":%d}}}]}
                    """.formatted(raw, NOW.getEpochSecond()).strip());
            var signature = Signature.getInstance("SHA1withRSA");
            signature.initVerify(KEYS.getPublic());
            signature.update(policy);
            assertThat(signature.verify(decode(url.substring(url.indexOf("&Signature=") + 11, url.indexOf("&Key-Pair-Id="))))).isTrue();
        }
        for (String raw : List.of("https://cdn.example.test/*", "https://other.example.test/one",
                "https://cdn.example.test/\"bad", "https://cdn.example.test/a#fragment")) {
            assertThat(signer.signedUrl(raw, NOW)).isNull();
        }
    }

    @Test
    void existingPolicyAndCookielessClientsSkipMissingCookieSigning() {
        var sessions = sessions();
        for (var platform : List.of("cli", "daemon", "web", "mobile", "desktop", "CLI")) {
            var request = new MockHttpServletRequest("GET", "/api/me");
            request.addHeader("X-Client-Platform", platform);
            var response = new MockHttpServletResponse();
            sessions.refreshCloudFrontIfMissing(request, response);
            assertThat(response.getCookies().length).isEqualTo(List.of("cli", "daemon").contains(platform) ? 0 : 3);
        }
        var request = new MockHttpServletRequest("GET", "/api/me");
        request.setCookies(new Cookie("CloudFront-Policy", "present"));
        var response = new MockHttpServletResponse();
        sessions.refreshCloudFrontIfMissing(request, response);
        assertThat(response.getCookies()).isEmpty();
    }

    @Test
    void secretStringTakesPrecedenceAndSupportsPkcs1() throws Exception {
        // Extract PKCS#1 from the test key's PKCS#8 privateKey OCTET STRING.
        var parser = new Asn1Parser(KEYS.getPrivate().getEncoded());
        parser.parseTagSequence();
        parser.parseFullLength();
        parser.parseInt();
        parser.parseTagSequence();
        parser.parseBytes(new byte[parser.parseLength()]);
        String pem = pem("RSA PRIVATE KEY", parser.parseOctetString());
        env.setProperty("CLOUDFRONT_PRIVATE_KEY", "bad-local-key");
        env.setProperty("CLOUDFRONT_PRIVATE_KEY_SECRET", "test-key");
        var client = mock(SecretsManagerClient.class);
        var request = GetSecretValueRequest.builder().secretId("test-key").build();
        when(client.getSecretValue(request)).thenReturn(GetSecretValueResponse.builder().secretString(pem).build());
        var signer = new CloudFrontCookies(env, () -> client);
        verify(client).getSecretValue(request);
        verify(client).close();
        var response = new MockHttpServletResponse();
        signer.sign(response, NOW);
        assertThat(verifyPolicy(response)).isEqualTo(NOW);
    }

    @Test
    void aFailedSecretLookupNeverFallsBackToTheValidLocalKey() {
        env.setProperty("CLOUDFRONT_PRIVATE_KEY_SECRET", "test-key");
        var client = mock(SecretsManagerClient.class);
        when(client.getSecretValue(any(GetSecretValueRequest.class))).thenThrow(new IllegalStateException());
        var signer = new CloudFrontCookies(env, () -> client);
        assertThat(signer.enabled()).isFalse();
        verify(client).close();
    }

    @ParameterizedTest
    @ValueSource(strings = {"CLOUDFRONT_KEY_PAIR_ID", "CLOUDFRONT_DOMAIN", "COOKIE_DOMAIN", "CLOUDFRONT_PRIVATE_KEY"})
    void missingRequiredSettingsDisableSigning(String setting) {
        env.setProperty(setting, "");
        var signer = new CloudFrontCookies(env);
        assertThat(signer.enabled()).isFalse();
        assertThat(signer.signedUrl("https://cdn.example.test/one", NOW)).isNull();
        var response = new MockHttpServletResponse();
        signer.sign(response, NOW);
        assertThat(response.getCookies()).isEmpty();
    }

    @Test
    void malformedAndNonRsaKeysDisableSigning() throws Exception {
        var ec = KeyPairGenerator.getInstance("EC").generateKeyPair();
        for (var value : List.of("bad!", "not a PEM", pem("PRIVATE KEY", ec.getPrivate().getEncoded()))) {
            env.setProperty("CLOUDFRONT_PRIVATE_KEY", Base64.getEncoder().encodeToString(value.getBytes(UTF_8)));
            assertThat(new CloudFrontCookies(env).enabled()).isFalse();
        }
        env.setProperty("CLOUDFRONT_PRIVATE_KEY", "bad!");
        assertThat(new CloudFrontCookies(env).enabled()).isFalse();
    }
}
