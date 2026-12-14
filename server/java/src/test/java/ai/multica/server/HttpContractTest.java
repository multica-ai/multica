package ai.multica.server;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.head;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.options;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.*;

import java.nio.charset.StandardCharsets;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.test.web.servlet.MockMvc;

@SpringBootTest(properties = {
        "CORS_ALLOWED_ORIGINS=https://app.example.test,https://*.client.test",
        "MULTICA_PLUGIN_SURFACE_ORIGIN=https://plugins.example.test",
        "DATABASE_URL=postgres://localhost:1/unused", "REDIS_URL="
})
@AutoConfigureMockMvc
class HttpContractTest {
    @Autowired MockMvc mvc;

    @Test
    void includesLengthAndLineFeedEvenOnErrors() throws Exception {
        var response = mvc.perform(post("/api/site/star/turns").content("{\"turns\":-1}"))
                .andExpect(status().isBadRequest())
                .andExpect(content().contentType("application/json"))
                .andExpect(content().string("{\"error\":\"turns is out of range\"}\n"))
                .andReturn().getResponse();
        assertThat(response.getContentLength()).isEqualTo(response.getContentAsByteArray().length);
        var live = mvc.perform(get("/health").header("Origin", "https://web.client.test"))
                .andExpect(status().isOk())
                .andExpect(header().string("Access-Control-Allow-Origin", "https://web.client.test"))
                .andExpect(header().string("Access-Control-Allow-Credentials", "true"))
                .andExpect(jsonPath("$.started_at").isString()).andReturn().getResponse();
        assertThat(live.getHeader("Content-Security-Policy")).contains("frame-ancestors 'none'");
        assertThat(live.getHeader("Access-Control-Expose-Headers")).contains("X-Comments-Truncated");
        assertThat(live.getContentAsString(StandardCharsets.UTF_8)).endsWith("}\n");
    }

    @Test
    void preflightOnlyAllowsKnownOriginsAndHeaders() throws Exception {
        mvc.perform(options("/api/config").header("Origin", "https://app.example.test")
                        .header("Access-Control-Request-Method", "POST")
                        .header("Access-Control-Request-Headers", "X-CSRF-Token, Idempotency-Key"))
                .andExpect(status().isOk())
                .andExpect(header().string("Access-Control-Allow-Methods", "POST"))
                .andExpect(header().string("Access-Control-Allow-Headers", "X-Csrf-Token, Idempotency-Key"))
                .andExpect(header().string("Access-Control-Allow-Origin", "https://app.example.test"))
                .andExpect(header().string("Access-Control-Max-Age", "300"));
        mvc.perform(options("/api/config").header("Origin", "https://app.example.test")
                        .header("Access-Control-Request-Method", "POST")
                        .header("Access-Control-Request-Headers", "X-User-ID"))
                .andExpect(status().isOk())
                .andExpect(header().doesNotExist("Access-Control-Allow-Origin"));
        mvc.perform(get("/health").header("Origin", "https://web.client.test.example.test"))
                .andExpect(status().isOk())
                .andExpect(header().doesNotExist("Access-Control-Allow-Origin"));
    }

    @Test
    void pluginHostCannotServeTheMainApi() throws Exception {
        mvc.perform(get("/api/config").header("Host", "plugins.example.test"))
                .andExpect(status().isNotFound()).andExpect(content().string("404 page not found\n"))
                .andExpect(header().doesNotExist("Content-Security-Policy"));
    }

    @Test
    void consentOnlyAcceptsGet() throws Exception {
        mvc.perform(options("/oauth/authorize")).andExpect(status().isMethodNotAllowed())
                .andExpect(header().string("Allow", "GET"));
        mvc.perform(head("/oauth/authorize")).andExpect(status().isMethodNotAllowed())
                .andExpect(header().string("Allow", "GET")).andExpect(header().doesNotExist("Location"));
    }

    @Test
    void onlyExplicitMethodsAreAvailable() throws Exception {
        mvc.perform(head("/api/config")).andExpect(status().isMethodNotAllowed())
                .andExpect(header().string("Allow", "GET"));
        mvc.perform(options("/api/config")).andExpect(status().isMethodNotAllowed())
                .andExpect(header().string("Allow", "GET"));
        mvc.perform(options("/.well-known/oauth-protected-resource")).andExpect(status().isNoContent())
                .andExpect(header().doesNotExist("Allow"));
        mvc.perform(head("/.well-known/oauth-protected-resource")).andExpect(status().isMethodNotAllowed())
                .andExpect(header().stringValues("Allow", "GET", "OPTIONS"));
    }

    @Test
    void wrongMethodsAndUnknownRoutesHaveTheChiResponses() throws Exception {
        mvc.perform(post("/api/config")).andExpect(status().isMethodNotAllowed())
                .andExpect(header().string("Allow", "GET")).andExpect(content().string(""));
        mvc.perform(get("/api/unknown")).andExpect(status().isNotFound())
                .andExpect(content().string("404 page not found\n"));
    }
}
