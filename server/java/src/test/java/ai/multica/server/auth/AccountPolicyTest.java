package ai.multica.server.auth;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

class AccountPolicyTest {
    @Test
    void restrictsExactAndWildcardAddressesWithoutAllowingSubdomains() {
        var policy = new AccountPolicy(" a+B@example.test, *@Allowed.test ,");
        assertThat(policy.allows("A+b@example.test")).isTrue();
        assertThat(policy.allows("A@example.test")).isFalse();
        assertThat(policy.allows("a@allowed.test")).isTrue();
        assertThat(policy.allows("a@sub.allowed.test")).isFalse();
        assertThat(policy.allows("")).isFalse();
        assertThat(new AccountPolicy("").allows("")).isTrue();
    }

    @ParameterizedTest
    @ValueSource(strings = {"a", "*@-no.test", "a@host.", "a@host..test", "*@*.test", "a*b@example.test",
            "Alice <a@example.test>", "a@dev@host", "a@team_test", "a..b@example.test"})
    void rejectsInvalidRulesWithoutEchoingTheirContents(String raw) {
        assertThatThrownBy(() -> new AccountPolicy(raw)).isInstanceOf(IllegalArgumentException.class)
                .hasMessage("Invalid ACCESS_ALLOWED_EMAILS entry");
    }

    @Test
    void temporaryRestrictionsMatchGo() throws Exception {
        String source = Files.readString(Path.of("../internal/auth/temporary_disabled_users.go"));
        var entries = Pattern.compile("\"([^\"]+)\":\\s*\\{\\}").matcher(source);
        int count = 0;
        while (entries.find()) {
            String value = entries.group(1);
            boolean email = value.contains("@");
            assertThat(AccountPolicy.disabled(email ? null : value, email ? value : null)).isTrue();
            count++;
        }
        assertThat(count).isEqualTo(4);
        assertThat(AccountPolicy.disabled(null, "user@example.test")).isFalse();
    }
}
