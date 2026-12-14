package ai.multica.server.config;

import ai.multica.server.auth.NoSessionRequired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

import java.io.IOException;
import java.net.URI;
import java.net.URISyntaxException;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Locale;
import java.util.Map;

@RestController
@NoSessionRequired
class PublicConfigController {
    private final Map<String, Object> response;

    PublicConfigController(@Value("#{systemEnvironment}") Map<String, String> env,
                           @Value("${multica.version:dev}") String version) throws IOException {
        // This endpoint is anonymous. Keep only the public values, never the environment or raw rules.
        var config = new LinkedHashMap<String, Object>();
        String publicUrl = url(env.get("MULTICA_PUBLIC_URL"));
        boolean local = env.getOrDefault("S3_BUCKET", "").isEmpty();
        config.put("cdn_domain", local ? host(env.getOrDefault("LOCAL_UPLOAD_BASE_URL", ""))
                : env.getOrDefault("CLOUDFRONT_DOMAIN", ""));
        if (!publicUrl.isEmpty()) {
            config.put("attachment_public_url", publicUrl);
        }
        if (local || signingConfigured(env)) {
            config.put("cdn_signed", true);
        }
        config.put("allow_signup", !"false".equals(env.get("ALLOW_SIGNUP")));
        if (!env.getOrDefault("GOOGLE_CLIENT_ID", "").isEmpty()) {
            config.put("google_client_id", env.get("GOOGLE_CLIENT_ID"));
        }
        if ("true".equals(env.get("ALLOW_PRIVATE_CLI_CALLBACK"))) {
            config.put("allow_private_cli_callback", true);
        }
        if ("true".equals(env.get("DISABLE_WORKSPACE_CREATION"))) {
            config.put("workspace_creation_disabled", true);
        }

        String app = url(env.get("MULTICA_APP_URL"));
        if (app.isEmpty()) {
            app = url(env.get("FRONTEND_ORIGIN"));
        }
        String appHost = host(app.contains("://") || app.startsWith("//") ? app : "https://" + app);
        boolean cloud = "multica.ai".equalsIgnoreCase(appHost) || "multica.ai.".equalsIgnoreCase(appHost);
        if (!cloud && !app.isEmpty()) {
            String server = url(env.get("MULTICA_DAEMON_SERVER_URL"));
            if (server.isEmpty()) {
                server = publicUrl.isEmpty() ? app : publicUrl;
            }
            config.put("daemon_server_url", server);
            config.put("daemon_app_url", app);
        }
        config.put("daemon_setup_target", cloud ? "cloud" : "self_host");
        if ("true".equals(env.get("MULTICA_VCS_INTEGRATION_ENABLED"))) {
            config.put("vcs_integration_available", true);
        }
        String registry = env.getOrDefault("MULTICA_THEME_REGISTRY_URL", "").strip();
        if (registry.isEmpty() || httpUrl(registry) != null) {
            config.put("theme_store_enabled", true);
        }
        addAnalytics(config, env);
        config.put("feature_flags", PublicFeatureFlags.load(env, guestsAvailable(env)));

        // The remaining routes are served by the matching Go build during the migration.
        config.put("local_worktree_supported", true);
        config.put("agent_conversation_starters_supported", true);
        config.put("webhook_payload_conditions_supported", true);
        config.put("issue_create_properties_supported", true);
        config.put("issue_blockers_supported", true);
        config.put("comment_delete_keep_replies_supported", true);
        config.put("issue_batch_ops_supported", true);
        if (!cloud && !version.isEmpty() && !"dev".equals(version)) {
            config.put("server_version", version);
        }
        response = Collections.unmodifiableMap(config);
    }

    @GetMapping("/api/config")
    Map<String, Object> config() {
        return response;
    }

    private static boolean signingConfigured(Map<String, String> env) {
        return !env.getOrDefault("CLOUDFRONT_KEY_PAIR_ID", "").isEmpty()
                && !env.getOrDefault("CLOUDFRONT_DOMAIN", "").isEmpty()
                && !env.getOrDefault("COOKIE_DOMAIN", "").isEmpty()
                && (!env.getOrDefault("CLOUDFRONT_PRIVATE_KEY_SECRET", "").isEmpty()
                    || !env.getOrDefault("CLOUDFRONT_PRIVATE_KEY", "").isEmpty());
    }

    private static void addAnalytics(Map<String, Object> config, Map<String, String> env) {
        String disabled = env.get("ANALYTICS_DISABLED");
        boolean enabled = !"true".equals(disabled) && !"1".equals(disabled);
        String key = enabled ? env.getOrDefault("POSTHOG_API_KEY", "") : "";
        String host = enabled ? env.getOrDefault("POSTHOG_HOST", "") : "";
        config.put("posthog_key", key);
        config.put("posthog_host", host.isEmpty() && !key.isEmpty() ? "https://us.i.posthog.com" : host);
        config.put("analytics_environment", enabled ? analyticsEnvironment(env) : "");
    }

    private static String analyticsEnvironment(Map<String, String> env) {
        for (String key : new String[]{"ANALYTICS_ENVIRONMENT", "APP_ENV"}) {
            switch (env.getOrDefault(key, "").strip().toLowerCase(Locale.ROOT)) {
                case "production", "prod" -> { return "production"; }
                case "staging", "stage" -> { return "staging"; }
                case "development", "dev", "test", "local" -> { return "dev"; }
            }
        }
        return "dev";
    }

    private static String url(String value) {
        return value == null ? "" : value.strip().replaceFirst("/+$", "");
    }

    private static String host(String value) {
        try {
            String host = new URI(value).getHost();
            if (host == null) {
                return "";
            }
            return host.startsWith("[") ? host.substring(1, host.length() - 1) : host;
        } catch (URISyntaxException e) {
            return "";
        }
    }

    private static URI httpUrl(String value) {
        try {
            URI uri = new URI(value);
            boolean http = "http".equalsIgnoreCase(uri.getScheme()) || "https".equalsIgnoreCase(uri.getScheme());
            return http && uri.getHost() != null ? uri : null;
        } catch (URISyntaxException e) {
            return null;
        }
    }

    private static boolean guestsAvailable(Map<String, String> env) {
        String raw = env.getOrDefault("MULTICA_CLOUD_URL", "").strip();
        if (raw.isEmpty()) {
            return true;
        }
        URI cloud = httpUrl(url(raw));
        return cloud != null && cloud.getUserInfo() == null && cloud.getQuery() == null && cloud.getFragment() == null;
    }
}
