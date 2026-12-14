package ai.multica.server.auth;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.cookie;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import jakarta.servlet.http.Cookie;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.http.HttpHeaders;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;

class LogoutControllerTest {
    @Test
    void logoutIsPublicEvenWithAStaleSessionAndNoCsrfHeader() throws Exception {
        var mvc = MockMvcBuilders.standaloneSetup(new LogoutController("", "")).build();
        mvc.perform(post("/auth/logout").cookie(new Cookie("multica_auth", "expired")))
                .andExpect(status().isOk())
                .andExpect(content().json("{\"message\":\"logged out\"}", true))
                .andExpect(cookie().maxAge("multica_auth", 0))
                .andExpect(cookie().maxAge("multica_csrf", 0))
                .andExpect(cookie().maxAge("multica_csrf_session", 0));
        mvc.perform(post("/auth/logout")).andExpect(status().isOk());
    }

    @Test
    void clearsTheAuthCookieAndBothReadableCsrfBindings() {
        var response = new LogoutController(" .example.com ", " HTTPS://app.example.com:8443 ").logout();
        var common = "=; Path=/; Domain=example.com; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Max-Age=0";
        assertThat(response.getHeaders().get(HttpHeaders.SET_COOKIE)).containsExactly(
                "multica_auth" + common + "; HttpOnly; Secure; SameSite=Strict",
                "multica_csrf" + common + "; Secure; SameSite=Strict",
                "multica_csrf_session" + common + "; Secure; SameSite=Strict");
    }

    @ParameterizedTest
    @ValueSource(strings = {"", " ", "192.168.5.5", ".192.168.5.5", "::1", "[::1]", "invalid; Path=/x",
            ".invalid..test", "-invalid.test", "invalid-.test", "invalid_test", "host.test:8080"})
    void invalidOrIpDomainsUseHostOnlyCookies(String domain) {
        var response = new LogoutController(domain, "http://192.168.5.5:13000").logout();
        assertThat(response.getHeaders().get(HttpHeaders.SET_COOKIE)).hasSize(3).allSatisfy(value ->
                assertThat(value).doesNotContain("Domain=", "Secure").endsWith("; SameSite=Strict"));
    }

    @ParameterizedTest
    @ValueSource(strings = {"", "http://localhost:3000", "::not-a-url", "https://bad host"})
    void nonHttpsOrMalformedOriginsNeverSetSecure(String origin) {
        var response = new LogoutController("example.com", origin).logout();
        assertThat(response.getHeaders().get(HttpHeaders.SET_COOKIE)).hasSize(3).allSatisfy(value ->
                assertThat(value).contains("Domain=example.com").doesNotContain("Secure"));
    }
}
