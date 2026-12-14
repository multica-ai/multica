package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.UTF_8;

import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.HexFormat;
import java.util.Locale;
import java.util.Set;
import java.util.UUID;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.core.env.Environment;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

@Service
class VerificationCodes {
    private static final Logger LOG = LoggerFactory.getLogger(VerificationCodes.class);
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final String INVALIDATE = """
            UPDATE verification_code SET used = true WHERE email = ? AND purpose = 'login' AND NOT used
            """;
    private static final String ATTEMPT = """
            UPDATE verification_code SET attempts = attempts + 1
            WHERE id = (SELECT id FROM verification_code WHERE email = ? AND purpose = 'login'
                        AND NOT used AND expires_at > now() ORDER BY created_at DESC LIMIT 1)
              AND NOT used AND expires_at > now() AND attempts < 5
            RETURNING id, code_hash, code
            """;
    private static final String FAILURE = """
            INSERT INTO verification_code_lockout AS lock (email, consecutive_failures, updated_at)
            VALUES (?, 1, now())
            ON CONFLICT (email) DO UPDATE SET
                consecutive_failures = CASE WHEN lock.locked_until <= now() THEN 1 ELSE lock.consecutive_failures + 1 END,
                locked_until = CASE WHEN (lock.locked_until IS NULL OR lock.locked_until > now())
                                   AND lock.consecutive_failures + 1 >= 10 THEN now() + interval '15 minutes' END,
                updated_at = now()
            """;

    record Check(boolean accepted, int retrySeconds) {}
    private record Stored(UUID id, String codeHash, String code) {}

    private final JdbcClient jdbc;
    private final byte[] key;
    private final String fixed;

    VerificationCodes(JdbcClient jdbc, Environment env) {
        this.jdbc = jdbc;
        String secret = env.getProperty("MULTICA_VERIFICATION_CODE_SECRET", "").strip();
        if (secret.isEmpty()) {
            secret = env.getProperty("JWT_SECRET", "");
        }
        // RFC 5869 extract and the single expand block used by Go for the login purpose.
        byte[] prk = hmac(new byte[32], secret.getBytes(UTF_8));
        this.key = hmac(prk, "multica:verification-code-hmac:v1\001".getBytes(UTF_8));
        String app = env.getProperty("APP_ENV", "").strip().toLowerCase(Locale.ROOT);
        String local = env.getProperty("MULTICA_DEV_VERIFICATION_CODE", "").strip();
        fixed = Set.of("test", "local", "dev", "development").contains(app) && local.matches("[0-9]{6}") ? local : "";
    }

    boolean hasLocalCode() {
        return !fixed.isEmpty();
    }

    private static byte[] hmac(byte[] key, byte[] value) {
        try {
            var mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(key, "HmacSHA256"));
            return mac.doFinal(value);
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }

    String digest(String email, String code) {
        return HexFormat.of().formatHex(hmac(key, (AccountPolicy.normalize(email) + "\0" + code.strip()).getBytes(UTF_8)));
    }

    @Transactional
    public String create(String email) {
        // Serialize only requests for this address. A second sender sees the first insert after it commits.
        jdbc.sql("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))").param("verification:login:" + email)
                .query((rs, row) -> true).single();
        if (jdbc.sql("""
                SELECT EXISTS(SELECT 1 FROM verification_code WHERE email = ? AND purpose = 'login'
                              AND created_at > now() - interval '60 seconds')
                """).param(email).query(Boolean.class).single()) {
            return null;
        }
        String code = String.format(Locale.ROOT, "%06d", RANDOM.nextInt(1_000_000));
        jdbc.sql(INVALIDATE).param(email).update();
        jdbc.sql("""
                INSERT INTO verification_code(email, code, code_hash, expires_at, purpose)
                VALUES (?, '', ?, now() + interval '10 minutes', 'login')
                """).params(email, digest(email, code)).update();
        return code;
    }

    Check consume(String email, String code) {
        var retry = jdbc.sql("""
                SELECT ceil(extract(epoch from locked_until - now()))::int
                FROM verification_code_lockout WHERE email = ? AND locked_until > now()
                """).param(email).query(Integer.class).optional();
        if (retry.isPresent()) {
            return new Check(false, Math.max(1, retry.get()));
        }
        Stored active = jdbc.sql(ATTEMPT).param(email).query(Stored.class).optional().orElse(null);
        if (active == null) {
            return new Check(false, 0);
        }
        boolean matched = !fixed.isEmpty() && equal(fixed, code);
        if (!matched) {
            // Plaintext rows can only be in-flight codes from older replicas.
            matched = active.codeHash() != null && !active.codeHash().isEmpty()
                    ? equal(digest(email, code), active.codeHash())
                    : active.code() != null && !active.code().isEmpty() && equal(active.code(), code);
        }
        if (!matched) {
            jdbc.sql(FAILURE).param(email).update();
            return new Check(false, 0);
        }
        int claimed = jdbc.sql("UPDATE verification_code SET used = true WHERE id = ? AND NOT used")
                .param(active.id()).update();
        if (claimed == 0) {
            return new Check(false, 0);
        }
        try {
            jdbc.sql("DELETE FROM verification_code_lockout WHERE email = ?").param(email).update();
        } catch (DataAccessException e) {
            LOG.warn("Could not reset verification lockout");
        }
        return new Check(true, 0);
    }

    void cleanup() {
        try {
            jdbc.sql("DELETE FROM verification_code WHERE expires_at < now() - interval '1 hour'").update();
            jdbc.sql("""
                    DELETE FROM verification_code_lockout WHERE locked_until < now() - interval '1 hour'
                        OR (locked_until IS NULL AND updated_at < now() - interval '24 hours')
                    """).update();
        } catch (DataAccessException e) {
            LOG.warn("Could not remove expired verification rows");
        }
    }

    private static boolean equal(String a, String b) {
        return MessageDigest.isEqual(a.getBytes(UTF_8), b.getBytes(UTF_8));
    }
}
