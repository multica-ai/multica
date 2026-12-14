package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.UTF_8;

import ai.multica.server.RequestJson;
import com.fasterxml.jackson.databind.DeserializationFeature;
import java.io.IOException;
import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicInteger;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Service;

@Service
public final class GoogleLogin {
    private static final String EXCHANGE_ERROR = "failed to exchange code with Google";
    private static final String PROFILE_ERROR = "failed to fetch user info from Google";
    private static final Duration TIMEOUT = Duration.ofSeconds(15);
    private static final HttpClient CLIENT = HttpClient.newBuilder().connectTimeout(TIMEOUT)
            .followRedirects(HttpClient.Redirect.NEVER).build();
    private final String clientId;
    private final String clientSecret;
    private final String defaultRedirect;
    private final URI tokenEndpoint;
    private final URI profileEndpoint;

    @Autowired
    public GoogleLogin(@Value("${GOOGLE_CLIENT_ID:}") String clientId,
                       @Value("${GOOGLE_CLIENT_SECRET:}") String clientSecret,
                       @Value("${GOOGLE_REDIRECT_URI:}") String defaultRedirect) {
        this(clientId, clientSecret, defaultRedirect, URI.create("https://oauth2.googleapis.com/token"),
                URI.create("https://www.googleapis.com/oauth2/v2/userinfo"));
    }

    GoogleLogin(String clientId, String clientSecret, String defaultRedirect, URI tokenEndpoint, URI profileEndpoint) {
        this.clientId = clientId;
        this.clientSecret = clientSecret;
        this.defaultRedirect = defaultRedirect;
        this.tokenEndpoint = tokenEndpoint;
        this.profileEndpoint = profileEndpoint;
    }

    public record Profile(String email, String name, String picture) {
        @Override public String toString() { return "Profile[redacted]"; }
    }

    private record Access(String accessToken, String idToken, String tokenType) {
        @Override public String toString() { return "Access[redacted]"; }
    }

    private record ProviderError(String error) {}

    public static final class Failure extends RuntimeException {
        private final int status;
        private final String code;

        public Failure(int status, String code, String message) {
            super(message);
            this.status = status;
            this.code = code;
        }

        public int status() { return status; }
        public String code() { return code; }
    }

    public Profile exchange(String code, String redirectUri) {
        if (code == null || code.isEmpty()) {
            throw new Failure(400, "", "code is required");
        }
        if (clientId.isEmpty() || clientSecret.isEmpty()) {
            throw new Failure(403, "google_login_not_configured", "Google login is not configured");
        }
        String redirect = redirectUri == null || redirectUri.isEmpty() ? defaultRedirect : redirectUri;
        String form = "client_id=" + encode(clientId) + "&client_secret=" + encode(clientSecret)
                + "&code=" + encode(code) + "&grant_type=authorization_code&redirect_uri=" + encode(redirect);
        var tokenRequest = HttpRequest.newBuilder(tokenEndpoint).timeout(TIMEOUT)
                .header("Content-Type", "application/x-www-form-urlencoded")
                .POST(HttpRequest.BodyPublishers.ofString(form)).build();
        String token = accessToken(send(tokenRequest));
        HttpRequest profileRequest;
        try {
            profileRequest = HttpRequest.newBuilder(profileEndpoint).timeout(TIMEOUT)
                    .header("Authorization", "Bearer " + token).GET().build();
        } catch (IllegalArgumentException e) {
            throw new Failure(502, "", PROFILE_ERROR);
        }
        return profile(send(profileRequest));
    }

    private static String encode(String value) {
        return URLEncoder.encode(value, UTF_8).replace("*", "%2A").replace("%7E", "~");
    }

    private static HttpResponse<byte[]> send(HttpRequest request) {
        boolean token = "POST".equals(request.method());
        String failure = token ? EXCHANGE_ERROR : PROFILE_ERROR;
        var status = new AtomicInteger();
        var result = CLIENT.sendAsync(request, info -> {
            status.set(info.statusCode());
            if (!token && info.statusCode() != 200) {
                return HttpResponse.BodySubscribers.replacing(new byte[0]);
            }
            return HttpResponse.BodySubscribers.ofByteArray();
        });
        try {
            // The deadline covers the response body as well as connection and response headers.
            return result.get(TIMEOUT.toMillis(), TimeUnit.MILLISECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            result.cancel(true);
        } catch (ExecutionException | TimeoutException e) {
            result.cancel(true);
            if (token && status.get() != 0) {
                failure = "failed to read Google token response";
            } else if (!token && status.get() == 200) {
                failure = "failed to parse Google user info";
            }
        }
        // Transport errors and response bodies can contain authorization codes or access tokens.
        throw new Failure(502, "", failure);
    }

    private static String accessToken(HttpResponse<byte[]> response) {
        if (response.statusCode() != 200) {
            if (response.statusCode() == 400 && invalidGrant(response.body())) {
                throw new Failure(400, "oauth_code_invalid", EXCHANGE_ERROR);
            }
            throw new Failure(502, "", EXCHANGE_ERROR);
        }
        Access result;
        try {
            result = RequestJson.reader(Access.class).with(DeserializationFeature.FAIL_ON_TRAILING_TOKENS)
                    .readValue(response.body());
        } catch (IOException e) {
            throw new Failure(502, "", "failed to parse Google token response");
        }
        if (result == null || result.accessToken() == null || result.accessToken().isBlank()) {
            throw new Failure(502, "", "invalid Google token response");
        }
        return result.accessToken();
    }

    private static boolean invalidGrant(byte[] body) {
        try {
            ProviderError error = RequestJson.reader(ProviderError.class)
                    .with(DeserializationFeature.FAIL_ON_TRAILING_TOKENS).readValue(body);
            return error != null && "invalid_grant".equals(error.error());
        } catch (IOException e) {
            return false;
        }
    }

    private static Profile profile(HttpResponse<byte[]> response) {
        if (response.statusCode() != 200) {
            throw new Failure(502, "", PROFILE_ERROR);
        }
        Profile user;
        try {
            user = RequestJson.reader(Profile.class).readValue(response.body());
        } catch (IOException e) {
            throw new Failure(502, "", "failed to parse Google user info");
        }
        if (user == null) {
            throw new Failure(502, "", "invalid Google user info");
        }
        String email = AccountPolicy.normalize(user.email());
        if (email.isEmpty()) {
            throw new Failure(400, "google_account_no_email", "Google did not provide an email address for this sign-in");
        }
        if (AccountPolicy.disabled(null, email)) {
            throw new Failure(403, "account_disabled", "account disabled");
        }
        return new Profile(email, user.name() == null ? "" : user.name(), user.picture() == null ? "" : user.picture());
    }
}
