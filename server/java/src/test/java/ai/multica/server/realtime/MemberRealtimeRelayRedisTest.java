package ai.multica.server.realtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.delete;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.context.TestConfiguration;
import org.springframework.context.annotation.Bean;
import org.springframework.data.domain.Range;
import org.springframework.data.redis.connection.RedisConnectionFactory;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.serializer.StringRedisSerializer;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.support.TransactionTemplate;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=${MULTICA_TEST_REDIS_URL}",
        "MULTICA_JAVA_REALTIME_RELAY=true", "REALTIME_RELAY_MODE=sharded", "REALTIME_RELAY_SHARDS=1",
        "REALTIME_RELAY_STREAM_TTL_ENABLED=true", "REALTIME_RELAY_STREAM_TTL=15m",
        "REALTIME_RELAY_REPLAY_GRACE=5m", "REALTIME_RELAY_TRIM_HORIZON=10m", "REALTIME_RELAY_STREAM_MAXLEN=2000",
        "JWT_SECRET=local-realtime-test", "CLOUDFRONT_KEY_PAIR_ID=", "ACCESS_ALLOWED_EMAILS="})
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_REDIS_URL", matches = ".+")
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
class MemberRealtimeRelayRedisTest {
    private static final String PREFIX = "test:member-relay:" + UUID.randomUUID() + ":";
    private static final String KEY = PREFIX + "ws:relay:shard:0";
    @Autowired RedisConnectionFactory factory;
    @Autowired StringRedisTemplate writer;
    @Autowired PlatformTransactionManager manager;
    @Autowired MockMvc mvc;
    @Autowired JdbcTemplate jdbc;
    @Autowired SessionTokens sessions;
    @Autowired ObjectMapper json;
    private final UUID user = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private final UUID project = UUID.randomUUID();

    @TestConfiguration(proxyBeanMethods = false)
    static class IsolatedKeys {
        @Bean
        StringRedisTemplate stringRedisTemplate(RedisConnectionFactory factory) {
            // Keep even the sharded stream and its TTL isolated from any existing test streams.
            var template = new StringRedisTemplate(factory);
            var keys = new StringRedisSerializer() {
                @Override public byte[] serialize(String value) {
                    return super.serialize(PREFIX + value);
                }
            };
            template.setStringSerializer(keys);
            template.setKeySerializer(keys);
            return template;
        }
    }

    private JsonNode send(MockHttpServletRequestBuilder request, int expected) {
        try {
            String token = sessions.issue(user, user + "@example.test", "Test");
            var response = mvc.perform(request.header("Authorization", "Bearer " + token)
                            .header("X-Workspace-ID", workspace).contentType("application/json"))
                    .andExpect(status().is(expected)).andReturn().getResponse();
            return json.readTree(response.getContentAsByteArray());
        } catch (Exception e) {
            throw new AssertionError("Local request failed", e);
        }
    }

    private void write() {
        jdbc.update("INSERT INTO workspace(id, name, slug) VALUES (?, 'Test', ?)", workspace, "relay-" + workspace);
        jdbc.update("INSERT INTO \"user\"(id, name, email) VALUES (?, 'Test', ?)", user, user + "@example.test");
        jdbc.update("INSERT INTO member(workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, user);
        jdbc.update("INSERT INTO project(id, workspace_id, title) VALUES (?, ?, 'Project')", project, workspace);
        send(put("/api/issue-view-preferences").content("""
                {"scope_type":"my","prefs":{"grouping":"status"}}
                """), 200);
    }

    @Test
    void forwardsCommittedPrivateEventsOnceAndNeverPublishesRolledBackData() throws Exception {
        var reader = new StringRedisTemplate(factory);
        var tx = new TransactionTemplate(manager);
        assertThat(writer.getStringSerializer().serialize("ws:relay:shard:0")).isEqualTo(KEY.getBytes(StandardCharsets.UTF_8));
        assertThat(reader.hasKey(KEY)).isFalse();
        try {
            tx.executeWithoutResult(status -> {
                write();
                assertThat(reader.hasKey(KEY)).isFalse();
                status.setRollbackOnly();
            });
            assertThat(reader.hasKey(KEY)).isFalse();
            tx.executeWithoutResult(status -> {
                write();
                assertThat(reader.hasKey(KEY)).isFalse();
            });
            assertThat(reader.opsForStream().size(KEY)).isOne();
            assertThat(reader.getExpire(KEY)).isBetween(1L, 900L);
            String body = "{\"item_type\":\"project\",\"item_id\":\"" + project + "\"}";
            var pin = send(post("/api/pins").content(body), 201);
            send(post("/api/pins").content(body), 409);
            String order = "{\"items\":[{\"id\":\"" + pin.required("id").asText() + "\",\"position\":1.25}]}";
            send(put("/api/pins/reorder").content(order), 204);
            send(delete("/api/pins/project/" + project), 204);
            var rows = reader.<String, String>opsForStream().range(KEY, Range.unbounded());
            assertThat(rows).hasSize(4);
            assertThat(rows.stream().map(row -> row.getValue().get("event_id")).distinct().count()).isEqualTo(4);
            var types = List.of("issue_view_preference:changed", "pin:created", "pin:reordered", "pin:deleted");
            var payloads = List.of(json.readTree("{\"scope_type\":\"my\",\"scope_id\":\"" + user + "\"}"),
                    json.createObjectNode().set("pin", pin), json.readTree(order), json.readTree(body));
            for (int index = 0; index < rows.size(); index++) {
                var fields = rows.get(index).getValue();
                assertThat(fields).containsEntry("scope", "workspace_member")
                        .containsEntry("scope_id", workspace + ":" + user)
                        .containsEntry("workspace_id", "").containsEntry("event_type", types.get(index));
                JsonNode frame = json.readTree(fields.get("payload_json"));
                assertThat(frame.required("payload")).isEqualTo(payloads.get(index));
                assertThat(frame.required("actor_type").asText()).isEqualTo("member");
                assertThat(frame.required("actor_id").asText()).isEqualTo(user.toString());
                assertThat(frame.required("type").asText()).isEqualTo(types.get(index));
                assertThat(frame.has("event_id")).isFalse();
            }
            send(post("/api/inbox/mark-all-read"), 200);
            var accountRows = reader.<String, String>opsForStream().range(KEY, Range.unbounded());
            assertThat(accountRows).hasSize(5);
            var batch = accountRows.getLast().getValue();
            assertThat(batch).containsEntry("scope", "user").containsEntry("scope_id", user.toString())
                    .containsEntry("workspace_id", "").containsEntry("event_type", "inbox:batch-read");
            assertThat(json.readTree(batch.get("payload_json")).required("payload"))
                    .isEqualTo(json.readTree("{\"recipient_id\":\"" + user + "\",\"count\":0}"));
        } finally {
            try {
                tx.executeWithoutResult(status -> {
                    jdbc.update("DELETE FROM issue_view_preference WHERE workspace_id = ? AND user_id = ?", workspace, user);
                    jdbc.update("DELETE FROM pinned_item WHERE workspace_id = ? AND user_id = ?", workspace, user);
                    jdbc.update("DELETE FROM project WHERE id = ? AND workspace_id = ?", project, workspace);
                    jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, user);
                    jdbc.update("DELETE FROM workspace WHERE id = ?", workspace);
                    jdbc.update("DELETE FROM \"user\" WHERE id = ?", user);
                });
            } finally {
                reader.delete(KEY);
            }
        }
    }
}
