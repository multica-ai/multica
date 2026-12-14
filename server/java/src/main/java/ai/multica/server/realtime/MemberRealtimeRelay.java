package ai.multica.server.realtime;

import static java.nio.charset.StandardCharsets.UTF_8;

import ai.multica.server.reads.WorkspaceEvent;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.security.SecureRandom;
import java.time.Instant;
import java.time.format.DateTimeParseException;
import java.util.HashMap;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;
import org.springframework.context.event.EventListener;
import org.springframework.core.env.Environment;
import org.springframework.data.redis.connection.RedisConnection;
import org.springframework.data.redis.connection.RedisStreamCommands.XAddOptions;
import org.springframework.data.redis.connection.stream.MapRecord;
import org.springframework.data.redis.core.RedisCallback;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.serializer.StringRedisSerializer;
import org.springframework.stereotype.Component;

/** Routes only self-directed events with an explicit workspace-member or account scope. */
@Component
@ConditionalOnProperty(name = "MULTICA_JAVA_REALTIME_RELAY", havingValue = "true")
class MemberRealtimeRelay {
    private static final Logger LOG = LoggerFactory.getLogger(MemberRealtimeRelay.class);
    private static final Set<String> MEMBER_TYPES = Set.of(
            "issue_view_preference:changed", "pin:created", "pin:deleted", "pin:reordered");
    private static final Set<String> USER_TYPES = Set.of(
            "issue_unread:changed", "inbox:read", "inbox:unread", "inbox:archived", "inbox:unarchived",
            "inbox:deleted", "inbox:batch-read", "inbox:batch-archived", "inbox:snoozed", "inbox:unsnoozed");
    private static final Set<String> PIN_TYPES = Set.of("project", "issue", "view");
    private static final Pattern ID = Pattern.compile("(?i)(?:[0-9a-f]{32}|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})");
    private static final String BASE32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
    private static final SecureRandom RANDOM = new SecureRandom();
    private final String node = ulid(Instant.now());
    private final StringRedisTemplate redis;
    private final ObjectMapper json;
    private final RelaySettings settings;
    private final Map<String, Long> lastRefresh = new HashMap<>();

    MemberRealtimeRelay(StringRedisTemplate redis, ObjectMapper json, Environment env) {
        this.redis = redis;
        this.json = json;
        this.settings = RelaySettings.from(env);
    }

    // WorkspaceEvent.publish already waits for commit. An additional transactional listener
    // would lose events published without an active transaction or inside afterCommit.
    @EventListener
    void publish(WorkspaceEvent event) {
        if (event.type() == null || !(MEMBER_TYPES.contains(event.type()) || USER_TYPES.contains(event.type()))) {
            return;
        }
        try {
            var record = record(event);
            if (record == null) {
                LOG.warn("Ignoring invalid private realtime event of type {}", event.type());
                return;
            }
            var bytes = record.serialize(redis.getStringSerializer(), StringRedisSerializer.UTF_8, StringRedisSerializer.UTF_8);
            var options = XAddOptions.maxlen(settings.maxLen()).approximateTrimming(true);
            redis.execute((RedisCallback<Void>) connection -> {
                if (connection.streamCommands().xAdd(bytes, options) == null) {
                    throw new IllegalStateException("Missing stream record ID");
                }
                if (settings.ttlMillis() > 0) {
                    refresh(connection, record.getRequiredStream(), bytes.getRequiredStream());
                }
                return null;
            });
        } catch (RuntimeException | JsonProcessingException e) {
            // A Redis write can have succeeded even if its reply was lost. Never repeat it or
            // fail the already committed HTTP mutation. Do not log payloads or connection strings.
            LOG.warn("Realtime relay write failed for {}", event.type());
        }
    }

    private void refresh(RedisConnection connection, String key, byte[] rawKey) {
        long now = System.nanoTime();
        synchronized (lastRefresh) {
            Long last = lastRefresh.get(key);
            if (last != null && now - last < settings.refreshNanos()) {
                return;
            }
            lastRefresh.put(key, now);
        }
        try {
            if (Boolean.TRUE.equals(connection.keyCommands().pExpire(rawKey, settings.ttlMillis()))) {
                return;
            }
        } catch (RuntimeException ignored) {
            // XADD already succeeded. Only retry the expiry on the next write.
        }
        synchronized (lastRefresh) {
            lastRefresh.remove(key, now);
        }
        LOG.warn("Could not refresh realtime stream expiry");
    }

