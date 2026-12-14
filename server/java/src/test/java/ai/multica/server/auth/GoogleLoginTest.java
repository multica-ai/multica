package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.api.Assertions.assertThrows;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.URI;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

class GoogleLoginTest {
    private static final String EXCHANGE = "failed to exchange code with Google";
    private static final String FETCH = "failed to fetch user info from Google";
    private static final String DEFAULT_REDIRECT = "https://app.example.test/callback";
    private HttpServer server;
    private URI base;
    private GoogleLogin google;
    private final AtomicInteger profileRequests = new AtomicInteger();
    private volatile String form;
    private volatile boolean formPost;
    private volatile boolean authorizedGet;
    private volatile Reply tokenReply = new Reply(200, "{\"access_token\":\"example\"}");
    private volatile Reply profileReply = new Reply(200, "{\"email\":\" ALICE@EXAMPLE.TEST \"}");

    private record Reply(int status, String body) {
        void send(HttpExchange exchange) throws IOException {
            byte[] data = body.getBytes(UTF_8);
            try (exchange) {
                exchange.sendResponseHeaders(status, data.length);
                exchange.getResponseBody().write(data);
            }
        }
    }

    @BeforeEach
    void start() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/token", exchange -> {
            formPost = "POST".equals(exchange.getRequestMethod()) && "application/x-www-form-urlencoded"
                    .equals(exchange.getRequestHeaders().getFirst("Content-Type"))
                    && exchange.getRequestHeaders().getFirst("Authorization") == null;
            form = new String(exchange.getRequestBody().readAllBytes(), UTF_8);
            tokenReply.send(exchange);
        });
        server.createContext("/userinfo", exchange -> {
            profileRequests.incrementAndGet();
            authorizedGet = "GET".equals(exchange.getRequestMethod())
                    && "Bearer example".equals(exchange.getRequestHeaders().getFirst("Authorization"));
            profileReply.send(exchange);
        });
        server.start();
        base = URI.create("http://127.0.0.1:" + server.getAddress().getPort());
        google = new GoogleLogin("test-client", "example +", DEFAULT_REDIRECT, base.resolve("/token"),
                base.resolve("/userinfo"));
    }

    @AfterEach
    void stop() {
        server.stop(0);
    }

    private void failure(int status, String code, String message) {
        var error = assertThrows(GoogleLogin.Failure.class, () -> google.exchange("test-code", ""));
        assertThat(error.status()).isEqualTo(status);
        assertThat(error.code()).isEqualTo(code);
        assertThat(error).hasMessage(message).hasNoCause();
    }

    @Test
    void requiresProviderCredentialsBeforeExchangingACode() {
        for (String[] pair : List.of(new String[]{"", "test"}, new String[]{"test", ""})) {
            google = new GoogleLogin(pair[0], pair[1], DEFAULT_REDIRECT, base.resolve("/token"),
                    base.resolve("/userinfo"));
            failure(403, "google_login_not_configured", "Google login is not configured");
        }
        assertThat(form).isNull();
        assertThat(profileRequests.get()).isZero();
    }

    @Test
    void exchangesFormAndUsesOnlyTheReturnedBearerForUserInfo() {
        var profile = google.exchange("a+b=%*", "");
        assertThat(formPost).isTrue();
        assertThat(form).isEqualTo("client_id=test-client&client_secret=example+%2B&code=a%2Bb%3D%25%2A"
                + "&grant_type=authorization_code&redirect_uri=https%3A%2F%2Fapp.example.test%2Fcallback");
        assertThat(authorizedGet).isTrue();
        assertThat(profile.email()).isEqualTo("alice@example.test");
        assertThat(profile.name()).isEmpty();
        assertThat(profile.picture()).isEmpty();

        profileReply = new Reply(200, """
                {"email":" Member@Example.test ", "name":"Alice", "picture":"https://example.test/avatar", "id":"1"}
                """);
        profile = google.exchange("test-code", "http://localhost/auth/callback?a=1&b=2");
        assertThat(form).endsWith("redirect_uri=http%3A%2F%2Flocalhost%2Fauth%2Fcallback%3Fa%3D1%26b%3D2");
        assertThat(profile.email()).isEqualTo("member@example.test");
        assertThat(profile.name()).isEqualTo("Alice");
        assertThat(profile.picture()).isEqualTo("https://example.test/avatar");
        assertThat(profileRequests.get()).isEqualTo(2);
    }

    @Test
    void onlyACompleteBadRequestWithInvalidGrantIsAnActionableClientFailure() {
        tokenReply = new Reply(400, "{\"error\":\"invalid_grant\"}");
        failure(400, "oauth_code_invalid", EXCHANGE);
        for (var reply : List.of(new Reply(401, "{\"error\":\"invalid_client\"}"),
                new Reply(400, "{\"error\":\"redirect_uri_mismatch\"}"),
                new Reply(400, "{\"error\":\"invalid_grant\",\"error\":42}"),
                new Reply(400, "{\"error\":\"invalid_grant\"} {\"other\":1}"),
                new Reply(400, ""), new Reply(400, "<html>provider unavailable</html>"),
                new Reply(429, "{\"error\":\"rate_limit_exceeded\"}"),
                new Reply(500, "{\"error\":\"invalid_grant\"}"))) {
            tokenReply = reply;
            failure(502, "", EXCHANGE);
        }
        assertThat(profileRequests.get()).isZero();
    }

    @Test
    void malformedTokensNeverReachUserInfo() {
        for (String value : List.of("{", "", "{\"access_token\":42}", "{\"access_token\":\"ok\",\"id_token\":1}")) {
            tokenReply = new Reply(200, value);
            failure(502, "", "failed to parse Google token response");
        }
        for (String value : List.of("null", "{}", "{\"access_token\":\"  \"}")) {
            tokenReply = new Reply(200, value);
            failure(502, "", "invalid Google token response");
        }
        assertThat(profileRequests.get()).isZero();
    }

    @Test
    void missingEmailAndInvalidProfilesHaveDifferentStatuses() {
        for (int status : List.of(401, 403, 429, 500, 503)) {
            profileReply = new Reply(status, "{\"email\":\"member@example.test\"}");
            failure(502, "", FETCH);
        }
        for (String value : List.of("{", "", "{\"email\":42}")) {
            profileReply = new Reply(200, value);
            failure(502, "", "failed to parse Google user info");
        }
        profileReply = new Reply(200, "null");
        failure(502, "", "invalid Google user info");
        for (String value : List.of("{}", "{\"email\":\"   \"}", "{\"email\":null}")) {
            profileReply = new Reply(200, value);
            failure(400, "google_account_no_email", "Google did not provide an email address for this sign-in");
        }
    }

    @Test
    void neverForwardsCredentialsAcrossProviderRedirects() {
        server.removeContext("/token");
        server.createContext("/token", exchange -> {
            exchange.getResponseHeaders().set("Location", base.resolve("/userinfo").toString());
            new Reply(307, "").send(exchange);
        });
        failure(502, "", EXCHANGE);
        assertThat(profileRequests.get()).isZero();
    }

    @Test
    void distinguishesTruncatedResponsesFromProviderRejections() {
        server.removeContext("/userinfo");
        server.createContext("/userinfo", GoogleLoginTest::truncated);
        failure(502, "", "failed to parse Google user info");
        server.removeContext("/token");
        server.createContext("/token", GoogleLoginTest::truncated);
        failure(502, "", "failed to read Google token response");
    }

    private static void truncated(HttpExchange exchange) throws IOException {
        try (exchange) {
            exchange.getRequestBody().readAllBytes();
            exchange.getResponseHeaders().set("Connection", "close");
            exchange.sendResponseHeaders(200, 100);
            exchange.getResponseBody().write('{');
        }
    }

    @Test
    void interruptedExchangeCancelsTheProviderCallAndPreservesTheInterruptFlag() throws Exception {
        var started = new CountDownLatch(1);
        var release = new CountDownLatch(1);
        server.removeContext("/token");
        server.createContext("/token", exchange -> {
            started.countDown();
            try (exchange) {
                release.await();
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        });
        var result = new AtomicReference<GoogleLogin.Failure>();
        Thread caller = Thread.startVirtualThread(() -> {
            try {
                google.exchange("example", "");
            } catch (GoogleLogin.Failure e) {
                if (Thread.currentThread().isInterrupted()) {
                    result.set(e);
                }
            }
        });
        try {
            assertThat(started.await(10, TimeUnit.SECONDS)).isTrue();
            caller.interrupt();
            assertThat(caller.join(java.time.Duration.ofSeconds(10))).isTrue();
            assertThat(result.get()).hasMessage(EXCHANGE);
            assertThat(result.get().status()).isEqualTo(502);
            assertThat(profileRequests.get()).isZero();
        } finally {
            release.countDown();
        }
    }
}
