package ai.multica.server.realtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatCode;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.times;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.verifyNoInteractions;
import static org.mockito.Mockito.when;

import ai.multica.server.reads.WorkspaceEvent;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentMatchers;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import org.springframework.data.redis.RedisConnectionFailureException;
import org.springframework.data.redis.connection.RedisConnection;
import org.springframework.data.redis.connection.RedisKeyCommands;
import org.springframework.data.redis.connection.RedisStreamCommands;
import org.springframework.data.redis.connection.RedisStreamCommands.XAddOptions;
import org.springframework.data.redis.connection.stream.ByteRecord;
import org.springframework.data.redis.connection.stream.RecordId;
import org.springframework.data.redis.core.RedisCallback;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.serializer.StringRedisSerializer;
import org.springframework.mock.env.MockEnvironment;

class MemberRealtimeRelayTest {
    private static final UUID WORKSPACE = UUID.fromString("a1111111-1111-4111-8111-111111111111");
    private static final UUID MEMBER = UUID.fromString("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa");
    private static final String TYPE = "issue_view_preference:changed";
    private static final String ENABLED = "MULTICA_JAVA_REALTIME_RELAY=true";
    private static final Map<String, Object> PREF = Map.of("scope_type", "my", "scope_id", MEMBER);
    private final MockEnvironment env = new MockEnvironment().withProperty("REDIS_URL", "redis://localhost:1");
    private final StringRedisTemplate redis = mock(StringRedisTemplate.class);
    private final ObjectMapper json = new ObjectMapper();
    private final ApplicationContextRunner context = new ApplicationContextRunner()
            .withInitializer(ctx -> ctx.getEnvironment().getPropertySources().remove("systemEnvironment"))
            .withBean(StringRedisTemplate.class, () -> redis)
            .withBean(ObjectMapper.class, () -> json)
            .withUserConfiguration(MemberRealtimeRelay.class);

    private static WorkspaceEvent event(String type, Map<String, Object> data) {
        return new WorkspaceEvent(type, WORKSPACE, "member", MEMBER, data, MEMBER);
    }

    @Test
    void optInRequiresRedisAndOnlyAcceptsShardedMode() {
        context.run(app -> assertThat(app).doesNotHaveBean(MemberRealtimeRelay.class));
        context.withPropertyValues("MULTICA_JAVA_REALTIME_RELAY=false", "REDIS_URL=")
                .run(app -> assertThat(app).doesNotHaveBean(MemberRealtimeRelay.class));
        context.withPropertyValues(ENABLED, "REDIS_URL=").run(app -> {
            assertThat(app).hasFailed();
            assertThat(app.getStartupFailure()).hasRootCauseMessage("MULTICA_JAVA_REALTIME_RELAY requires REDIS_URL");
        });
        for (String mode : List.of("legacy", "dual", "unexpected")) {
            context.withPropertyValues(ENABLED, "REDIS_URL=redis://localhost:1", "REALTIME_RELAY_MODE=" + mode)
                    .run(app -> {
                        assertThat(app).hasFailed();
                        assertThat(app.getStartupFailure()).hasRootCauseMessage(
                                "MULTICA_JAVA_REALTIME_RELAY requires REALTIME_RELAY_MODE=sharded");
                    });
        }
        context.withPropertyValues(ENABLED, "REDIS_URL=redis://localhost:1", "REALTIME_RELAY_MODE=")
                .run(app -> assertThat(app).hasSingleBean(MemberRealtimeRelay.class));
        verify(redis, never()).execute(ArgumentMatchers.<RedisCallback<Void>>any());
    }

    @Test
    void memberScopeUsesUnsignedFnv1aAndGoFrameFields() throws Exception {
        var relay = new MemberRealtimeRelay(redis, json, env);
        var event = event(TYPE, PREF);
        var record = relay.record(event);
        // FNV-1a32(workspace_member + NUL + workspace + ":" + member) = 2166372327.
        assertThat(record.getStream()).isEqualTo("ws:relay:shard:7");
        env.setProperty("REALTIME_RELAY_SHARDS", "7");
        assertThat(new MemberRealtimeRelay(redis, json, env).record(event).getStream()).isEqualTo("ws:relay:shard:0");
        var fields = record.getValue();
        assertThat(fields).containsOnlyKeys("event_id", "event_type", "scope", "scope_id", "workspace_id",
                "actor_id", "created_at", "node_id", "payload_json")
                .containsEntry("scope", "workspace_member").containsEntry("scope_id", WORKSPACE + ":" + MEMBER)
                .containsEntry("workspace_id", "").containsEntry("actor_id", MEMBER.toString()).containsEntry("event_type", TYPE);
        assertThat(Instant.parse(fields.get("created_at"))).isNotNull();
        for (String key : List.of("event_id", "node_id")) {
            assertThat(fields.get(key)).matches("[0-7][0-9A-HJKMNP-TV-Z]{25}");
        }
        var next = relay.record(event).getValue();
        assertThat(next.get("node_id")).isEqualTo(fields.get("node_id"));
        assertThat(next.get("event_id")).isNotEqualTo(fields.get("event_id"));
        assertThat(json.readTree(fields.get("payload_json"))).isEqualTo(json.valueToTree(Map.of(
                "type", TYPE, "actor_id", MEMBER, "actor_type", "member", "payload", PREF)));
    }

