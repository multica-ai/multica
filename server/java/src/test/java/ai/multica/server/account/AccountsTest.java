package ai.multica.server.account;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.Instant;
import java.time.OffsetDateTime;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=", "JWT_SECRET=avatar-fixture"})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class AccountsTest {
    @Autowired JdbcClient jdbc;
    @Autowired Accounts accounts;
    @Autowired ObjectMapper json;

    @Test
    void loginAndAccountQueriesExposeTheSameUserWithoutWaitlistInformation() {
        UUID userId = UUID.randomUUID();
        var user = jdbc.sql("""
                INSERT INTO "user" (id, name, email, github_login, github_user_id, cloud_waitlist_email,
                                    created_at, onboarding_questionnaire)
                VALUES (?, 'Alice', ?, 'octo', 812, 'waitlist@example.test',
                        '2025-01-02 11:22:33.90123+00', '{"version":2}'::jsonb) RETURNING *
                """).params(userId, userId + "@example.test").query(accounts::map).single();
        assertThat(accounts.get(userId)).isEqualTo(user);
        assertThat(user.id()).isEqualTo(userId);
        assertThat(user.email()).isEqualTo(userId + "@example.test");
        assertThat(user.name()).isEqualTo("Alice");
        JsonNode response = json.valueToTree(user);
        assertThat(response.size()).isEqualTo(19);
        assertThat(response.required("github_noreply_email").textValue()).isEqualTo("812+octo@users.noreply.github.com");
        assertThat(response.required("avatar_url").isNull()).isTrue();
        assertThat(response.required("whats_new_seen_version").isNull()).isTrue();
        assertThat(response.required("star_prompt_shown_count").asInt()).isZero();
        assertThat(response.required("star_prompt_starred_at").isNull()).isTrue();
        assertThat(response.requiredAt("/onboarding_questionnaire/version").asInt()).isEqualTo(2);
        assertThat(OffsetDateTime.parse(response.required("created_at").asText()).toInstant())
                .isEqualTo(Instant.parse("2025-01-02T11:22:33Z"));
        assertThat(response.has("cloud_waitlist_email")).isFalse();
    }
}
