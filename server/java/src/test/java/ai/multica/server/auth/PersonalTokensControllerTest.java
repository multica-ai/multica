package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.delete;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.sql.Timestamp;
import java.time.Duration;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.transaction.annotation.Propagation;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=personal-token-test-signing-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@Transactional
class PersonalTokensControllerTest {
    @Autowired MockMvc mvc;
    @Autowired ObjectMapper json;
    @Autowired JdbcTemplate jdbc;
    @Autowired SessionTokens sessions;
    @Autowired PersonalTokensController controller;
    private final UUID user = UUID.randomUUID();
    private String bearer;

    @BeforeEach
    void setup() {
        bearer = "Bearer " + sessions.issue(user, user + "@example.com", "Owner");
    }

    private void insertUser() {
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Owner', ?)", user, user + "@example.com");
    }

    private JsonNode create(String input) throws Exception {
        var result = mvc.perform(post("/api/tokens").header("Authorization", bearer)
                        .contentType("application/json").content(input))
                .andExpect(status().isCreated()).andReturn();
        return json.readTree(result.getResponse().getContentAsString(UTF_8));
    }

    @Test
    void returnsTheSecretOnlyOnCreationAndHonorsWorkspaceMembership() throws Exception {
        insertUser();
        UUID workspace = UUID.randomUUID();
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Team', ?)", workspace, "team-" + workspace);
        jdbc.update("INSERT INTO member (user_id, workspace_id, role) VALUES (?, ?, 'guest')", user, workspace);
        var created = create("""
                {"name":"CLI","workspace_id":" %s ","expires_in_days":3,"scopes":["mcp:write","full"]}
                """.formatted(workspace));
        String raw = created.required("token").textValue();
        assertThat(raw.matches("mul_[a-f0-9]{40}")).isTrue();
        assertThat(created.required("token_prefix").asText()).isEqualTo(raw.substring(0, 12));
        assertThat(created.required("scopes")).isEqualTo(json.valueToTree(List.of("full")));
        assertThat(created.required("workspace_name").asText()).isEqualTo("Team");
        assertThat(created.required("workspace_slug").asText()).isEqualTo("team-" + workspace);
        assertThat(created.required("workspace_id").asText()).isEqualTo(workspace.toString());
        assertThat(created.required("last_used_at").isNull()).isTrue();
        assertThat(created.has("token_hash")).isFalse();
        var id = UUID.fromString(created.required("id").asText());
        assertThat(jdbc.queryForObject("SELECT token_hash FROM personal_access_token WHERE id = ?", String.class, id))
                .isEqualTo(AccountPolicy.hash(raw));
        mvc.perform(get("/api/tokens").header("Authorization", bearer))
                .andExpect(status().isOk()).andExpect(jsonPath("$[0].id").value(id.toString()))
                .andExpect(jsonPath("$[0].token").doesNotExist())
                .andExpect(jsonPath("$[0].token_hash").doesNotExist())
                .andExpect(jsonPath("$[0].workspace_name").value("Team"));
        mvc.perform(post("/api/tokens").header("Authorization", "Bearer " + raw).content("{}"))
                .andExpect(status().isForbidden()).andExpect(jsonPath("$.error")
                        .value("workspace-scoped tokens cannot create new personal access tokens"));
        jdbc.update("DELETE FROM member WHERE user_id = ? AND workspace_id = ?", user, workspace);
        mvc.perform(get("/api/tokens").header("Authorization", bearer))
                .andExpect(jsonPath("$[0].workspace_id").value(workspace.toString()))
                .andExpect(jsonPath("$[0].workspace_name").doesNotExist())
                .andExpect(jsonPath("$[0].workspace_slug").doesNotExist());
    }

