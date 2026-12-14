package ai.multica.server.auth;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HashSet;
import java.util.HexFormat;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Pattern;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;

@Component
final class AccountPolicy {
    private static final Pattern LOCAL = Pattern.compile("[a-z0-9!#$%&'+/=?^_`{|}~-]+(?:\\.[a-z0-9!#$%&'+/=?^_`{|}~-]+)*");
    private static final Pattern LABEL = Pattern.compile("[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?");
    // Hashes of the temporary account restrictions in internal/auth/temporary_disabled_users.go.
    // Keep raw account identifiers out of the Java sources and diagnostics.
    private static final Set<String> DISABLED_IDS = Set.of(
            "0c3fa5a91d87016f72e24d74c6c0eab322dd571c1ba05bcb62468eccbefa2aad",
            "e5b2898535165f97d17024c97ef3b6a7da6e7ebacd3e8509d09cdab312eb54d8");
    private static final Set<String> DISABLED_EMAILS = Set.of(
            "454de3fd7d20e05c4ea1956810f0b6bd0b050a237115217e8d98691bba4694af",
            "05db2abffd10e103d96e9a753ca972ca17dac6a97b1f5d46ddf5e6fd8e3f4965");
    private final Set<String> emails = new HashSet<>();
    private final Set<String> domains = new HashSet<>();

    AccountPolicy(@Value("${ACCESS_ALLOWED_EMAILS:}") String configured) {
        for (String item : configured.split(",")) {
            String entry = normalize(item);
            if (entry.isEmpty()) {
                continue;
            }
            int at = entry.indexOf('@');
            String local = at < 0 ? "" : entry.substring(0, at);
            String domain = entry.substring(at + 1);
            if ((!local.equals("*") && !LOCAL.matcher(local).matches()) || domain.length() > 253
                    || !Pattern.compile("\\.").splitAsStream(domain).allMatch(d -> LABEL.matcher(d).matches())
                    || domain.isEmpty() || domain.endsWith(".")) {
                throw new IllegalArgumentException("Invalid ACCESS_ALLOWED_EMAILS entry");
            }
            if (local.equals("*")) {
                domains.add(domain);
            } else {
                emails.add(entry);
            }
        }
    }

    static String normalize(String value) {
        return value == null ? "" : value.strip().toLowerCase(Locale.ROOT);
    }

    static String hash(String value) {
        try {
            byte[] digest = MessageDigest.getInstance("SHA-256").digest(value.getBytes(StandardCharsets.UTF_8));
            return HexFormat.of().formatHex(digest);
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    static boolean disabled(String userId, String email) {
        return (userId != null && DISABLED_IDS.contains(hash(normalize(userId))))
                || (email != null && DISABLED_EMAILS.contains(hash(normalize(email))));
    }

    boolean allows(String email) {
        if (emails.isEmpty() && domains.isEmpty()) {
            return true;
        }
        String value = normalize(email);
        int at = value.lastIndexOf('@');
        return emails.contains(value) || (at > 0 && domains.contains(value.substring(at + 1)));
    }
}