    @Test
    void otherEventsAndInvalidOrConflictingRecipientsNeverReachRedis() {
        var relay = new MemberRealtimeRelay(redis, json, env);
        UUID other = UUID.randomUUID();
        var pin = Map.<String, Object>of("id", UUID.randomUUID(), "workspace_id", WORKSPACE, "user_id", other,
                "item_type", "issue", "item_id", UUID.randomUUID(), "position", 2, "created_at", Instant.now().toString());
        for (WorkspaceEvent rejected : List.of(
                new WorkspaceEvent(TYPE, null, "member", MEMBER, PREF, MEMBER),
                new WorkspaceEvent(TYPE, WORKSPACE, "member", MEMBER, PREF, null),
                new WorkspaceEvent(TYPE, WORKSPACE, "member", other, PREF, MEMBER),
                new WorkspaceEvent(TYPE, WORKSPACE, "agent", MEMBER, PREF, MEMBER),
                event(TYPE, Map.of("scope_type", "my", "scope_id", other)),
                event(TYPE, Map.of("scope_type", "workspace", "scope_id", MEMBER)),
                event(TYPE, Map.of("scope_type", "my", "scope_id", MEMBER, "prefs", Map.of())),
                event("pin:created", Map.of("pin", pin)),
                event("pin:deleted", Map.of("item_id", "bad", "item_type", "issue")),
                event("pin:reordered", Map.of("items", List.of(Map.of("position", 2)))),
                event("inbox:read", PREF), event("issue_unread:changed", PREF),
                event("issue_view:changed", PREF), event("pin:unknown", PREF),
                event("project_resource:created", PREF), event("invitation:revoked", PREF))) {
            relay.publish(rejected);
        }
        verifyNoInteractions(redis);
    }

    @Test
    void redisFailureCannotTurnACommittedMutationIntoAnHttpFailure() {
        when(redis.getStringSerializer()).thenReturn(StringRedisSerializer.UTF_8);
        when(redis.execute(ArgumentMatchers.<RedisCallback<Void>>any()))
                .thenThrow(new RedisConnectionFailureException("unavailable"));
        var relay = new MemberRealtimeRelay(redis, json, env);
        assertThatCode(() -> relay.publish(event(TYPE, PREF))).doesNotThrowAnyException();
        verify(redis).execute(ArgumentMatchers.<RedisCallback<Void>>any());
    }

    @Test
    void failedExpiryIsRetriedOnNextWriteWithoutDuplicatingTheEvent() {
        env.setProperty("REALTIME_RELAY_STREAM_TTL_ENABLED", "true");
        env.setProperty("REALTIME_RELAY_TTL_REFRESH_INTERVAL", "5m");
        env.setProperty("REALTIME_RELAY_STREAM_MAXLEN", "41");
        var connection = mock(RedisConnection.class);
        var streams = mock(RedisStreamCommands.class);
        var keys = mock(RedisKeyCommands.class);
        when(connection.streamCommands()).thenReturn(streams);
        when(connection.keyCommands()).thenReturn(keys);
        when(redis.getStringSerializer()).thenReturn(StringRedisSerializer.UTF_8);
        when(redis.execute(ArgumentMatchers.<RedisCallback<Void>>any()))
                .thenAnswer(call -> call.<RedisCallback<Void>>getArgument(0).doInRedis(connection));
        var trim = XAddOptions.maxlen(41).approximateTrimming(true);
        when(streams.xAdd(any(ByteRecord.class), eq(trim))).thenReturn(RecordId.of("1-0"));
        byte[] key = "ws:relay:shard:7".getBytes(StandardCharsets.UTF_8);
        when(keys.pExpire(key, 900_000L)).thenThrow(new RedisConnectionFailureException("unavailable")).thenReturn(true);

        var relay = new MemberRealtimeRelay(redis, json, env);
        relay.publish(event(TYPE, PREF));
        relay.publish(event(TYPE, PREF));
        relay.publish(event(TYPE, PREF));
        verify(streams, times(3)).xAdd(any(ByteRecord.class), eq(trim));
        verify(keys, times(2)).pExpire(key, 900_000L);
    }

    @Test
    void streamRetentionUsesGoDefaultsAndNormalizesUnsafeExpiry() {
        var defaults = RelaySettings.from(env);
        assertThat(defaults.maxLen()).isEqualTo(2000);
        assertThat(defaults.ttlMillis()).isZero();
        env.setProperty("REALTIME_RELAY_STREAM_TTL_ENABLED", "true");
        assertThat(RelaySettings.from(env).ttlMillis()).isEqualTo(900_000);
        env.setProperty("REALTIME_RELAY_REPLAY_GRACE", "1m30s");
        env.setProperty("REALTIME_RELAY_TRIM_HORIZON", "15s");
        env.setProperty("REALTIME_RELAY_STREAM_TTL", "30s");
        env.setProperty("REALTIME_RELAY_STREAM_MAXLEN", "41");
        env.setProperty("REALTIME_RELAY_TTL_REFRESH_INTERVAL", "2.5s");
        var adjusted = RelaySettings.from(env);
        assertThat(adjusted.maxLen()).isEqualTo(41);
        assertThat(adjusted.ttlMillis()).isEqualTo(270_000);
        assertThat(adjusted.refreshNanos()).isEqualTo(2_500_000_000L);
    }
}