    MapRecord<String, String, String> record(WorkspaceEvent event) throws JsonProcessingException {
        UUID user = event.memberPrivateUserId();
        if (user == null || event.workspaceId() == null || !user.equals(event.actorId()) || !"member".equals(event.actorType())) {
            return null;
        }
        JsonNode payload = json.valueToTree(event.payload());
        if (!payload.isObject()) {
            return null;
        }
        String scope;
        String scopeId;
        if (MEMBER_TYPES.contains(event.type()) && validMember(event.type(), event.workspaceId(), user, payload)) {
            scope = "workspace_member";
            scopeId = event.workspaceId() + ":" + user;
        } else if (USER_TYPES.contains(event.type()) && user.toString().equals(payload.path("recipient_id").asText())
                && validUser(event.type(), event.workspaceId(), payload)) {
            scope = "user";
            scopeId = user.toString();
        } else {
            return null;
        }
        String frame = json.writeValueAsString(Map.of("type", event.type(), "payload", payload,
                "actor_type", event.actorType(), "actor_id", user));
        Instant now = Instant.now();
        // workspace_id in the Go envelope excludes a workspace on user sends. The member's
        // workspace belongs solely in scope_id. Go injects event_id into the WebSocket frame.
        return MapRecord.create(stream(scope, scopeId), Map.of("event_id", ulid(now), "event_type", event.type(),
                "scope", scope, "scope_id", scopeId, "workspace_id", "", "actor_id", user.toString(),
                "created_at", now.toString(), "node_id", node, "payload_json", frame));
    }

    // The Go inbox writer may also send nested notification content to another user. Only
    // relay the top-level invalidations produced by InboxWrites and IssueSubscriptionController.
    private static boolean validUser(String type, UUID workspace, JsonNode data) {
        return switch (type) {
            case "issue_unread:changed" -> data.size() == 4 && id(data, "issue_id") && data.path("unread").isBoolean()
                    && workspace.toString().equals(data.path("workspace_id").asText());
            case "inbox:read", "inbox:unread" -> data.size() == 2 && id(data, "item_id");
            case "inbox:archived", "inbox:unarchived" -> data.size() == 3 && id(data, "item_id")
                    && (data.path("issue_id").isNull() || id(data, "issue_id"));
            case "inbox:deleted" -> data.size() == 3 && id(data, "item_id") && count(data);
            case "inbox:batch-read" -> count(data) && (data.size() == 2 || data.size() == 3 && id(data, "issue_id"));
            case "inbox:batch-archived" -> data.size() == 2 && count(data);
            case "inbox:snoozed" -> data.size() == 4 && id(data, "item_id") && id(data, "issue_id")
                    && utcTime(data.path("snoozed_until").asText());
            case "inbox:unsnoozed" -> data.size() == 3 && id(data, "item_id") && id(data, "issue_id");
            default -> false;
        };
    }

    private static boolean count(JsonNode data) {
        var count = data.path("count");
        return count.isIntegralNumber() && count.canConvertToLong() && count.longValue() >= 0;
    }

    private static boolean utcTime(String value) {
        try {
            return Instant.parse(value).toString().equals(value);
        } catch (DateTimeParseException e) {
            return false;
        }
    }

    private static boolean validMember(String type, UUID workspace, UUID user, JsonNode data) {
        return switch (type) {
            case "issue_view_preference:changed" -> data.size() == 2 && switch (data.path("scope_type").asText()) {
                case "workspace" -> workspace.toString().equals(data.path("scope_id").asText());
                case "my", "sidebar", "sidebar_projects", "projects_page" -> user.toString().equals(data.path("scope_id").asText());
                case "project" -> id(data, "scope_id");
                default -> false;
            };
            case "pin:created" -> {
                JsonNode pin = data.path("pin");
                yield data.size() == 1 && pin.size() == 7 && id(pin, "id") && target(pin)
                        && user.toString().equals(pin.path("user_id").asText())
                        && workspace.toString().equals(pin.path("workspace_id").asText())
                        && pin.path("position").isNumber() && pin.path("created_at").isTextual();
            }
            case "pin:deleted" -> data.size() == 2 && target(data);
            case "pin:reordered" -> data.size() == 1 && validOrder(data.path("items"));
            default -> false;
        };
    }

    private static boolean target(JsonNode data) {
        return PIN_TYPES.contains(data.path("item_type").asText()) && id(data, "item_id");
    }

    private static boolean id(JsonNode data, String field) {
        return data.path(field).isTextual() && ID.matcher(data.get(field).textValue()).matches();
    }

    private static boolean validOrder(JsonNode items) {
        if (!items.isArray()) {
            return false;
        }
        for (var item : items) {
            if (item.size() != 2 || !id(item, "id") || !item.path("position").isNumber()) {
                return false;
            }
        }
        return true;
    }

    private String stream(String scope, String scopeId) {
        // FNV-1a over the same NUL-delimited bytes as ShardedStreamRelay.shardFor.
        int hash = 0x811c9dc5;
        for (byte b : (scope + '\0' + scopeId).getBytes(UTF_8)) {
            hash = (hash ^ Byte.toUnsignedInt(b)) * 0x01000193;
        }
        return "ws:relay:shard:" + Integer.remainderUnsigned(hash, settings.shards());
    }

    private static String ulid(Instant now) {
        char[] result = new char[26];
        long millis = now.toEpochMilli();
        for (int i = 9; i >= 0; i--, millis >>>= 5) {
            result[i] = BASE32.charAt((int) (millis & 31));
        }
        byte[] random = new byte[16];
        RANDOM.nextBytes(random);
        for (int i = 0; i < random.length; i++) {
            result[10 + i] = BASE32.charAt(random[i] & 31);
        }
        return new String(result);
    }
}
