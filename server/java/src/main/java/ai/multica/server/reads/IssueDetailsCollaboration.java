package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.config.PublicFeatureFlags;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.Set;
import java.util.UUID;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.core.env.Environment;
import org.springframework.stereotype.Service;

@Service
class IssueDetailsCollaboration {
    private static final Duration TIMEOUT = Duration.ofSeconds(2);
    private final String endpoint;
    private final String secret;
    private final Boolean enabled;
    private final HttpClient client;

    @Autowired
    IssueDetailsCollaboration(Environment env) {
        this(env, null);
    }

    IssueDetailsCollaboration(Environment env, HttpClient client) {
        endpoint = env.getProperty("COLLAB_INTERNAL_URL", "").strip().replaceFirst("/+$", "");
        secret = env.getProperty("COLLAB_SECRET", "").strip();
        enabled = endpoint.isEmpty() || secret.isEmpty() ? Boolean.FALSE : decision(env);
        this.client = client != null || !Boolean.TRUE.equals(enabled) ? client
                : HttpClient.newBuilder().followRedirects(HttpClient.Redirect.NEVER).connectTimeout(TIMEOUT).build();
    }

    private static Boolean decision(Environment env) {
        try {
            return PublicFeatureFlags.issueDescriptionLive(env);
        } catch (IOException | IllegalArgumentException e) {
            return null;
        }
    }

    static final class ConfigurationUnavailable extends RuntimeException {}

    private record Flush(boolean loaded) {}

    boolean flush(HttpServletRequest request, UUID issue) {
        if (TaskActor.from(request) == null || Boolean.FALSE.equals(enabled)) {
            return false;
        }
        if (enabled == null) {
            throw new ConfigurationUnavailable();
        }
        try {
            URI uri = URI.create(endpoint + "/internal/documents/issue:" + issue + "/flush");
            if (uri.getHost() == null || uri.getUserInfo() != null || uri.getRawQuery() != null || uri.getFragment() != null) {
                throw new ConfigurationUnavailable();
            }
            var call = HttpRequest.newBuilder(uri).timeout(TIMEOUT)
                    .header("Content-Type", "application/json").header("X-Collab-Secret", secret)
                    .POST(HttpRequest.BodyPublishers.ofString("{}")).build();
            var response = client.send(call, HttpResponse.BodyHandlers.ofByteArray());
            int status = response.statusCode();
            if (status == 404) {
                return true;
            }
            if (Set.of(200, 409, 413).contains(status) && response.body().length <= (16 << 20)) {
                RequestJson.reader(Flush.class).readValue(response.body());
                return true;
            }
        } catch (IllegalArgumentException e) {
            throw new ConfigurationUnavailable();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        } catch (IOException e) {
            // Go also serves the stored description if a live session cannot flush.
        }
        return false;
    }
}
