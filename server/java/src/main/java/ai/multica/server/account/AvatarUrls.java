package ai.multica.server.account;

import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.util.Base64;
import java.util.Locale;
import java.util.Set;
import java.util.UUID;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.core.env.Environment;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
public class AvatarUrls {
    private static final String SERVED = "/api/avatars/";
    private static final Set<String> IMAGES = Set.of(".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp", ".ico");
    private final JdbcClient jdbc;
    private final String prefix;
    private final String publicUrl;
    private final boolean publicCdn;
    private final SecretKeySpec signingKey;

    public AvatarUrls(JdbcClient jdbc, Environment env, @Value("${JWT_SECRET:}") String secret) {
        this.jdbc = jdbc;
        String bucket = env.getProperty("S3_BUCKET", "");
        String cdn = env.getProperty("CLOUDFRONT_DOMAIN", "");
        prefix = objectPrefix(env, bucket, cdn);
        publicUrl = env.getProperty("MULTICA_PUBLIC_URL", "").strip().replaceFirst("/+$", "");
        boolean signed = !env.getProperty("CLOUDFRONT_KEY_PAIR_ID", "").isEmpty()
                && !env.getProperty("COOKIE_DOMAIN", "").isEmpty()
                && (!env.getProperty("CLOUDFRONT_PRIVATE_KEY_SECRET", "").isEmpty()
                    || !env.getProperty("CLOUDFRONT_PRIVATE_KEY", "").isEmpty());
        publicCdn = !bucket.isEmpty() && !cdn.isEmpty() && !signed;
        try {
            byte[] key = MessageDigest.getInstance("SHA-256")
                    .digest(("avatar-url:" + secret).getBytes(StandardCharsets.UTF_8));
            signingKey = secret.isBlank() ? null : new SecretKeySpec(key, "HmacSHA256");
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }

    private static String objectPrefix(Environment env, String bucket, String cdn) {
        if (bucket.isEmpty()) {
            return env.getProperty("LOCAL_UPLOAD_BASE_URL", "").replaceFirst("/$", "") + "/uploads/";
        }
        if (!cdn.isEmpty()) {
            return "https://" + cdn + "/";
        }
        String endpoint = env.getProperty("AWS_ENDPOINT_URL", "").replaceFirst("/+$", "");
        boolean pathStyle = switch (env.getProperty("S3_USE_PATH_STYLE", "").strip().toLowerCase(Locale.ROOT)) {
            case "1", "t", "true", "y", "yes", "on" -> true;
            case "0", "f", "false", "n", "no", "off" -> false;
            default -> !endpoint.isEmpty();
        };
        if (!endpoint.isEmpty()) {
            if (pathStyle) {
                return endpoint + "/" + bucket + "/";
            }
            try {
                var uri = URI.create(endpoint);
                if (uri.getScheme() == null || uri.getRawAuthority() == null) {
                    return endpoint + "/";
                }
                return uri.getScheme() + "://" + bucket + "." + uri.getRawAuthority() + uri.getRawPath() + "/";
            } catch (IllegalArgumentException e) {
                return endpoint + "/";
            }
        }
        String region = env.getProperty("S3_REGION", "");
        String host = "s3." + (region.isEmpty() ? "us-west-2" : region) + ".amazonaws.com/";
        return pathStyle || bucket.contains(".") ? "https://" + host + bucket + "/" : "https://" + bucket + "." + host;
    }

    public String resolve(String raw) {
        if (raw == null || raw.isEmpty() || signingKey == null) {
            return raw;
        }
        String key = servedKey(raw);
        if (key == null) {
            if (!raw.startsWith(prefix) || publicCdn) {
                return raw;
            }
            key = raw.substring(prefix.length());
            if (!image(key)) {
                return raw;
            }
        }
        return publicUrl + SERVED + signature(key) + "/" + key;
    }

    String accept(String raw, String current) {
        String value = AccountInput.trim(raw);
        String key = servedKey(value);
        if (key != null) {
            value = prefix + key;
        }
        if (value.equals(AccountInput.trim(current)) || !value.startsWith(prefix) || value.equals(prefix)) {
            return value;
        }
        if (!publishable(value.substring(prefix.length()))) {
            throw new AccountInput.Failure(403,
                    "avatar_url must reference a standalone image upload, not a file attached to an issue, comment, or chat");
        }
        return value;
    }

    private static boolean image(String key) {
        int dot = key.lastIndexOf('.');
        return dot >= 0 && IMAGES.contains(key.substring(dot).toLowerCase(Locale.ROOT));
    }

    private boolean publishable(String key) {
        if (!image(key)) {
            return false;
        }
        if (!key.startsWith("workspaces/")) {
            return true;
        }
        UUID attachment = AccountInput.uuid(key.substring(key.lastIndexOf('/') + 1, key.lastIndexOf('.')));
        if (attachment == null) {
            return false;
        }
        try {
            return jdbc.sql("""
                    SELECT EXISTS (SELECT 1 FROM attachment WHERE id = ? AND lower(content_type) LIKE 'image/%'
                      AND issue_id IS NULL AND comment_id IS NULL AND chat_session_id IS NULL
                      AND chat_message_id IS NULL AND task_id IS NULL)
                    """).param(attachment).query(Boolean.class).single();
        } catch (DataAccessException e) {
            return false;
        }
    }

    private String servedKey(String raw) {
        if (signingKey == null || !raw.contains(SERVED)) {
            return null;
        }
        String path;
        try {
            path = raw.startsWith("/") ? raw : URI.create(raw).getPath();
        } catch (IllegalArgumentException e) {
            return null;
        }
        if (path == null || !path.startsWith(SERVED)) {
            return null;
        }
        int slash = path.indexOf('/', SERVED.length());
        if (slash < 0 || slash == path.length() - 1) {
            return null;
        }
        String key = path.substring(slash + 1);
        return MessageDigest.isEqual(signature(key).getBytes(StandardCharsets.UTF_8),
                path.substring(SERVED.length(), slash).getBytes(StandardCharsets.UTF_8)) ? key : null;
    }

    private String signature(String key) {
        try {
            var mac = Mac.getInstance("HmacSHA256");
            mac.init(signingKey);
            return Base64.getUrlEncoder().withoutPadding().encodeToString(mac.doFinal(key.getBytes(StandardCharsets.UTF_8)));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }
}
