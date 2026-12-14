package ai.multica.server.reads;

import java.sql.SQLException;
import java.util.Map;
import java.util.concurrent.Semaphore;
import java.util.concurrent.TimeUnit;
import java.util.function.Supplier;
import org.springframework.core.env.Environment;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.QueryTimeoutException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Component;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;

@Component
class InboxReadGuard {
    private final Semaphore active;
    private final Semaphore queue = new Semaphore(20);
    private final int statementMs;
    private final int requestMs;
    private final TransactionTemplate transaction;
    private final JdbcTemplate jdbc;

    InboxReadGuard(Environment env, PlatformTransactionManager manager, JdbcTemplate jdbc) {
        active = new Semaphore(setting(env, "INBOX_READ_CONCURRENCY", 2, 1, 20));
        statementMs = setting(env, "INBOX_READ_STATEMENT_TIMEOUT_MS", 3000, 1, 60000);
        int budget = setting(env, "INBOX_READ_TIMEOUT_MS", 5000, 1000, 120000);
        requestMs = budget < statementMs + 1000 ? statementMs + 2000 : budget;
        transaction = new TransactionTemplate(manager);
        transaction.setReadOnly(true);
        transaction.setTimeout((requestMs + 999) / 1000);
        this.jdbc = jdbc;
    }

    ResponseEntity<?> read(long start, String message, Supplier<ResponseEntity<?>> query) {
        try {
            if (!acquire()) {
                return busy();
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return ResponseEntity.status(499).build();
        }
        try {
            return transaction.execute(status -> {
                if (TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start) > requestMs - statementMs - 750) {
                    return busy();
                }
                jdbc.queryForObject("SELECT set_config('statement_timeout', ?, true)",
                        String.class, statementMs + "ms");
                return query.get();
            });
        } catch (DataAccessException | TransactionException e) {
            if (e instanceof QueryTimeoutException
                    || e.getMostSpecificCause() instanceof SQLException sql && "57014".equals(sql.getSQLState())) {
                return busy();
            }
            return ResponseEntity.internalServerError().body(Map.of("error", message));
        } finally {
            active.release();
        }
    }

    private boolean acquire() throws InterruptedException {
        if (active.tryAcquire()) {
            return true;
        }
        if (!queue.tryAcquire()) {
            return false;
        }
        try {
            return active.tryAcquire(200, TimeUnit.MILLISECONDS);
        } finally {
            queue.release();
        }
    }

    private static ResponseEntity<?> busy() {
        return ResponseEntity.status(503).header("Retry-After", "1")
                .body(Map.of("error", "inbox is temporarily busy; retry shortly"));
    }

    private static int setting(Environment env, String key, int fallback, int min, int max) {
        try {
            int value = Integer.parseInt(env.getProperty(key, "").strip());
            return value < min || value > max ? fallback : value;
        } catch (NumberFormatException e) {
            return fallback;
        }
    }
}
