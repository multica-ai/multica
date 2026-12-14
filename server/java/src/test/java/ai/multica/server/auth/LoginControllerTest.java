package ai.multica.server.auth;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.account.Accounts;
import ai.multica.server.publicapi.PublicRateLimiter;
import jakarta.servlet.http.Cookie;
import java.time.Clock;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.NullAndEmptySource;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.mock.mockito.MockBean;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.mock.env.MockEnvironment;
import org.springframework.mock.web.MockHttpServletResponse;
import org.springframework.test.context.DynamicPropertyRegistry;
import org.springframework.test.context.DynamicPropertySource;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=", "APP_ENV=test",
        "JWT_SECRET=local-synthetic-session-test", "MULTICA_DEV_VERIFICATION_CODE=123456",
        "ALLOW_SIGNUP=false", "ALLOWED_EMAIL_DOMAINS= Example.Test ", "ALLOWED_EMAILS=one@other.test",
        "ACCESS_ALLOWED_EMAILS=*@example.test,*@other.test", "RATE_LIMIT_AUTH=100", "RATE_LIMIT_AUTH_VERIFY=100",
        "SMTP_HOST=", "RESEND_API_KEY=", "AUTH_TOKEN_TTL=1h", "COOKIE_DOMAIN=.example.test",
        "CLOUDFRONT_KEY_PAIR_ID=TESTKEY", "CLOUDFRONT_DOMAIN=cdn.example.test", "CLOUDFRONT_PRIVATE_KEY_SECRET="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@RecordApplicationEvents
@Transactional
class LoginControllerTest {
    @Autowired MockMvc mvc;
    @Autowired JdbcClient jdbc;
    @Autowired ApplicationEvents events;
    @Autowired SessionTokens sessions;
    @Autowired LoginAccounts login;
    @Autowired Accounts accounts;
    @Autowired VerificationMail mail;
    @Autowired PublicRateLimiter limiter;
    @MockBean GoogleLogin google;
    private final String email = UUID.randomUUID() + "@example.test";

    @DynamicPropertySource
    static void localKey(DynamicPropertyRegistry properties) {
        properties.add("CLOUDFRONT_PRIVATE_KEY", CloudFrontCookiesTest::encodedKey);
    }

    @ParameterizedTest
    @NullAndEmptySource
    @ValueSource(strings = {"prod", "production", "staging", "developmnt"})
    void fixedCodeCannotEnableLoginOutsideExplicitLocalEnvironments(String app) throws Exception {
        var env = new MockEnvironment().withProperty("MULTICA_DEV_VERIFICATION_CODE", "123456")
                .withProperty("JWT_SECRET", UUID.randomUUID().toString());
        if (app != null) {
            env.setProperty("APP_ENV", app);
        }
        var codes = new VerificationCodes(jdbc, env);
        assertThat(codes.hasLocalCode()).isFalse();
        var restricted = MockMvcBuilders.standaloneSetup(
                new LoginController(sessions, accounts, login, codes, mail, google, limiter)).build();
        String body = "{\"email\":\"" + email + "\",\"code\":\"123456\"}";
        restricted.perform(post("/auth/send-code").content(body)).andExpect(status().isServiceUnavailable())
                .andExpect(jsonPath("$.error").value("verification email unavailable"));
        assertThat(jdbc.sql("SELECT count(*) FROM verification_code WHERE email = ?")
                .param(email).query(Integer.class).single()).isZero();
        jdbc.sql("""
                INSERT INTO verification_code(email, code, code_hash, expires_at, purpose)
                VALUES (?, '', ?, now() + interval '10 minutes', 'login')
                """).params(email, codes.digest(email, "654321")).update();
        restricted.perform(post("/auth/verify-code").content(body)).andExpect(status().isBadRequest())
                .andExpect(jsonPath("$.error").value("invalid or expired code")).andExpect(header().doesNotExist("Set-Cookie"));
        assertThat(codes.consume(email, "654321").accepted()).isTrue();
    }

    @Test
    void codeRequiresAnActiveRowAndCanOnlyBeClaimedOnce() throws Exception {
        String body = "{\"email\":\" " + email.toUpperCase() + " \",\"code\":\"123456\"}";
        mvc.perform(post("/auth/verify-code").content(body)).andExpect(status().isBadRequest());
        mvc.perform(post("/auth/send-code").content(body)).andExpect(status().isOk())
                .andExpect(jsonPath("$.message").value("Verification code sent"));
        mvc.perform(post("/auth/send-code").content(body)).andExpect(status().isTooManyRequests());
        long before = Instant.now().getEpochSecond();
        var response = mvc.perform(post("/auth/verify-code").content(body).cookie(new Cookie("multica_signup_source", "sample%2Btest")))
                .andExpect(status().isOk()).andExpect(jsonPath("$.user.email").value(email))
                .andExpect(jsonPath("$.user.name").value(email.split("@")[0])).andExpect(jsonPath("$.token").isString())
                .andReturn().getResponse();
        assertThat(CloudFrontCookiesTest.verifyPolicy(response).getEpochSecond())
                .isBetween(before + 3600, Instant.now().getEpochSecond() + 3600);
        mvc.perform(post("/auth/verify-code").content(body)).andExpect(status().isBadRequest());
        assertThat(events.stream(LoginAccounts.Signup.class).map(LoginAccounts.Signup::source)).containsExactly("sample+test");
    }

