package ai.multica.server.publicapi;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import java.util.Locale;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@AutoConfigureMockMvc
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@RecordApplicationEvents
@Transactional
class PublicApiDatabaseTest {
    @Autowired MockMvc mvc;
    @Autowired JdbcClient jdbc;

    @Test
    void publicPreviewOmitsPrivateFieldsAndDoesNotConsumeTheLastUse() throws Exception {
        String code = UUID.randomUUID().toString();
        String slug = "preview-" + code.substring(0, 12);
        UUID creator = jdbc.sql("INSERT INTO \"user\" (name, email) VALUES ('Alice', ?) RETURNING id")
                .param(code + "@example.com").query(UUID.class).single();
        UUID workspace = jdbc.sql("INSERT INTO workspace (name, slug) VALUES ('Demo', ?) RETURNING id")
                .param(slug).query(UUID.class).single();
        jdbc.sql("""
                INSERT INTO workspace_share_link (workspace_id, code, created_by, role, max_uses)
                VALUES (?, ?, ?, 'admin', 1)
                """).params(workspace, code, creator).update();
        mvc.perform(get("/api/share-links/{code}", code))
                .andExpect(status().isOk())
                .andExpect(content().json("""
                        {"workspace_name":"Demo","workspace_slug":"%s","creator_name":"Alice","role":"admin"}
                        """.formatted(slug), true));
        jdbc.sql("UPDATE \"user\" SET name = '' WHERE id = ?").param(creator).update();
        mvc.perform(get("/api/share-links/{code}", code))
                .andExpect(status().isOk())
                .andExpect(content().json("""
                        {"workspace_name":"Demo","workspace_slug":"%s","role":"admin"}
                        """.formatted(slug), true));
        assertThat(jdbc.sql("SELECT use_count FROM workspace_share_link WHERE code = ?")
                .param(code).query(Integer.class).single()).isZero();

        jdbc.sql("UPDATE workspace_share_link SET use_count = 1 WHERE code = ?").param(code).update();
        assertUnavailable(code);
        jdbc.sql("UPDATE workspace_share_link SET max_uses = NULL, expires_at = now() WHERE code = ?")
                .param(code).update();
        assertUnavailable(code);
        jdbc.sql("UPDATE workspace_share_link SET expires_at = NULL, is_active = false WHERE code = ?")
                .param(code).update();
        assertUnavailable(code);
    }

    private void assertUnavailable(String code) throws Exception {
        mvc.perform(get("/api/share-links/{code}", code))
                .andExpect(status().isNotFound())
                .andExpect(content().json("{\"error\":\"share link not found or expired\"}", true));
    }

    @Test
    void contactSalesStoresCanonicalAddressAndPeerAndCapsRecentSubmissions(
            @Autowired ApplicationEvents events) throws Exception {
        String email = UUID.randomUUID() + "@demo.example";
        String body = """
                {"first_name":" Ada ","last_name":"Lovelace","business_email":"Ada <%s>",
                 "company_name":"Demo","company_size":"11-50","country_region":"UK","use_case":"evaluate",
                 "consent_outreach":true, "goals":"Test"}
                """.formatted(email.toUpperCase(Locale.ROOT));
        for (int i = 0; i < 3; i++) {
            mvc.perform(post("/api/contact-sales").content(body)
                            .header("X-Forwarded-For", "198.51.100.99")
                            .header("User-Agent", "a".repeat(600)))
                    .andExpect(status().isCreated())
                    .andExpect(jsonPath("$.id").isString())
                    .andExpect(jsonPath("$.created_at").isString());
        }
        mvc.perform(post("/api/contact-sales").content(body))
                .andExpect(status().isTooManyRequests())
                .andExpect(content().json("{\"error\":\"too many recent inquiries from this email\"}", true));
        assertThat(jdbc.sql("""
                SELECT count(*) FROM contact_sales_inquiry
                WHERE business_email = ? AND first_name = 'Ada' AND consent_outreach AND NOT consent_updates
                  AND submitter_ip = '127.0.0.1' AND length(user_agent) = 512
                """).param(email).query(Long.class).single()).isEqualTo(3);
        assertThat(events.stream(ContactSales.Submitted.class).map(ContactSales.Submitted::formSource))
                .containsExactly("page", "page", "page");
        jdbc.sql("UPDATE contact_sales_inquiry SET created_at = now() - interval '1 hour' WHERE business_email = ?")
                .param(email).update();
        mvc.perform(post("/api/contact-sales").content(body)).andExpect(status().isCreated());
    }

    @Test
    void starStartsAtZeroAndAccumulatesWithoutTouchingTheSharedCounter() throws Exception {
        // Shadow the singleton only on this transaction's connection.
        jdbc.sql("CREATE TEMP TABLE site_counter (LIKE public.site_counter INCLUDING ALL) ON COMMIT DROP")
                .update();
        mvc.perform(get("/api/site/star"))
                .andExpect(status().isOk()).andExpect(content().json("{\"turns\":0}", true));
        mvc.perform(post("/api/site/star/turns").content("{\"turns\":3}"))
                .andExpect(status().isOk()).andExpect(content().json("{\"turns\":3}", true));
        mvc.perform(post("/api/site/star/turns").content("{\"turns\":4}"))
                .andExpect(status().isOk()).andExpect(content().json("{\"turns\":7}", true));
        mvc.perform(post("/api/site/star/turns").content("{}")).andExpect(status().isBadRequest());
        mvc.perform(get("/api/site/star"))
                .andExpect(status().isOk()).andExpect(content().json("{\"turns\":7}", true));
    }
}
