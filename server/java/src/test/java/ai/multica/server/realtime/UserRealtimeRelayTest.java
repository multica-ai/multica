package ai.multica.server.realtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.verifyNoInteractions;

import ai.multica.server.reads.WorkspaceEvent;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.mock.env.MockEnvironment;

class UserRealtimeRelayTest {
    private static final UUID WORKSPACE = UUID.randomUUID();
    private static final UUID MEMBER = UUID.fromString("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa");
    private static final UUID ISSUE = UUID.randomUUID();
    private static final UUID ITEM = UUID.randomUUID();
    private final ObjectMapper json = new ObjectMapper();
    private final StringRedisTemplate redis = mock(StringRedisTemplate.class);
    private final MemberRealtimeRelay relay = new MemberRealtimeRelay(redis, json,
            new MockEnvironment().withProperty("REDIS_URL", "redis://localhost:1"));

    private static Stream<Arguments> userEvents() {
        var item = Map.of("item_id", ITEM);
        var group = Map.of("item_id", ITEM, "issue_id", ISSUE);
        var standalone = new HashMap<String, Object>(item);
        standalone.put("issue_id", null);
        return Stream.of(
                Arguments.of("issue_unread:changed", Map.of("workspace_id", WORKSPACE, "issue_id", ISSUE, "unread", false)),
                Arguments.of("inbox:read", item),
                Arguments.of("inbox:unread", item),
                Arguments.of("inbox:archived", group),
                Arguments.of("inbox:unarchived", standalone),
                Arguments.of("inbox:deleted", Map.of("item_id", ITEM, "count", 3)),
                Arguments.of("inbox:batch-read", Map.of("count", 0)),
                Arguments.of("inbox:batch-read", Map.of("count", 2, "issue_id", ISSUE)),
                Arguments.of("inbox:batch-archived", Map.of("count", 5)),
                Arguments.of("inbox:snoozed", Map.of("item_id", ITEM, "issue_id", ISSUE, "snoozed_until", "2031-01-01T00:00:00Z")),
                Arguments.of("inbox:unsnoozed", group));
    }

    private static WorkspaceEvent event(String type, Map<String, Object> data) {
        var payload = new HashMap<>(data);
        payload.put("recipient_id", MEMBER);
        return new WorkspaceEvent(type, WORKSPACE, "member", MEMBER, payload, MEMBER);
    }

    @ParameterizedTest
    @MethodSource("userEvents")
    void accountEventsReachOnlyTheNamedRecipientAcrossWorkspaces(String type, Map<String, Object> data) throws Exception {
        var event = event(type, data);
        var record = relay.record(event);
        // FNV-1a32("user" + NUL + member) = 1317531744.
        assertThat(record.getStream()).isEqualTo("ws:relay:shard:0");
        assertThat(record.getValue()).containsEntry("event_type", type).containsEntry("scope", "user")
                .containsEntry("scope_id", MEMBER.toString()).containsEntry("workspace_id", "");
        assertThat(json.readTree(record.getValue().get("payload_json"))).isEqualTo(json.valueToTree(Map.of(
                "type", type, "actor_type", "member", "actor_id", MEMBER, "payload", event.payload())));

        UUID other = UUID.randomUUID();
        relay.publish(new WorkspaceEvent(type, WORKSPACE, "member", MEMBER, data, MEMBER));
        relay.publish(new WorkspaceEvent(type, WORKSPACE, "member", MEMBER, event.payload(), null));
        relay.publish(new WorkspaceEvent(type, WORKSPACE, "member", other, event.payload(), other));
        relay.publish(new WorkspaceEvent(type, WORKSPACE, "agent", MEMBER, event.payload(), MEMBER));
        relay.publish(new WorkspaceEvent(type, WORKSPACE, "member", MEMBER, event.payload(), other));
        relay.publish(event(type, Map.of("item", Map.of("recipient_id", other))));
        var extra = new HashMap<>(data);
        extra.put("message", "unexpected content");
        relay.publish(event(type, extra));
        verifyNoInteractions(redis);
    }

    @Test
    void neverForwardsNestedItemsOrInvalidNotificationData() {
        for (var invalid : List.of(
                event("issue_unread:changed", Map.of("workspace_id", UUID.randomUUID(), "issue_id", ISSUE, "unread", true)),
                event("issue_unread:changed", Map.of("workspace_id", WORKSPACE, "issue_id", ISSUE, "unread", "yes")),
                event("inbox:new", Map.of("item", Map.of("recipient_id", MEMBER))),
                event("inbox:read", Map.of("item_id", "invalid")),
                event("inbox:deleted", Map.of("item_id", ITEM, "count", -1)),
                event("inbox:batch-read", Map.of("count", 1.5)),
                event("inbox:batch-archived", Map.of("count", 1, "issue_id", ISSUE)),
                event("inbox:archived", Map.of("item_id", ITEM)),
                event("inbox:unsnoozed", Map.of("item_id", ITEM, "issue_id", "invalid")),
                event("inbox:snoozed", Map.of("item_id", ITEM, "issue_id", ISSUE, "snoozed_until", "invalid")))) {
            relay.publish(invalid);
        }
        verifyNoInteractions(redis);
    }
}
