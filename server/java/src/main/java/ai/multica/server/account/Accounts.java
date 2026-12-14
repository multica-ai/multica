package ai.multica.server.account;

import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.ObjectReader;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.time.ZoneId;
import java.time.format.DateTimeFormatter;
import java.util.UUID;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
public class Accounts {
    private static final DateTimeFormatter RFC3339 =
            DateTimeFormatter.ofPattern("uuuu-MM-dd'T'HH:mm:ssXXX").withZone(ZoneId.systemDefault());
    private final JdbcClient jdbc;
    private final AvatarUrls avatars;
    private final ObjectReader reader;

    public Accounts(JdbcClient jdbc, AvatarUrls avatars, ObjectMapper json) {
        this.jdbc = jdbc;
        this.avatars = avatars;
        this.reader = json.reader().with(DeserializationFeature.USE_BIG_DECIMAL_FOR_FLOATS);
    }

    public record User(UUID id, String name, String email, String avatarUrl, String language, String timezone,
                       String onboardedAt, JsonNode onboardingQuestionnaire, String profileDescription,
                       String githubLogin, String githubNoreplyEmail, String gitName, String gitEmail,
                       String whatsNewSeenVersion, int starPromptShownCount, String starPromptLastShownAt,
                       String starPromptStarredAt, String createdAt, String updatedAt) {}

    public User get(UUID userId) {
        return jdbc.sql("SELECT * FROM \"user\" WHERE id = ?").param(userId).query(this::map).single();
    }

    public User map(ResultSet rs, int row) throws SQLException {
        String login = rs.getString("github_login");
        String github = AccountInput.trim(login);
        long githubId = rs.getLong("github_user_id");
        String noreply = githubId > 0 && github != null && !github.isEmpty()
                ? githubId + "+" + github + "@users.noreply.github.com" : null;
        return new User(rs.getObject("id", UUID.class), rs.getString("name"), rs.getString("email"),
                avatars.resolve(rs.getString("avatar_url")), rs.getString("language"), rs.getString("timezone"),
                timestamp(rs.getTimestamp("onboarded_at")), questionnaire(rs.getString("onboarding_questionnaire")),
                rs.getString("profile_description"), login, noreply, rs.getString("git_name"), rs.getString("git_email"),
                rs.getString("whats_new_seen_version"), rs.getInt("star_prompt_shown_count"),
                timestamp(rs.getTimestamp("star_prompt_last_shown_at")), timestamp(rs.getTimestamp("star_prompt_starred_at")),
                timestamp(rs.getTimestamp("created_at")), timestamp(rs.getTimestamp("updated_at")));
    }

    JsonNode questionnaire(String raw) throws SQLException {
        try {
            return reader.readTree(raw == null || raw.isEmpty() ? "{}" : raw);
        } catch (JsonProcessingException e) {
            throw new SQLException("Invalid questionnaire JSON", e);
        }
    }

    private static String timestamp(Timestamp value) {
        return value == null ? null : RFC3339.format(value.toInstant());
    }
}
