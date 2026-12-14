package ai.multica.server.mcp;

import java.net.URI;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.ResultMatcher;

import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.options;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;
import static org.springframework.test.web.servlet.setup.MockMvcBuilders.standaloneSetup;

class McpDiscoveryControllerTest {
    private static final String RESOURCE = "/.well-known/oauth-protected-resource";
    private final MockMvc mvc = api(" https://api.example.test/// ", " https://app.example.test/ ", "https://old.example.test");

    private static MockMvc api(String publicUrl, String appUrl, String frontendOrigin) {
        return standaloneSetup(new McpDiscoveryController(publicUrl, appUrl, frontendOrigin))
                .dispatchOptions(true).build();
    }

    private static ResultMatcher publicCors() {
        return ResultMatcher.matchAll(
                header().string("Access-Control-Allow-Origin", "*"),
                header().string("Access-Control-Allow-Methods", "GET, POST, OPTIONS"),
                header().string("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, MCP-Protocol-Version"),
                header().string("Access-Control-Expose-Headers", "WWW-Authenticate"));
    }

    @ParameterizedTest
    @CsvSource({"'', /mcp", "/, /mcp", "/mcp, /mcp", "/w/acme/mcp, /w/acme/mcp",
            "/w/acme/mcp/, /w/acme/mcp", "/w/研发/mcp/, /w/研发/mcp", "/other/path/, /other/path"})
    void resourceMetadataKeepsTheDecodedPathAndPrefersTheConfiguredIssuer(String suffix, String expected) throws Exception {
        mvc.perform(get(RESOURCE + suffix).header("X-Forwarded-Host", "other.example.test"))
                .andExpect(status().isOk()).andExpect(publicCors())
                .andExpect(content().json("""
                        {
                          "authorization_servers": ["https://api.example.test"],
                          "bearer_methods_supported": ["header"],
                          "resource": "https://api.example.test%s",
                          "scopes_supported": ["mcp:read","mcp:write"]
                        }
                        """.formatted(expected), true));
    }

    @ParameterizedTest
    @ValueSource(strings = {"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"})
    void advertisesSameOriginAuthorizationAndPkceOnBothDiscoveryPaths(String path) throws Exception {
        mvc.perform(get(path)).andExpect(status().isOk()).andExpect(publicCors())
                .andExpect(content().json("""
                        {
                          "issuer": "https://api.example.test",
                          "authorization_endpoint": "https://api.example.test/oauth/authorize",
                          "token_endpoint": "https://api.example.test/oauth/token",
                          "registration_endpoint": "https://api.example.test/oauth/register",
                          "revocation_endpoint": "https://api.example.test/oauth/revoke",
                          "response_types_supported": ["code"],
                          "grant_types_supported": ["authorization_code", "refresh_token"],
                          "code_challenge_methods_supported": ["S256"],
                          "token_endpoint_auth_methods_supported": ["none", "client_secret_post", "client_secret_basic"],
                          "scopes_supported": ["mcp:read", "mcp:write"],
                          "authorization_response_iss_parameter_supported": true
                        }
                        """, true));
    }

    @Test
    void withoutConfiguredIssuerTheFirstProxyValuesTakePriorityOverTheHost() throws Exception {
        var defaults = api("", "", "");
        defaults.perform(get(RESOURCE).header("Host", "local.example.test:80")
                        .header("X-Forwarded-Proto", " https, http").header("X-Forwarded-Host", " api.example.test:8443, proxy"))
                .andExpect(jsonPath("$.resource").value("https://api.example.test:8443/mcp"));
        defaults.perform(get(RESOURCE).secure(true).header("Host", "local.example.test:8443")
                        .header("X-Forwarded-Proto", "wss"))
                .andExpect(jsonPath("$.resource").value("https://local.example.test:8443/mcp"));
    }

    @Test
    void consentRedirectPreservesTheRawQueryAndEscapesTheHtmlLink() throws Exception {
        String query = "client_id=moc_demo&state=a%2Bb+c&state=d%26e";
        String target = "https://app.example.test/oauth/authorize?" + query;
        mvc.perform(get(URI.create("/oauth/authorize?" + query)))
                .andExpect(status().isFound()).andExpect(publicCors())
                .andExpect(header().string("Location", target))
                .andExpect(header().string("Cache-Control", "no-store"))
                .andExpect(content().contentTypeCompatibleWith("text/html"))
                .andExpect(content().string("<a href=\"" + target.replace("&", "&amp;") + "\">Found</a>.\n\n"));
    }

    @Test
    void fallsBackToTheFrontendOriginWithoutAddingAnEmptyQuery() throws Exception {
        api("https://api.example.test", "///", "https://app.example.test/")
                .perform(get("/oauth/authorize")).andExpect(status().isFound())
                .andExpect(header().string("Location", "https://app.example.test/oauth/authorize"));
    }

    @ParameterizedTest
    @ValueSource(strings = {"", "https://API.example.test/"})
    void avoidsRedirectingToTheSameIssuer(String appUrl) throws Exception {
        api("https://api.example.test", appUrl, "").perform(get("/oauth/authorize"))
                .andExpect(status().isNotFound()).andExpect(publicCors())
                .andExpect(header().doesNotExist("Location"))
                .andExpect(jsonPath("$.error").value("oauth authorize page is served by the web app"));
    }

    @ParameterizedTest
    @ValueSource(strings = {RESOURCE, RESOURCE + "/w/acme/mcp", "/.well-known/oauth-authorization-server",
            "/.well-known/openid-configuration"})
    void ordinaryOptionsReceivesEmptyPublicResponse(String path) throws Exception {
        mvc.perform(options(path)).andExpect(status().isNoContent()).andExpect(publicCors())
                .andExpect(content().string(""));
    }

}
