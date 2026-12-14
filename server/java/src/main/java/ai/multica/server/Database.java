package ai.multica.server;

import java.net.URI;
import java.nio.charset.StandardCharsets;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.boot.autoconfigure.jdbc.JdbcConnectionDetails;
import org.springframework.stereotype.Component;
import org.springframework.web.util.UriUtils;

@Component
final class Database implements JdbcConnectionDetails {
    private final String jdbcUrl;
    private final String username;
    private final String password;

    Database(@Value("${DATABASE_URL:}") String databaseUrl) {
        String value = databaseUrl.isBlank()
                ? "postgres://multica:multica@localhost:5432/multica?sslmode=disable" : databaseUrl;
        try {
            URI uri = URI.create(value);
            if (!("postgres".equals(uri.getScheme()) || "postgresql".equals(uri.getScheme()))
                    || uri.getHost() == null || uri.getFragment() != null) {
                throw new IllegalArgumentException();
            }
            String[] auth = uri.getRawUserInfo() == null ? new String[0] : uri.getRawUserInfo().split(":", 2);
            username = auth.length == 0 ? null : UriUtils.decode(auth[0], StandardCharsets.UTF_8);
            password = auth.length < 2 ? null : UriUtils.decode(auth[1], StandardCharsets.UTF_8);
            jdbcUrl = "jdbc:postgresql://" + uri.getHost() + (uri.getPort() == -1 ? "" : ":" + uri.getPort())
                    + uri.getRawPath() + (uri.getRawQuery() == null ? "" : "?" + uri.getRawQuery());
        } catch (IllegalArgumentException e) {
            // URI parsing exceptions include the input, which can contain credentials.
            throw new IllegalArgumentException("Expected a postgres:// or postgresql:// DATABASE_URL with a host");
        }
    }

    @Override
    public String getJdbcUrl() {
        return jdbcUrl;
    }

    @Override
    public String getUsername() {
        return username;
    }

    @Override
    public String getPassword() {
        return password;
    }
}
