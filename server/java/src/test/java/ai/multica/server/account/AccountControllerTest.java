package ai.multica.server.account;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.patch;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.converter.json.MappingJackson2HttpMessageConverter;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=", "JWT_SECRET=avatar-fixture",
        "S3_BUCKET=", "LOCAL_UPLOAD_BASE_URL=", "MULTICA_PUBLIC_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@RecordApplicationEvents
@Transactional
class AccountControllerTest {
    @Autowired AccountController controller;
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper json;
    @Autowired ApplicationEvents events;
    private final UUID id = UUID.randomUUID();
    private MockMvc mvc;

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?)")
                .params(id, id + "@example.test").update();
        mvc = MockMvcBuilders.standaloneSetup(controller)
                .setMessageConverters(new MappingJackson2HttpMessageConverter(json)).build();
    }

    private JsonNode call(MockHttpServletRequestBuilder request, int status) throws Exception {
        var response = mvc.perform(request.requestAttr("multica.userId", id)).andReturn().getResponse();
        assertThat(response.getStatus()).isEqualTo(status);
        return json.readTree(response.getContentAsByteArray());
    }

    private JsonNode update(Map<String, String> values, int status) throws Exception {
        return call(patch("/api/me").content(json.writeValueAsBytes(values)), status);
    }

    @Test
    void profilePatchTrimsUnicodeAndPreservesNullAndAbsentFields() throws Exception {
        var saved = update(Map.of("name", "\u00a0Alice Smith ", "profile_description", "😀".repeat(2000),
                "language", " zh-Hant ", "timezone", " Asia/Shanghai ",
                "git_name", " Alice ", "git_email", " alice@example.test "), 200);
        assertThat(saved.required("name").asText()).isEqualTo("Alice Smith");
        assertThat(saved.required("language").asText()).isEqualTo("zh-Hant");
        assertThat(saved.required("profile_description").asText()).isEqualTo("😀".repeat(2000));
        assertThat(saved.required("git_email").asText()).isEqualTo("alice@example.test");
        assertThat(call(get("/api/me"), 200)).isEqualTo(saved);
        var partial = call(patch("/api/me").content("{\"name\":null,\"other\":42}"), 200);
        assertThat(partial.required("timezone").asText()).isEqualTo("Asia/Shanghai");
        assertThat(partial.required("git_name").asText()).isEqualTo("Alice");
        var cleared = update(Map.of("git_name", "", "git_email", "", "timezone", ""), 200);
        for (String field : List.of("git_name", "git_email", "timezone")) {
            assertThat(cleared.required(field).isNull()).isTrue();
        }
    }

    @Test
    void invalidProfilePatchesNeverPersist() throws Exception {
        var rejected = Map.of("name", "   ", "language", "zh", "timezone", "Mars/Phobos",
                "git_name", "Alice\nBob", "git_email", "Alice <alice@example.test>",
                "profile_description", "字".repeat(2001));
        for (var field : rejected.entrySet()) {
            update(Map.of(field.getKey(), field.getValue()), 400);
        }
        for (String invalid : List.of("", "[]", "{\"name\":1}", "{\"language\":false}")) {
            assertThat(call(patch("/api/me").content(invalid), 400).required("error").asText())
                    .isEqualTo("invalid request body");
        }
        assertThat(call(get("/api/me"), 200).required("name").asText()).isEqualTo("Alice");
    }

    @Test
    void deletedAccountsRejectInFlightProfileQuestionnaireAndWaitlistWrites() throws Exception {
        jdbc.sql("UPDATE \"user\" SET deleted_at = now() WHERE id = ?").param(id).update();
        update(Map.of("name", "Changed"), 500);
        call(patch("/api/me/onboarding").content("{\"questionnaire\":{\"version\":2}}"), 500);
        call(post("/api/me/onboarding/cloud-waitlist").content("{\"email\":\"user@example.test\"}"), 500);
        assertThat(jdbc.sql("""
                SELECT name = 'Alice' AND onboarding_questionnaire = '{}'::jsonb AND cloud_waitlist_email IS NULL
                FROM "user" WHERE id = ?
                """).param(id).query(Boolean.class).single()).isTrue();
        assertThat(events.stream(AccountEvent.class)).isEmpty();
    }

    @Test
    void onlyStandaloneImagesCanBePublishedAndSignaturesNeverPersist() throws Exception {
        UUID workspace = jdbc.sql("INSERT INTO workspace (name, slug) VALUES ('Avatars', ?) RETURNING id")
                .param("avatars-" + id).query(UUID.class).single();
        UUID file = UUID.randomUUID();
        String raw = "/uploads/workspaces/" + workspace + "/" + file + ".png";
        update(Map.of("avatar_url", raw), 403);
        update(Map.of("avatar_url", "/uploads/file.svg"), 403);
        jdbc.sql("""
                INSERT INTO attachment (id, workspace_id, uploader_type, uploader_id, filename, url, content_type, size_bytes)
                VALUES (?, ?, 'member', ?, 'file.png', ?, 'image/png', 15)
                """).params(file, workspace, id, raw).update();
        String signed = update(Map.of("avatar_url", raw), 200).required("avatar_url").asText();
        assertThat(signed).startsWith("/api/avatars/").endsWith(file + ".png");
        update(Map.of("avatar_url", signed), 200);
        assertThat(jdbc.sql("SELECT avatar_url FROM \"user\" WHERE id = ?").param(id).query(String.class).single())
                .isEqualTo(raw);
        update(Map.of("avatar_url", ""), 200);
        jdbc.sql("UPDATE attachment SET task_id = ? WHERE id = ?").params(UUID.randomUUID(), file).update();
        update(Map.of("avatar_url", signed), 403);
    }

    @Test
    void missingAccountUsesTheOriginalRouteSpecificStatus() throws Exception {
        jdbc.sql("DELETE FROM \"user\" WHERE id = ?").param(id).update();
        call(get("/api/me"), 401);
        update(Map.of("name", "New name"), 404);
        call(post("/api/me/whats-new/seen").content("{\"version\":\"1.2.3\"}"), 401);
        call(post("/api/me/star-prompt/claim"), 409);
        call(post("/api/me/star-prompt/starred"), 401);
        call(post("/api/me/onboarding/complete"), 500);
    }

    @Test
    void whatsNewComparesNumericComponentsAndRejectsMalformedVersions() throws Exception {
        for (String version : List.of("0.7.9", "0.7.10", "0.7.2", "0.7.10")) {
            var result = call(post("/api/me/whats-new/seen").content("{\"version\":\"" + version + "\"}"), 200);
            assertThat(result.required("whats_new_seen_version").asText())
                    .isEqualTo(version.equals("0.7.9") ? "0.7.9" : "0.7.10");
        }
        for (String version : List.of("", "1.2", "v1.2.3", "1234567.0.0", "1.2.3-beta")) {
            call(post("/api/me/whats-new/seen").content("{\"version\":\"" + version + "\"}"), 400);
        }
    }

    @Test
    void starPromptChecksAccountAgeCooldownCountAndFirstClick() throws Exception {
        String claim = "/api/me/star-prompt/claim";
        call(post(claim), 409);
        jdbc.sql("UPDATE \"user\" SET created_at = now() - interval '5 days' WHERE id = ?").param(id).update();
        assertThat(call(post(claim), 200).required("star_prompt_shown_count").asInt()).isOne();
        call(post(claim), 409);
        String age = "UPDATE \"user\" SET star_prompt_last_shown_at = now() - interval '31 days' WHERE id = ?";
        jdbc.sql(age).param(id).update();
        assertThat(call(post(claim), 200).required("star_prompt_shown_count").asInt()).isEqualTo(2);
        jdbc.sql(age).param(id).update();
        call(post(claim), 409);
        jdbc.sql("UPDATE \"user\" SET star_prompt_shown_count = 0 WHERE id = ?").param(id).update();
        call(post("/api/me/star-prompt/starred"), 200);
        jdbc.sql("UPDATE \"user\" SET star_prompt_starred_at = now() - interval '1 day' WHERE id = ?").param(id).update();
        var first = call(get("/api/me"), 200).required("star_prompt_starred_at");
        assertThat(call(post("/api/me/star-prompt/starred"), 200).required("star_prompt_starred_at")).isEqualTo(first);
        call(post(claim), 409);
    }

    @Test
    void questionnaireAndSourceTransitionsAreIndependentAndOmissionsPreserveAnswers() throws Exception {
        String path = "/api/me/onboarding";
        var answers = "{\"version\":2,\"role\":\"engineer\",\"use_case\":\"coding\"}";
        String body = "{\"questionnaire\":" + answers + "}";
        for (String patchBody : List.of(body, body, "{}", "{\"questionnaire\":null}")) {
            assertThat(call(patch(path).content(patchBody), 200).required("onboarding_questionnaire"))
                    .isEqualTo(json.readTree(answers));
        }
        call(patch(path).content(body.replace("\"version\":2", "\"version\":2,\"source_skipped\":true")), 200);
        call(patch(path).content("{\"questionnaire\":\"" + "x".repeat(16384) + "\"}"), 400);
        assertThat(events.stream(AccountEvent.class).map(AccountEvent::name))
                .containsExactly("onboarding_started", "onboarding_questionnaire_submitted", "onboarding_source_submitted");
    }

    @Test
    void explicitSkipsResolveBothQuestionnaireCountersAndLeaveFreeTextOutOfEvents() throws Exception {
        String body = """
                {"questionnaire":{"version":2,"source_skipped":true,"role_skipped":true,"use_case_skipped":true,
                                  "role_other":"free text"}}
                """;
        call(patch("/api/me/onboarding").header("X-Client-Platform", "desktop").content(body), 200);
        call(patch("/api/me/onboarding").content(body), 200);
        var recorded = events.stream(AccountEvent.class).toList();
        assertThat(recorded).extracting(AccountEvent::name)
                .containsExactly("onboarding_started", "onboarding_questionnaire_submitted", "onboarding_source_submitted");
        assertThat(recorded.getFirst().properties()).containsEntry("platform", "desktop");
        assertThat(recorded.get(1).properties()).containsEntry("role_has_other", true).doesNotContainValue("free text");
    }

    @Test
    void waitlistDoesNotFinishOnboardingAndCompletionIsIdempotent() throws Exception {
        String waitlist = "/api/me/onboarding/cloud-waitlist";
        for (String email : List.of("", "invalid", "a".repeat(255) + "@example.test")) {
            call(post(waitlist).content("{\"email\":\"" + email + "\"}"), 400);
        }
        String entry = "{\"email\":\" Bob@Example.Test \",\"reason\":\"%s\"}";
        call(post(waitlist).content(entry.formatted("字".repeat(167))), 400);
        var result = call(post(waitlist).content(entry.formatted("  reason  ")), 200);
        assertThat(result.required("onboarded_at").isNull()).isTrue();
        assertThat(result.has("cloud_waitlist_email")).isFalse();
        assertThat(jdbc.sql("SELECT cloud_waitlist_email FROM \"user\" WHERE id = ?").param(id)
                .query(String.class).single()).isEqualTo("bob@example.test");
        String complete = "/api/me/onboarding/complete";
        call(post(complete).content("{\"workspace_id\":\"bad\"}"), 400);
        var completed = call(post(complete).content("{\"completion_path\":\"cloud_waitlist\"}"), 200);
        assertThat(completed.required("onboarded_at").isTextual()).isTrue();
        assertThat(call(post(complete), 200).required("onboarded_at")).isEqualTo(completed.required("onboarded_at"));
        var recorded = events.stream(AccountEvent.class).toList();
        assertThat(recorded).extracting(AccountEvent::name).containsExactly("cloud_waitlist_joined", "onboarding_completed");
        assertThat(recorded.getLast().properties()).containsEntry("completion_path", "cloud_waitlist")
                .containsEntry("joined_cloud_waitlist", true);
    }
}