    @Test
    void omittedScopesAreStoredAsNullAndNarrowScopesCannotUseRest() throws Exception {
        insertUser();
        var permanent = create("{\"name\":\"Test\",\"expires_in_days\":-1}");
        assertThat(permanent.required("scopes")).isEqualTo(json.valueToTree(List.of("full")));
        assertThat(permanent.required("expires_at").isNull()).isTrue();
        assertThat(permanent.required("workspace_id").isNull()).isTrue();
        assertThat(jdbc.queryForObject("SELECT scopes IS NULL FROM personal_access_token WHERE user_id = ?",
                Boolean.class, user)).isTrue();
        var narrow = create("""
                {"Name":"Narrow","scopes":[" mcp:write ","mcp:read","mcp:write"],"expires_in_days":0}
                """);
        assertThat(narrow.required("scopes")).isEqualTo(json.valueToTree(List.of("mcp:read", "mcp:write")));
        assertThat(narrow.required("expires_at").isNull()).isTrue();
        mvc.perform(get("/api/tokens").header("Authorization", "Bearer " + narrow.required("token").asText()))
                .andExpect(status().isForbidden())
                .andExpect(jsonPath("$.error").value("token scope does not allow REST API access"));
    }

    @Test
    void rejectsInvalidInputsWithoutMintingAnything() throws Exception {
        insertUser();
        var cases = Map.of(
                "{", "invalid request body",
                "null", "name is required",
                "{}", "name is required",
                "{\"name\":5}", "invalid request body",
                "{\"name\":\"n\",\"expires_in_days\":\"1\"}", "invalid request body",
                "{\"name\":\"n\",\"scopes\":[\"full\",\"other\"]}", "unsupported token scope \"other\"",
                "{\"name\":\"n\",\"workspace_id\":\"broken\"}", "invalid workspace_id");
        for (var entry : cases.entrySet()) {
            mvc.perform(post("/api/tokens").header("Authorization", bearer).content(entry.getKey()))
                    .andExpect(status().isBadRequest()).andExpect(jsonPath("$.error").value(entry.getValue()));
        }
        mvc.perform(post("/api/tokens").header("Authorization", bearer)
                        .content("{\"name\":\"n\",\"workspace_id\":\"" + UUID.randomUUID() + "\"}"))
                .andExpect(status().isForbidden())
                .andExpect(jsonPath("$.error").value("you are not a member of the requested workspace"));
        mvc.perform(get("/api/tokens").header("Authorization", bearer))
                .andExpect(status().isOk()).andExpect(jsonPath("$").isEmpty());
    }

    @Test
    void revocationIsOwnerScopedAndIdempotentAndRejectsTheOldBearer() throws Exception {
        insertUser();
        var created = create("{\"name\":\"Owner\"}");
        String id = created.required("id").asText();
        String token = "Bearer " + created.required("token").asText();
        var wrongUser = new MockHttpServletRequest();
        wrongUser.setAttribute(SessionTokens.USER_ID, UUID.randomUUID());
        assertThat(controller.revoke(wrongUser, id).getStatusCode().value()).isEqualTo(204);
        mvc.perform(get("/api/tokens").header("Authorization", token)).andExpect(status().isOk());
        mvc.perform(delete("/api/tokens/invalid").header("Authorization", bearer))
                .andExpect(status().isBadRequest()).andExpect(jsonPath("$.error").value("invalid token id"));
        for (String key : List.of(id, id, UUID.randomUUID().toString())) {
            mvc.perform(delete("/api/tokens/{id}", key).header("Authorization", bearer))
                    .andExpect(status().isNoContent());
        }
        mvc.perform(get("/api/tokens").header("Authorization", token)).andExpect(status().isUnauthorized());
        mvc.perform(get("/api/tokens").header("Authorization", bearer)).andExpect(jsonPath("$").isEmpty());
    }

