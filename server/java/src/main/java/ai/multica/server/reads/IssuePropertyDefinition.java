package ai.multica.server.reads;

import static ai.multica.server.reads.ProjectQuery.lower;
import static ai.multica.server.reads.ProjectQuery.quote;

import ai.multica.server.RequestJson;
import com.fasterxml.jackson.annotation.JsonInclude;
import java.io.IOException;
import java.math.BigDecimal;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;

record IssuePropertyDefinition(UUID id, UUID workspaceId, String name, String type, String description, String icon,
                               Config config, BigDecimal position, boolean archived, String archivedAt,
                               long usageCount, String createdAt, String updatedAt) {
    private static final List<String> TYPES = List.of("text", "number", "select", "multi_select", "date", "checkbox",
            "url", "actor", "multi_actor", "multi_text", "multi_url");
    private static final Set<String> RESERVED = Set.of("status", "priority", "assignee", "project", "parent",
            "stage", "label", "labels", "start_date", "due_date", "title", "description", "creator", "created_at",
            "updated_at", "metadata", "properties");
    private static final Set<String> ICONS = Set.of(
            "circle-dot", "signal-high", "user-round", "folder-kanban", "calendar-days", "tag", "milestone", "flag",
            "bookmark", "star", "target", "shield", "bug", "zap", "rocket", "sparkles", "lightbulb", "globe-2",
            "link", "hash", "list-checks", "circle-check", "clock-3", "briefcase-business", "layers-3", "gauge",
            "database", "code-2", "palette", "megaphone", "map-pin", "package", "wrench", "heart", "circle-alert",
            "lock-keyhole");
    private static final Pattern SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final Pattern COLOR = Pattern.compile("#?[0-9A-Fa-f]{6}");

    record Create(String name, String type, String description, String icon, Config config) {}
    record Patch(String name, String description, String icon, Config config, Boolean archived) {}
    record Option(String id, String name, String color) {
        Option {
            id = id == null ? "" : id;
            name = name == null ? "" : name;
            color = color == null ? "" : color;
        }
    }

    record Config(@JsonInclude(JsonInclude.Include.NON_EMPTY) List<Option> options) {
        private static final Config EMPTY = new Config(List.of());
        Config {
            options = options == null ? List.of() : options.stream()
                    .map(option -> option == null ? new Option("", "", "") : option).toList();
        }

        static Config stored(String raw) {
            try {
                Config parsed = RequestJson.reader(Config.class).readValue(raw);
                return parsed == null ? EMPTY : parsed;
            } catch (IOException e) {
                return EMPTY;
            }
        }
    }

    static final class Failure extends RuntimeException {
        final int status;
        Failure(String message) {
            this(400, message);
        }
        Failure(int status, String message) {
            super(message);
            this.status = status;
        }
    }

    static IssuePropertyDefinition row(ResultSet rs, int index) throws SQLException {
        var archivedAt = ReadContext.timestamp(rs.getTimestamp("archived_at"));
        return new IssuePropertyDefinition(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getString("name"), rs.getString("type"), rs.getString("description"), rs.getString("icon"),
                Config.stored(rs.getString("config")), BigDecimal.valueOf(rs.getDouble("position")).stripTrailingZeros(),
                archivedAt != null, archivedAt, 0,
                ReadContext.timestamp(rs.getTimestamp("created_at")), ReadContext.timestamp(rs.getTimestamp("updated_at")));
    }

    IssuePropertyDefinition withUsage(long count) {
        return new IssuePropertyDefinition(id, workspaceId, name, type, description, icon, config, position, archived,
                archivedAt, count, createdAt, updatedAt);
    }

    static String trim(String value) {
        return value == null ? "" : SPACE.matcher(value).replaceAll("");
    }

    static String validName(String value) {
        String name = shortText("name", value);
        if (RESERVED.contains(lower(name).replace(' ', '_'))) {
            throw new Failure(quote(name) + " is reserved for a built-in issue field");
        }
        return name;
    }

    static String validType(String value) {
        String type = value == null ? "" : value;
        if (!TYPES.contains(type)) {
            throw new Failure("invalid type " + quote(type) + "; valid types: " + String.join(", ", TYPES));
        }
        return type;
    }

    static String validDescription(String value) {
        if (value != null && value.codePointCount(0, value.length()) > 500) {
            throw new Failure("description must be 500 characters or fewer");
        }
        return trim(value).replace("\0", "");
    }

    static String validIcon(String value) {
        String icon = shortText("icon", value);
        if (!icon.isEmpty() && !ICONS.contains(icon)) {
            throw new Failure("icon must be a supported icon key");
        }
        return icon;
    }

    private static String shortText(String field, String raw) {
        if (raw != null && raw.codePoints().anyMatch(Character::isISOControl)) {
            throw new Failure(field + " cannot contain tabs, newlines, or control characters");
        }
        String value = trim(raw);
        if (value.isEmpty() && !field.equals("icon")) {
            throw new Failure(field + " is required");
        }
        if (value.codePointCount(0, value.length()) > 32) {
            throw new Failure(field + " must be 32 characters or fewer");
        }
        return value;
    }

    static Config validConfig(String type, Config input) {
        List<Option> options = input == null ? List.of() : input.options();
        if (!type.equals("select") && !type.equals("multi_select")) {
            if (!options.isEmpty()) {
                throw new Failure("type " + quote(type) + " does not accept options");
            }
            return Config.EMPTY;
        }
        if (options.isEmpty()) {
            throw new Failure("select properties require at least one option");
        }
        if (options.size() > 200) {
            throw new Failure("a property cannot have more than 200 options");
        }
        var ids = new HashSet<String>();
        var names = new HashSet<String>();
        var normalized = new ArrayList<Option>();
        for (Option option : options) {
            String name = shortText("option name", option.name());
            if (!names.add(lower(name))) {
                throw new Failure("duplicate option name " + quote(name));
            }
            String color = trim(option.color());
            if (!COLOR.matcher(color).matches()) {
                throw new Failure("option " + quote(name) + ": color must be a 6-digit hex value like #3b82f6");
            }
            String id = trim(option.id());
            if (id.isEmpty()) {
                id = UUID.randomUUID().toString();
            } else if (IssueListProperties.definition(id) == null) {
                throw new Failure("option " + quote(name) + ": id must be a UUID");
            }
            if (!ids.add(id)) {
                throw new Failure("duplicate option id " + quote(id));
            }
            normalized.add(new Option(id, name, lower(color.startsWith("#") ? color : "#" + color)));
        }
        return new Config(normalized);
    }
}
