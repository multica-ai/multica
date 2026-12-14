package ai.multica.server.reads;

import com.fasterxml.jackson.core.JsonParseException;
import com.fasterxml.jackson.core.JsonParser;
import com.fasterxml.jackson.core.JsonToken;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.EmptyResultDataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;

@Service
class NotificationPreferences {
    private enum Action { PUT, PATCH, RESOLVE_PROMPT }
    private static final Set<String> TOGGLES = Set.of(
            "assignments", "status_changes", "comments", "squad_handoffs", "chat_replies", "mentions",
            "reactions", "updates", "agent_activity", "new_issues", "system_notifications",
            "auto_archive_completed", "auto_archive_on_agent_trigger", "auto_archive_on_comment",
            "auto_archive_on_status", "auto_archive_on_assignee", "auto_archive_on_priority",
            "auto_archive_on_project", "auto_archive_on_dates", "auto_archive_on_labels");
    private static final Set<String> MUTED_BY_DEFAULT = Set.of("status_changes", "squad_handoffs");
    private static final String GET = """
            SELECT COALESCE(p.preferences, '{}'::jsonb)::text
            FROM member m LEFT JOIN notification_preference p
              ON m.workspace_id = p.workspace_id AND m.user_id = p.user_id
            WHERE m.workspace_id = ? AND m.user_id = ?
            """;
    private static final String UPSERT = """
            INSERT INTO notification_preference (workspace_id, user_id, preferences)
            SELECT m.workspace_id, m.user_id, ?::jsonb FROM member m
            WHERE m.workspace_id = ? AND m.user_id = ?
            ON CONFLICT (workspace_id, user_id) DO UPDATE SET
              preferences = CASE WHEN ? THEN notification_preference.preferences || EXCLUDED.preferences
                                 ELSE EXCLUDED.preferences END,
              updated_at = now()
            RETURNING preferences::text
            """;

    private final JdbcTemplate jdbc;
    private final ObjectMapper json;

    NotificationPreferences(JdbcTemplate jdbc, ObjectMapper json) {
        this.jdbc = jdbc;
        this.json = json;
    }

    record Result(boolean autoArchivePrompt, Map<String, String> preferences, UUID workspaceId) {}

    ResponseEntity<?> get(ReadContext ctx) {
        try {
            return response(ctx, jdbc.queryForObject(GET, String.class, ctx.workspaceId(), ctx.userId()));
        } catch (EmptyResultDataAccessException e) {
            return error(404, "workspace not found");
        } catch (DataAccessException e) {
            return error(500, "failed to get notification preferences");
        }
    }

    ResponseEntity<?> put(ReadContext ctx, byte[] body) {
        return update(ctx, body, Action.PUT);
    }

    ResponseEntity<?> patch(ReadContext ctx, byte[] body) {
        return update(ctx, body, Action.PATCH);
    }

    ResponseEntity<?> resolvePrompt(ReadContext ctx, byte[] body) {
        return update(ctx, body, Action.RESOLVE_PROMPT);
    }

    private ResponseEntity<?> update(ReadContext ctx, byte[] body, Action action) {
        Map<String, String> preferences;
        try {
            preferences = decode(body);
        } catch (IOException e) {
            return error(400, "invalid request body");
        }
        if (preferences == null) {
            return error(400, "preferences field is required");
        }
        for (var entry : preferences.entrySet()) {
            String group = entry.getKey();
            String value = entry.getValue();
            boolean valid;
            switch (group) {
                case "others_issues" -> valid = value.equals("all") || value.equals("key_updates");
                case "after_auto_archive" -> valid = value.equals("stay") || value.equals("next");
                default -> {
                    if (!TOGGLES.contains(group)) {
                        return error(400, "invalid preference group: " + group);
                    }
                    valid = value.equals("all") || value.equals("muted");
                }
            }
            if (!valid) {
                return error(400, "invalid preference value: " + value);
            }
        }
        // Legacy PUT clients leave enabled groups out. PATCH clients only send what changed.
        if (action == Action.PUT) {
            MUTED_BY_DEFAULT.forEach(group -> preferences.putIfAbsent(group, "all"));
        }
        if (action == Action.RESOLVE_PROMPT) {
            for (String group : preferences.keySet()) {
                if (!group.startsWith("auto_archive_")) {
                    return error(400, "invalid preference group: " + group);
                }
            }
        }
        try {
            String data = json.writeValueAsString(preferences);
            if (action == Action.RESOLVE_PROMPT) {
                // One answer applies to all of this user's pending workspaces.
                jdbc.update("""
                        UPDATE notification_preference
                        SET preferences = (preferences - 'auto_archive_prompt') || ?::jsonb, updated_at = now()
                        WHERE user_id = ? AND preferences ->> 'auto_archive_prompt' IS NOT NULL
                        """, data, ctx.userId());
                return get(ctx);
            }
            return response(ctx, jdbc.queryForObject(UPSERT, String.class, data, ctx.workspaceId(), ctx.userId(),
                    action == Action.PATCH));
        } catch (IOException e) {
            return error(500, "failed to marshal preferences");
        } catch (EmptyResultDataAccessException e) {
            return error(404, "workspace not found");
        } catch (DataAccessException e) {
            return error(500, "failed to update notification preferences");
        }
    }

    private Map<String, String> decode(byte[] body) throws IOException {
        if (body == null) {
            throw new IOException("empty body");
        }
        try (var parser = json.getFactory().createParser(new String(body, StandardCharsets.UTF_8))) {
            if (parser.nextToken() == JsonToken.VALUE_NULL) {
                return null;
            }
            if (!parser.isExpectedStartObjectToken()) {
                throw new JsonParseException(parser, "expected request object");
            }
            Map<String, String> values = null;
            while (parser.nextToken() == JsonToken.FIELD_NAME) {
                String name = parser.currentName();
                parser.nextToken();
                if ("preferences".equalsIgnoreCase(name)) {
                    values = readMap(parser, values);
                } else {
                    parser.skipChildren();
                }
            }
            return values;
        }
    }

    // Match Go's map[string]string decoder, including null values and repeated object fields.
    private static Map<String, String> readMap(JsonParser parser, Map<String, String> values) throws IOException {
        if (parser.currentToken() == JsonToken.VALUE_NULL) {
            return null;
        }
        if (!parser.isExpectedStartObjectToken()) {
            throw new JsonParseException(parser, "expected preferences object");
        }
        if (values == null) {
            values = new TreeMap<>();
        }
        while (parser.nextToken() == JsonToken.FIELD_NAME) {
            String key = parser.currentName();
            String value = switch (parser.nextToken()) {
                case VALUE_STRING -> parser.getText();
                case VALUE_NULL -> "";
                default -> throw new JsonParseException(parser, "expected preference string");
            };
            values.put(key, value);
        }
        return values;
    }

    private ResponseEntity<?> response(ReadContext ctx, String data) {
        var values = new TreeMap<String, String>();
        try (var parser = json.getFactory().createParser(data)) {
            parser.nextToken();
            readMap(parser, values);
        } catch (IOException e) {
            // A malformed stored map falls back to the defaults as a whole.
            values.clear();
        }
        boolean prompt = values.remove("auto_archive_prompt") != null;
        MUTED_BY_DEFAULT.forEach(group -> values.putIfAbsent(group, "muted"));
        return ResponseEntity.ok(new Result(prompt, values, ctx.workspaceId()));
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