    @Test
    void renewsOnceInsideSevenDaysAndLeavesLongLivedAndPermanentTokensAlone() throws Exception {
        insertUser();
        var soon = create("{\"name\":\"Soon\",\"expires_in_days\":3}");
        String auth = "Bearer " + soon.required("token").asText();
        var renewed = mvc.perform(post("/api/tokens/current/renew").header("Authorization", auth))
                .andExpect(status().isOk()).andExpect(jsonPath("$.renewed").value(true))
                .andReturn().getResponse();
        String expiry = json.readTree(renewed.getContentAsString(UTF_8)).required("expires_at").asText();
        assertThat(Duration.between(Instant.now(), Instant.parse(expiry)).toHours()).isBetween(2159L, 2160L);
        mvc.perform(post("/api/tokens/current/renew").header("Authorization", auth))
                .andExpect(status().isOk()).andExpect(jsonPath("$.renewed").value(false))
                .andExpect(jsonPath("$.expires_at").value(expiry));
        var permanent = create("{\"name\":\"Permanent\"}");
        mvc.perform(post("/api/tokens/current/renew").header("Authorization", "Bearer " + permanent.get("token").asText()))
                .andExpect(status().isOk()).andExpect(jsonPath("$.renewed").value(false))
                .andExpect(jsonPath("$.expires_at").value(""));
        mvc.perform(post("/api/tokens/current/renew").header("Authorization", bearer))
                .andExpect(status().isBadRequest())
                .andExpect(jsonPath("$.error").value("only personal access tokens can be renewed"));
    }

    private ResponseEntity<?> renew(UUID caller, String raw) {
        var request = new MockHttpServletRequest("POST", "/api/tokens/current/renew");
        request.addHeader("Authorization", "Bearer " + raw);
        request.setAttribute(SessionTokens.USER_ID, caller);
        return controller.renew(request);
    }

    @Test
    void renewRechecksRevocationExpiryAndOwnershipAfterAuthentication() throws Exception {
        insertUser();
        String raw = create("{\"name\":\"Test\",\"expires_in_days\":1}").required("token").asText();
        var mismatch = renew(UUID.randomUUID(), raw);
        assertThat(mismatch.getStatusCode().value()).isEqualTo(401);
        assertThat(mismatch.getBody()).isEqualTo(Map.of("error", "token does not belong to caller"));
        jdbc.update("UPDATE personal_access_token SET expires_at = now() - interval '1 hour' WHERE user_id = ?", user);
        assertThat(renew(user, raw).getStatusCode().value()).isEqualTo(401);
        mvc.perform(get("/api/tokens").header("Authorization", bearer)).andExpect(jsonPath("$[0].name").value("Test"));
        jdbc.update("UPDATE personal_access_token SET revoked = true, expires_at = null WHERE user_id = ?", user);
        assertThat(renew(user, raw).getStatusCode().value()).isEqualTo(401);
    }

    @Test
    @Transactional(propagation = Propagation.NOT_SUPPORTED)
    void eightConcurrentRenewalsAdvanceTheStoredExpiryExactlyOnce() throws Exception {
        // Separate PostgreSQL sessions must all see this one fixture.
        String raw = "mul_" + UUID.randomUUID();
        UUID id = UUID.randomUUID();
        insertUser();
        try (var threads = Executors.newVirtualThreadPerTaskExecutor()) {
            jdbc.update("""
                    INSERT INTO personal_access_token (id, user_id, name, token_hash, token_prefix, expires_at)
                    VALUES (?, ?, 'Concurrent renewal', ?, ?, now() + interval '2 days')
                    """, id, user, AccountPolicy.hash(raw), raw.substring(0, 12));
            var barrier = new CyclicBarrier(8);
            var results = new ArrayList<Future<ResponseEntity<?>>>();
            for (int i = 0; i < 8; i++) {
                results.add(threads.submit(() -> {
                    barrier.await();
                    return renew(user, raw);
                }));
            }
            int winners = 0;
            var expiries = new ArrayList<Instant>();
            for (var future : results) {
                var response = future.get();
                assertThat(response.getStatusCode().value()).isEqualTo(200);
                JsonNode body = json.valueToTree(response.getBody());
                if (body.required("renewed").booleanValue()) {
                    winners++;
                }
                expiries.add(Instant.parse(body.required("expires_at").asText()));
            }
            assertThat(winners).isOne();
            var actual = jdbc.queryForObject("""
                    SELECT expires_at FROM personal_access_token WHERE id = ? AND user_id = ?
                    """, Timestamp.class, id, user);
            assertThat(expiries).containsOnly(actual.toInstant().truncatedTo(ChronoUnit.SECONDS));
        } finally {
            jdbc.update("DELETE FROM personal_access_token WHERE id = ? AND user_id = ?", id, user);
            jdbc.update("DELETE FROM \"user\" WHERE id = ?", user);
        }
    }
}
