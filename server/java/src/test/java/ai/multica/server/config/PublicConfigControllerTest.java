package ai.multica.server.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.CloudFrontCookies;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;

class PublicConfigControllerTest {
    private static final ObjectMapper JSON = new ObjectMapper();
    private final CloudFrontCookies signer = mock(CloudFrontCookies.class);

    private JsonNode config(Map<String, String> env) throws IOException {
        return JSON.valueToTree(new PublicConfigController(env, "1.2.3", signer).config());
    }

    @Test
    void defaultPublicResponseMatchesTheSelfHostedRouter() throws Exception {
        var controller = new PublicConfigController(Map.of(), "dev", signer);
        MockMvcBuilders.standaloneSetup(controller).build().perform(get("/api/config"))
                .andExpect(status().isOk())
                .andExpect(content().json("""
                    {
                      "cdn_domain": "",
                      "cdn_signed": true,
                      "allow_signup": true,
                      "daemon_setup_target": "self_host",
                      "theme_store_enabled": true,
                      "posthog_key": "",
                      "posthog_host": "",
                      "analytics_environment": "dev",
                      "feature_flags": {
                        "agents_agent_builder": true,
                        "agents_skill_toggles": true,
                        "billing_workspace_subscriptions": false,
                        "composio_mcp_apps": false,
                        "dashboard_history_365d": true,
                        "docs_v1": true,
                        "plugins_v1": false,
                        "project_workflows_v1": true,
                        "settings_resource_labels": true,
                        "workspace_guests": true
                      },
                      "local_worktree_supported": true,
                      "agent_conversation_starters_supported": true,
                      "webhook_payload_conditions_supported": true,
                      "issue_create_properties_supported": true,
                      "issue_blockers_supported": true,
                      "comment_delete_keep_replies_supported": true,
                      "issue_batch_ops_supported": true
                    }
                    """, true));
    }

    @Test
    void deploymentSettingsPreserveExplicitFalseAndNormalizedUrls() throws IOException {
        JsonNode body = config(Map.of(
                "ALLOW_SIGNUP", "false",
                "ALLOW_PRIVATE_CLI_CALLBACK", "true",
                "DISABLE_WORKSPACE_CREATION", "true",
                "GOOGLE_CLIENT_ID", "test-client",
                "MULTICA_VCS_INTEGRATION_ENABLED", "true",
                "MULTICA_PUBLIC_URL", "https://api.example.test/",
                "MULTICA_DAEMON_SERVER_URL", " https://daemon.example.test/// ",
                "MULTICA_APP_URL", "https://app.example.test/",
                "FRONTEND_ORIGIN", "https://multica.ai",
                "LOCAL_UPLOAD_BASE_URL", "https://assets.example.test:8443/uploads/"));
        assertThat(body.required("allow_signup").booleanValue()).isFalse();
        assertThat(body.required("allow_private_cli_callback").booleanValue()).isTrue();
        assertThat(body.required("workspace_creation_disabled").booleanValue()).isTrue();
        assertThat(body.required("vcs_integration_available").booleanValue()).isTrue();
        assertThat(body.required("google_client_id").textValue()).isEqualTo("test-client");
        assertThat(body.required("attachment_public_url").textValue()).isEqualTo("https://api.example.test");
        assertThat(body.required("daemon_server_url").textValue()).isEqualTo("https://daemon.example.test");
        assertThat(body.required("daemon_app_url").textValue()).isEqualTo("https://app.example.test");
        assertThat(body.required("cdn_domain").textValue()).isEqualTo("assets.example.test");
        assertThat(body.required("server_version").textValue()).isEqualTo("1.2.3");
    }

    @ParameterizedTest
    @ValueSource(strings = {"https://multica.ai", "multica.ai", "MULTICA.AI:8080", "https://multica.ai."})
    void cloudFrontendOmitsVersionAndSetupUrls(String origin) throws IOException {
        JsonNode body = config(Map.of("FRONTEND_ORIGIN", origin, "MULTICA_PUBLIC_URL", "https://api.example.test"));
        assertThat(body.required("daemon_setup_target").textValue()).isEqualTo("cloud");
        assertThat(body.has("server_version")).isFalse();
        assertThat(body.has("daemon_server_url")).isFalse();
        assertThat(body.has("daemon_app_url")).isFalse();
    }

    @Test
    void daemonServerDefaultsToPublicUrlThenAppUrl() throws IOException {
        JsonNode sameOrigin = config(Map.of("FRONTEND_ORIGIN", "https://app.example.test/"));
        assertThat(sameOrigin.required("daemon_server_url").textValue()).isEqualTo("https://app.example.test");
        JsonNode split = config(Map.of("MULTICA_APP_URL", "https://app.example.test",
                "MULTICA_PUBLIC_URL", "https://api.example.test/"));
        assertThat(split.required("daemon_server_url").textValue()).isEqualTo("https://api.example.test");
        assertThat(config(Map.of("MULTICA_PUBLIC_URL", "https://api.example.test")).has("daemon_server_url"))
                .isFalse();
    }

    @Test
    void omitsDisabledStoreAndUnsignedStorage() throws IOException {
        JsonNode body = config(Map.of("S3_BUCKET", "example", "CLOUDFRONT_DOMAIN", "cdn.example.test",
                "MULTICA_THEME_REGISTRY_URL", "bad-url", "ALLOW_PRIVATE_CLI_CALLBACK", "1"));
        assertThat(body.required("cdn_domain").textValue()).isEqualTo("cdn.example.test");
        assertThat(body.has("cdn_signed")).isFalse();
        assertThat(body.has("theme_store_enabled")).isFalse();
        assertThat(body.has("allow_private_cli_callback")).isFalse();
    }

