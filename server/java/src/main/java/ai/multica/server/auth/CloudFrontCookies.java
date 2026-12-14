package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.UTF_8;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.net.URI;
import java.security.GeneralSecurityException;
import java.security.Signature;
import java.security.interfaces.RSAPrivateKey;
import java.time.Instant;
import java.util.Base64;
import java.util.Locale;
import java.util.function.Supplier;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.ssl.pem.PemContent;
import org.springframework.core.env.Environment;
import org.springframework.http.HttpHeaders;
import org.springframework.stereotype.Component;
import software.amazon.awssdk.services.secretsmanager.SecretsManagerClient;
import software.amazon.awssdk.services.secretsmanager.model.GetSecretValueRequest;

@Component
public final class CloudFrontCookies {
    private static final Logger LOG = LoggerFactory.getLogger(CloudFrontCookies.class);
    private static final String POLICY =
            "{\"Statement\":[{\"Resource\":\"%s\",\"Condition\":{\"DateLessThan\":{\"AWS:EpochTime\":%d}}}]}";
    private final String keyPair;
    private final String domain;
    private final String cookieDomain;
    private final RSAPrivateKey key;

    @Autowired
    public CloudFrontCookies(Environment env) {
        this(env, SecretsManagerClient::create);
    }

    CloudFrontCookies(Environment env, Supplier<SecretsManagerClient> clients) {
        keyPair = env.getProperty("CLOUDFRONT_KEY_PAIR_ID", "");
        domain = env.getProperty("CLOUDFRONT_DOMAIN", "");
        cookieDomain = SessionCookies.domainAttribute(env.getProperty("COOKIE_DOMAIN", ""));
        if (keyPair.isEmpty()) {
            key = null;
        } else if (!keyPair.matches("[A-Za-z0-9_-]+") || domain.isEmpty() || cookieDomain.isEmpty()) {
            LOG.warn("Incomplete CloudFront configuration, signed cookies disabled");
            key = null;
        } else {
            key = loadKey(env, clients);
        }
    }

    private static RSAPrivateKey loadKey(Environment env, Supplier<SecretsManagerClient> clients) {
        try {
            String name = env.getProperty("CLOUDFRONT_PRIVATE_KEY_SECRET", "");
            String pem;
            if (!name.isEmpty()) {
                // A configured secret is authoritative, including when the provider fails.
                try (var client = clients.get()) {
                    pem = client.getSecretValue(GetSecretValueRequest.builder().secretId(name).build()).secretString();
                }
            } else {
                String encoded = env.getProperty("CLOUDFRONT_PRIVATE_KEY", "").replace("\n", "").replace("\r", "");
                pem = new String(Base64.getDecoder().decode(encoded), UTF_8);
            }
            if (pem != null && PemContent.of(pem).getPrivateKey() instanceof RSAPrivateKey rsa) {
                return rsa;
            }
        } catch (RuntimeException ignored) {
            // Both SDK and parser exceptions may contain sensitive input.
        }
        LOG.warn("Cannot load CloudFront RSA key, signed cookies disabled");
        return null;
    }

    public boolean enabled() {
        return key != null;
    }

    void refreshIfMissing(HttpServletRequest request, HttpServletResponse response, Instant expiry) {
        String platform = request.getHeader("X-Client-Platform");
        if (!enabled() || "cli".equals(platform) || "daemon".equals(platform)) {
            return;
        }
        if (request.getCookies() != null) {
            for (var cookie : request.getCookies()) {
                if ("CloudFront-Policy".equals(cookie.getName())) {
                    return;
                }
            }
        }
        sign(response, expiry);
    }

    void sign(HttpServletResponse response, Instant expiry) {
        if (!enabled()) {
            return;
        }
        byte[] policy = policy("https://" + domain + "/*", expiry);
        byte[] signature = signature(policy);
        if (signature == null) {
            return;
        }
        String attributes = "; Path=/" + cookieDomain + "; Expires=" + SessionCookies.EXPIRES.format(expiry)
                + "; HttpOnly; Secure; SameSite=None";
        response.addHeader(HttpHeaders.SET_COOKIE, "CloudFront-Policy=" + encode(policy) + attributes);
        response.addHeader(HttpHeaders.SET_COOKIE, "CloudFront-Signature=" + encode(signature) + attributes);
        response.addHeader(HttpHeaders.SET_COOKIE, "CloudFront-Key-Pair-Id=" + keyPair + attributes);
    }

    /** Return null when a single stored object cannot safely be signed. */
    public String signedUrl(String raw, Instant expiry) {
        if (!enabled() || raw == null || raw.contains("*")) {
            return null;
        }
        try {
            var uri = URI.create(raw);
            if (!"https".equalsIgnoreCase(uri.getScheme()) || !domain.equalsIgnoreCase(uri.getRawAuthority())
                    || uri.getRawFragment() != null || uri.getRawPath().length() <= 1) {
                return null;
            }
        } catch (IllegalArgumentException e) {
            return null;
        }
        byte[] policy = policy(raw, expiry);
        byte[] signature = signature(policy);
        return signature == null ? null : raw + (raw.contains("?") ? "&" : "?") + "Policy=" + encode(policy)
                + "&Signature=" + encode(signature) + "&Key-Pair-Id=" + keyPair;
    }

    private static byte[] policy(String resource, Instant expiry) {
        return String.format(Locale.ROOT, POLICY, resource, expiry.getEpochSecond()).getBytes(UTF_8);
    }

    private byte[] signature(byte[] policy) {
        try {
            // Match the CloudFront custom policy and RSA PKCS#1 v1.5 algorithm used by Go.
            var signer = Signature.getInstance("SHA1withRSA");
            signer.initSign(key);
            signer.update(policy);
            return signer.sign();
        } catch (GeneralSecurityException e) {
            LOG.warn("Could not sign CloudFront policy");
            return null;
        }
    }

    private static String encode(byte[] value) {
        return Base64.getEncoder().encodeToString(value).replace('+', '-').replace('=', '_').replace('/', '~');
    }
}
