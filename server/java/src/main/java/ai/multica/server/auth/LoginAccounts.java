package ai.multica.server.auth;

import ai.multica.server.account.Accounts;
import java.util.Arrays;
import java.util.Set;
import java.util.UUID;
import java.util.stream.Collectors;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class LoginAccounts {
    static final class Denied extends RuntimeException {
        final String code;

        Denied(String code, String message) {
            super(message);
            this.code = code;
        }
    }

    record Signup(UUID userId, String source, String method) {}

    private final Accounts accounts;
    private final AccountPolicy policy;
    private final JdbcClient jdbc;
    private final ApplicationEventPublisher events;
    private final boolean open;
    private final Set<String> addresses;
    private final Set<String> domains;

    LoginAccounts(Accounts accounts, AccountPolicy policy, JdbcClient jdbc, ApplicationEventPublisher events,
                  @Value("${ALLOW_SIGNUP:true}") String allowSignup,
                  @Value("${ALLOWED_EMAILS:}") String addresses,
                  @Value("${ALLOWED_EMAIL_DOMAINS:}") String domains) {
        this.accounts = accounts;
        this.policy = policy;
        this.jdbc = jdbc;
        this.events = events;
        this.open = !"false".equals(allowSignup);
        this.addresses = split(addresses);
        this.domains = split(domains);
    }

    private static Set<String> split(String value) {
        return Arrays.stream(value.split(",")).map(AccountPolicy::normalize).filter(s -> !s.isEmpty())
                .collect(Collectors.toUnmodifiableSet());
    }

    void checkAccess(String email) {
        if (AccountPolicy.disabled(null, email)) {
            throw new Denied("account_disabled", "account disabled");
        }
        if (!policy.allows(email)) {
            throw emailDenied();
        }
    }

    private static Denied emailDenied() {
        return new Denied("email_not_allowed", "email address or domain not allowed on this instance");
    }

    Accounts.User checkSignup(String email) {
        checkAccess(email);
        var user = jdbc.sql("SELECT * FROM \"user\" WHERE email = ?").param(email).query((rs, row) -> {
            if (rs.getTimestamp("deleted_at") != null || AccountPolicy.disabled(rs.getString("id"), email)) {
                throw new Denied("account_disabled", "account disabled");
            }
            return accounts.map(rs, row);
        }).optional();
        if (user.isPresent()) {
            return user.get();
        }
        int at = email.indexOf('@');
        if ((open && addresses.isEmpty() && domains.isEmpty()) || addresses.contains(email)
                || (at > 0 && domains.contains(email.substring(at + 1)))) {
            return null;
        }
        if (jdbc.sql("""
                SELECT EXISTS(SELECT 1 FROM workspace_invitation
                              WHERE invitee_email = ? AND status = 'pending' AND expires_at > now())
                """).param(email).query(Boolean.class).single()) {
            return null;
        }
        if (!open) {
            throw new Denied("signup_prohibited", "user registration is disabled on this self-hosted instance");
        }
        throw emailDenied();
    }

    Accounts.User signIn(String email, GoogleLogin.Profile profile, String source) {
        // Recheck the current registration policy and invitation even if code delivery was allowed.
        Accounts.User user = checkSignup(email);
        int at = email.indexOf('@');
        String initial = at > 0 ? email.substring(0, at) : email;
        if (user == null) {
            user = jdbc.sql("INSERT INTO \"user\" (name, email) VALUES (?, ?) RETURNING *")
                    .params(initial, email).query(accounts::map).single();
            events.publishEvent(new Signup(user.id(), source, profile == null ? "email" : "google"));
        }
        if (profile == null) {
            return user;
        }
        boolean setName = initial.equals(user.name()) && profile.name() != null && !profile.name().isEmpty();
        boolean setPicture = user.avatarUrl() == null && profile.picture() != null && !profile.picture().isEmpty();
        if (setName || setPicture) {
            try {
                // Update only the default fields. Do not write a resolved, signed avatar URL back to the database.
                return jdbc.sql("""
                        UPDATE "user" SET name = CASE WHEN name = ? AND ? THEN ? ELSE name END,
                            avatar_url = coalesce(avatar_url, ?), updated_at = now()
                        WHERE id = ? AND deleted_at IS NULL RETURNING *
                        """).params(initial, setName, profile.name(), setPicture ? profile.picture() : null, user.id())
                        .query(accounts::map).optional().orElseThrow(() -> new Denied("account_disabled", "account disabled"));
            } catch (DataAccessException ignored) {
                // Filling optional profile fields is best effort.
            }
        }
        return user;
    }
}
