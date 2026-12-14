package ai.multica.server.reads;

import java.sql.Timestamp;
import java.time.ZoneId;
import java.time.format.DateTimeFormatter;
import java.util.List;
import java.util.UUID;

record ReadContext(UUID userId, UUID workspaceId, String role, String id, String resourceType,
                   List<UUID> hiddenProjectIds, boolean includeGuests) {
    private static final DateTimeFormatter RFC3339 =
            DateTimeFormatter.ofPattern("uuuu-MM-dd'T'HH:mm:ssXXX").withZone(ZoneId.systemDefault());

    static String timestamp(Timestamp value) {
        return value == null ? null : RFC3339.format(value.toInstant());
    }

    static UUID parseId(String value) {
        if (value == null) {
            return null;
        }
        if (value.length() == 32) {
            value = value.substring(0, 8) + "-" + value.substring(8, 12) + "-" + value.substring(12, 16)
                    + "-" + value.substring(16, 20) + "-" + value.substring(20);
        }
        if (value.length() != 36) {
            return null;
        }
        try {
            UUID id = UUID.fromString(value);
            return id.toString().equalsIgnoreCase(value) ? id : null;
        } catch (IllegalArgumentException e) {
            return null;
        }
    }
}