    @Test
    void onlyAdvertisesSignedCloudFrontWhenKeyLoadingSucceeded() throws IOException {
        var env = Map.of("S3_BUCKET", "example", "CLOUDFRONT_DOMAIN", "cdn.example.test",
                "CLOUDFRONT_KEY_PAIR_ID", "TESTKEY", "CLOUDFRONT_PRIVATE_KEY_SECRET", "test-key",
                "COOKIE_DOMAIN", ".example.test");
        assertThat(config(env).has("cdn_signed")).isFalse();
        when(signer.enabled()).thenReturn(true);
        assertThat(config(env).required("cdn_signed").asBoolean()).isTrue();
    }

    @Test
    void analyticsNormalizesEnvironmentAndHidesDisabledSettings() throws IOException {
        JsonNode enabled = config(Map.of("POSTHOG_API_KEY", "test-project-key",
                "ANALYTICS_ENVIRONMENT", "unknown", "APP_ENV", " Stage "));
        assertThat(enabled.required("posthog_key").textValue()).isEqualTo("test-project-key");
        assertThat(enabled.required("posthog_host").textValue()).isEqualTo("https://us.i.posthog.com");
        assertThat(enabled.required("analytics_environment").textValue()).isEqualTo("staging");
        JsonNode disabled = config(Map.of("ANALYTICS_DISABLED", "1", "POSTHOG_API_KEY", "ignored",
                "POSTHOG_HOST", "https://example.test", "APP_ENV", "production"));
        for (String key : new String[]{"posthog_key", "posthog_host", "analytics_environment"}) {
            assertThat(disabled.required(key).textValue()).isEmpty();
        }
    }

    @Test
    void publicFlagsUseAnonymousRulesWithEnvironmentOverrides(@TempDir Path directory) throws IOException {
        Path file = Files.writeString(directory.resolve("flags.yaml"), """
                plugins_v1:
                  default: true
                composio_mcp_apps:
                  allow: [someone]
                  percent: {percent: 21, by: user_id}
                dashboard_history_365d:
                  default: false
                project_workflows_v1:
                  default: false
                unpublished_flag:
                  default: true
                """);
        JsonNode flags = config(Map.of(
                "MULTICA_FEATURE_FLAGS_FILE", file.toString(),
                "FF_PLUGINS_V1", "",
                "FF_DOCS_V1", "off",
                "FF_UNPUBLISHED_FLAG", "on",
                "FF_BILLING_WORKSPACE_SUBSCRIPTIONS", "experiment-a")).required("feature_flags");
        assertThat(flags.required("plugins_v1").booleanValue()).isFalse();
        assertThat(flags.required("composio_mcp_apps").booleanValue()).isTrue();
        assertThat(flags.required("dashboard_history_365d").booleanValue()).isFalse();
        assertThat(flags.required("project_workflows_v1").booleanValue()).isTrue();
        assertThat(flags.required("docs_v1").booleanValue()).isTrue();
        assertThat(flags.required("billing_workspace_subscriptions").booleanValue()).isTrue();
        assertThat(flags.has("unpublished_flag")).isFalse();
    }

    @Test
    void percentageUsesUnsignedFnv32WithAnEmptyIdentity() throws IOException {
        JsonNode flags = config(Map.of(
                "FF_COMPOSIO_MCP_APPS", "20%", "FF_PLUGINS_V1", "44%",
                "FF_DASHBOARD_HISTORY_365D", "101%")).required("feature_flags");
        assertThat(flags.required("composio_mcp_apps").booleanValue()).isFalse();
        assertThat(flags.required("plugins_v1").booleanValue()).isTrue();
        assertThat(flags.required("dashboard_history_365d").booleanValue()).isFalse();
    }

    @Test
    void guestsRequireAValidCloudUrlAndSubscriptionsOnCloud() throws IOException {
        String url = "https://cloud.example.test";
        String guests = "/feature_flags/workspace_guests";
        assertThat(config(Map.of("MULTICA_CLOUD_URL", url)).requiredAt(guests).booleanValue()).isFalse();
        assertThat(config(Map.of("MULTICA_CLOUD_URL", url, "FF_BILLING_WORKSPACE_SUBSCRIPTIONS", "YES"))
                .requiredAt(guests).booleanValue()).isTrue();
        assertThat(config(Map.of("MULTICA_CLOUD_URL", url + "/?region=us", "FF_BILLING_WORKSPACE_SUBSCRIPTIONS", "on"))
                .requiredAt(guests).booleanValue()).isFalse();
    }

    @Test
    void invalidRulesFailStartupEvenWithOverrides(@TempDir Path directory) throws IOException {
        Path file = directory.resolve("flags.yaml");
        var env = Map.of("MULTICA_FEATURE_FLAGS_FILE", file.toString(), "FF_PLUGINS_V1", "on");
        assertThatThrownBy(() -> new PublicConfigController(env, "dev", signer)).isInstanceOf(IOException.class);
        Files.writeString(file, "plugins_v1: {default: true");
        assertThatThrownBy(() -> new PublicConfigController(env, "dev", signer)).isInstanceOf(IllegalArgumentException.class);
    }
}
