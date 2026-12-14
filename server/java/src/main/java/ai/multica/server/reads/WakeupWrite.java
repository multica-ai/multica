package ai.multica.server.reads;

import java.util.UUID;
import org.springframework.jdbc.core.simple.JdbcClient;

/** Bind the authenticated writer for PostgreSQL wakeup triggers within the current transaction. */
final class WakeupWrite {
    private WakeupWrite() {}

    static void bind(JdbcClient jdbc, String type, UUID actorId, UUID taskId) {
        jdbc.sql("""
                SELECT set_config('multica.actor_type', ?, true), set_config('multica.actor_id', ?, true),
                       set_config('multica.source_task_id', ?, true)
                """).params(type, actorId.toString(), taskId == null ? "" : taskId.toString())
                .query((rs, i) -> true).single();
    }
}
