package ai.multica.server.auth;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import jakarta.servlet.http.Cookie;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.mock.mockito.MockBean;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=", "APP_ENV=test",
        "JWT_SECRET=local-synthetic-session-test", "MULTICA_DEV_VERIFICATION_CODE=123456",
        "ALLOW_SIGNUP=false", "ALLOWED_EMAIL_DOMAINS= Example.Test ", "ALLOWED_EMAILS=one@other.test",
        "ACCESS_ALLOWED_EMAILS=*@example.test,*@other.test", "RATE_LIMIT_AUTH=100", "RATE_LIMIT_AUTH_VERIFY=100",
        "SMTP_HOST=", "RESEND_API_KEY="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@RecordApplicationEvents
@Transactional
class LoginControllerTest {
    @Autowired MockMvc mvc;
    @Autowired JdbcClient jdbc;
    @Autowired ApplicationEvents events;
    @MockBean GoogleLogin google;
    private final String email = UUID.randomUUID() + "@example.test";

    @Test
    void codeRequiresAnActiveRowAndCanOnlyBeClaimedOnce() throws Exception {
        String body = "{\"email\":\" " + email.toUpperCase() + " \",\"code\":\"123456\"}";
        mvc.perform(post("/auth/verify-code").content(body)).andExpect(status().isBadRequest());
        mvc.perform(post("/auth/send-code").content(body)).andExpect(status().isOk())
                .andExpect(jsonPath("$.message").value("Verification code sent"));
        mvc.perform(post("/auth/send-code").content(body)).andExpect(status().isTooManyRequests());
        mvc.perform(post("/auth/verify-code").content(body).cookie(new Cookie("multica_signup_source", "sample%2Btest")))
                .andExpect(status().isOk()).andExpect(jsonPath("$.user.email").value(email))
                .andExpect(jsonPath("$.user.name").value(email.split("@")[0])).andExpect(jsonPath("$.token").isString());
        mvc.perform(post("/auth/verify-code").content(body)).andExpect(status().isBadRequest());
        assertThat(events.stream(LoginAccounts.Signup.class).map(LoginAccounts.Signup::source)).containsExactly("sample+test");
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
            mvc.perform(post("/auth/google").content(body)).andExpect(status().isOk())
                    .andExpect(jsonPath("$.user.name").value("Initial"))
                    .andExpect(jsonPath("$.user.avatar_url").value("https://example.test/a"));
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