    @Test
    void authenticatedReadsRestoreMissingPolicyAndSlideItOnceWithTheSession() throws Exception {
        UUID user = UUID.randomUUID();
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'User', ?)").params(user, email).update();
        var fresh = new Cookie("multica_auth", sessions.issue(user, email, "User"));
        var policy = new Cookie("CloudFront-Policy", "present");
        var restored = mvc.perform(get("/api/me").cookie(fresh)).andExpect(status().isOk()).andReturn().getResponse();
        assertThat(restored.getCookie("multica_auth")).isNull();
        CloudFrontCookiesTest.verifyPolicy(restored);
        mvc.perform(get("/api/me").cookie(fresh, policy)).andExpect(status().isOk())
                .andExpect(header().doesNotExist("Set-Cookie"));
        mvc.perform(get("/api/me").header("Authorization", "Bearer invalid")).andExpect(status().isUnauthorized())
                .andExpect(header().doesNotExist("Set-Cookie"));

        var earlier = new SessionTokens("local-synthetic-session-test", "1h", ".example.test", "",
                Clock.fixed(Instant.now().minusSeconds(2700), ZoneOffset.UTC));
        String old = earlier.issue(user, email, "User");
        var cookie = new Cookie("multica_auth", old);
        var first = new MockHttpServletResponse();
        earlier.setAuthCookies(first, old);
        for (var request : List.of(get("/api/me").cookie(cookie), get("/api/me").cookie(cookie, policy),
                post("/api/auth/refresh").cookie(cookie, policy)
                        .header("X-CSRF-Token", first.getCookie("multica_csrf_session").getValue()))) {
            var response = mvc.perform(request).andExpect(status().isOk()).andReturn().getResponse();
            assertThat(response.getHeaders("Set-Cookie").stream().filter(s -> s.startsWith("CloudFront-")).count())
                    .isEqualTo(3);
            var renewed = sessions.parse(response.getCookie("multica_auth").getValue()).orElseThrow();
            assertThat(CloudFrontCookiesTest.verifyPolicy(response)).isEqualTo(renewed.expiresAt());
        }
        mvc.perform(post("/api/auth/refresh").header("Authorization", "Bearer " + old).cookie(policy))
                .andExpect(status().isOk()).andExpect(jsonPath("$.renewed").value(true))
                .andExpect(header().doesNotExist("Set-Cookie"));
    }

    @Test
    void bearerClientsReceiveMissingPolicyOnlyAfterAuthenticationAndOutsideTheCli() throws Exception {
        UUID user = UUID.randomUUID();
        String raw = "mul_" + UUID.randomUUID();
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'User', ?)").params(user, email).update();
        jdbc.sql("""
                INSERT INTO personal_access_token(user_id, name, token_hash, token_prefix, expires_at)
                VALUES (?, 'Test', ?, ?, now() + interval '1 hour')
                """).params(user, AccountPolicy.hash(raw), raw.substring(0, 12)).update();
        for (String token : List.of(raw, sessions.issue(user, email, "User"))) {
            String authorization = "Bearer " + token;
            var response = mvc.perform(get("/api/me").header("Authorization", authorization))
                    .andExpect(status().isOk()).andReturn().getResponse();
            CloudFrontCookiesTest.verifyPolicy(response);
            assertThat(response.getCookie("multica_auth")).isNull();
            mvc.perform(get("/api/me").header("Authorization", authorization).header("X-Client-Platform", "cli"))
                    .andExpect(status().isOk()).andExpect(header().doesNotExist("Set-Cookie"));
        }
        jdbc.sql("UPDATE personal_access_token SET revoked = true WHERE user_id = ?").param(user).update();
        mvc.perform(get("/api/me").header("Authorization", "Bearer " + raw))
                .andExpect(status().isUnauthorized()).andExpect(header().doesNotExist("Set-Cookie"));
    }

    @Test
    void accessChecksPrecedeRegistrationExceptionsAndCodeConsumption() throws Exception {
        var denied = UUID.randomUUID() + "@denied.test";
        jdbc.sql("INSERT INTO \"user\" (name, email) VALUES ('Existing', ?)").param(denied).update();
        mvc.perform(post("/auth/send-code").content("{\"email\":\"" + denied + "\"}"))
                .andExpect(status().isForbidden()).andExpect(jsonPath("$.error")
                        .value("email address or domain not allowed on this instance"));
        mvc.perform(post("/auth/verify-code").content("{\"email\":\"" + denied + "\",\"code\":\"123456\"}"))
                .andExpect(status().isForbidden());
        mvc.perform(post("/auth/send-code").content("{\"email\":\"one@other.test\"}")).andExpect(status().isOk());
        mvc.perform(post("/auth/send-code").content("{\"email\":\"two@other.test\"}"))
                .andExpect(status().isForbidden()).andExpect(jsonPath("$.error")
                        .value("user registration is disabled on this self-hosted instance"));
    }

    @Test
    void pendingInvitationIsCheckedAgainWhenCreatingTheAccount() throws Exception {
        String invited = UUID.randomUUID() + "@other.test";
        UUID invitation = UUID.randomUUID();
        UUID workspace = UUID.randomUUID();
        UUID inviter = UUID.randomUUID();
        jdbc.sql("INSERT INTO workspace(id, name, slug) VALUES (?, 'Test workspace', ?)")
                .params(workspace, "invitation-" + workspace).update();
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Inviter', ?)")
                .params(inviter, email).update();
        jdbc.sql("""
                INSERT INTO workspace_invitation(id, workspace_id, inviter_id, invitee_email, role, expires_at)
                VALUES (?, ?, ?, ?, 'member', now() + interval '1 hour')
                """).params(invitation, workspace, inviter, invited).update();
        String body = "{\"email\":\"" + invited + "\",\"code\":\"123456\"}";
        mvc.perform(post("/auth/send-code").content(body)).andExpect(status().isOk());
        jdbc.sql("DELETE FROM workspace_invitation WHERE id = ?").param(invitation).update();
        mvc.perform(post("/auth/verify-code").content(body)).andExpect(status().isForbidden());
        assertThat(jdbc.sql("SELECT count(*) FROM \"user\" WHERE email = ?").param(invited).query(Integer.class).single()).isZero();
    }

    @Test
    void providerDefaultsDoNotOverwriteUserProfileAndErrorsKeepTheirCodes() throws Exception {
        when(google.exchange("test", "callback")).thenReturn(new GoogleLogin.Profile(email, "Initial", "https://example.test/a"),
                new GoogleLogin.Profile(email, "Replaced", "https://example.test/b"));
        String body = "{\"code\":\"test\",\"redirect_uri\":\"callback\"}";
        for (int i = 0; i < 2; i++) {
            long before = Instant.now().getEpochSecond();
            var response = mvc.perform(post("/auth/google").content(body)).andExpect(status().isOk())
                    .andExpect(jsonPath("$.user.name").value("Initial"))
                    .andExpect(jsonPath("$.user.avatar_url").value("https://example.test/a")).andReturn().getResponse();
            assertThat(CloudFrontCookiesTest.verifyPolicy(response).getEpochSecond())
                    .isBetween(before + 72 * 3600, Instant.now().getEpochSecond() + 72 * 3600);
        }
        assertThat(events.stream(LoginAccounts.Signup.class).map(LoginAccounts.Signup::method)).containsExactly("google");
        when(google.exchange("denied", null)).thenReturn(new GoogleLogin.Profile("outside@denied.test", "", ""));
        mvc.perform(post("/auth/google").content("{\"code\":\"denied\"}"))
                .andExpect(status().isForbidden()).andExpect(jsonPath("$.code").value("email_not_allowed"));
        when(google.exchange("bad", null)).thenThrow(new GoogleLogin.Failure(400, "oauth_code_invalid", "invalid grant"));
        mvc.perform(post("/auth/google").content("{\"code\":\"bad\"}"))
                .andExpect(status().isBadRequest()).andExpect(jsonPath("$.code").value("oauth_code_invalid"));
    }

    @Test
    void strictTypesAndLockoutHeaders() throws Exception {
        mvc.perform(post("/auth/verify-code").content("{\"code\":123456}"))
                .andExpect(status().isBadRequest()).andExpect(jsonPath("$.error").value("invalid request body"));
        mvc.perform(post("/auth/send-code").content("null")).andExpect(status().isBadRequest())
                .andExpect(jsonPath("$.error").value("email is required"));
        mvc.perform(post("/auth/google").content("{}")).andExpect(status().isBadRequest())
                .andExpect(jsonPath("$.error").value("code is required"));
        jdbc.sql("""
                INSERT INTO verification_code_lockout(email, consecutive_failures, locked_until)
                VALUES (?, 10, now() + interval '15 minutes')
                """).param(email).update();
        mvc.perform(post("/auth/verify-code").content("{\"email\":\"" + email + "\",\"code\":\"123456\"}"))
                .andExpect(status().isTooManyRequests()).andExpect(header().string("Retry-After", "900"));
    }
}
