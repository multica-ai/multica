package ai.multica.server;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

class DatabaseTest {
    @Test
    void acceptsExistingDatabaseUrlWithoutLeakingCredentialsIntoJdbcUrl() {
        var details = new Database("postgres://user%3Aname:a+b%3A%40%2F@[::1]:5433/app?sslmode=require");
        assertThat(details.getJdbcUrl()).isEqualTo("jdbc:postgresql://[::1]:5433/app?sslmode=require");
        assertThat(details.getUsername()).isEqualTo("user:name");
        assertThat(details.getPassword()).isEqualTo("a+b:@/");
        assertThat(details.toString()).doesNotContain("a+b");
    }

    @Test
    void acceptsPostgresqlSchemeWithNoPassword() {
        var details = new Database("postgresql://user@localhost/app");
        assertThat(details.getUsername()).isEqualTo("user");
        assertThat(details.getPassword()).isNull();
        assertThat(details.getJdbcUrl()).isEqualTo("jdbc:postgresql://localhost/app");
    }

    @ParameterizedTest
    @ValueSource(strings = {"mysql://user:private@db/schema", "postgres://a:private@/db", "private %"})
    void invalidConnectionDoesNotDiscloseTheInput(String url) {
        assertThatThrownBy(() -> new Database(url)).isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("DATABASE_URL").hasMessageNotContaining("private").hasNoCause();
    }
}
