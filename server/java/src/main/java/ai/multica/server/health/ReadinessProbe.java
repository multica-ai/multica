package ai.multica.server.health;

import java.io.IOException;
import java.sql.Connection;
import java.sql.SQLException;
import java.sql.SQLTimeoutException;
import java.util.Arrays;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.locks.ReentrantLock;
import java.util.function.LongSupplier;
import javax.sql.DataSource;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.core.io.Resource;
import org.springframework.core.io.support.ResourcePatternResolver;
import org.springframework.stereotype.Component;

@Component
class ReadinessProbe {
    private static final Logger LOG = LoggerFactory.getLogger(ReadinessProbe.class);
    private static final String SUFFIX = ".up.sql";
    private static final String COUNT_APPLIED = "SELECT COUNT(*) FROM schema_migrations WHERE version = ANY(?)";
    private static final long CACHE_TTL = TimeUnit.SECONDS.toNanos(3);
    private static final long PROBE_TIMEOUT = TimeUnit.SECONDS.toNanos(2);

    record Checks(String db, String migrations) {
        boolean ready() {
            return db.equals("ok") && migrations.equals("ok");
        }
    }

    private final DataSource dataSource;
    private final String[] requiredVersions;
    private final LongSupplier nanoTime;
    private final ReentrantLock refresh = new ReentrantLock();
    private Checks cached;
    private long expiresAt;

    @Autowired
    ReadinessProbe(DataSource dataSource, ResourcePatternResolver resources) {
        this(dataSource, resources, System::nanoTime);
    }

    ReadinessProbe(DataSource dataSource, ResourcePatternResolver resources, LongSupplier nanoTime) {
        this.dataSource = dataSource;
        this.requiredVersions = requiredVersions(resources);
        this.nanoTime = nanoTime;
    }

    private static String[] requiredVersions(ResourcePatternResolver resources) {
        try {
            return Arrays.stream(resources.getResources("classpath*:migrations/*.up.sql"))
                    .map(Resource::getFilename)
                    .map(name -> name.substring(0, name.length() - SUFFIX.length()))
                    .sorted()
                    .toArray(String[]::new);
        } catch (IOException e) {
            LOG.warn("Cannot read the migration list for readiness", e);
            return new String[0];
        }
    }

    Checks check() {
        refresh.lock();
        try {
            long now = nanoTime.getAsLong();
            if (cached == null || now - expiresAt >= 0) {
                cached = compute(now + PROBE_TIMEOUT);
                expiresAt = now + CACHE_TTL;
            }
            return cached;
        } finally {
            refresh.unlock();
        }
    }

    private Checks compute(long deadline) {
        try (var connection = dataSource.getConnection()) {
            limitNetworkTime(connection, deadline);
            if (!connection.isValid(2)) {
                return new Checks("error", "unknown");
            }
            if (requiredVersions.length == 0) {
                return new Checks("ok", "error");
            }
            try {
                limitNetworkTime(connection, deadline);
                return new Checks("ok", allApplied(connection) ? "ok" : "out_of_date");
            } catch (SQLException e) {
                return new Checks("ok", "error");
            }
        } catch (SQLException e) {
            return new Checks("error", "unknown");
        }
    }

    private void limitNetworkTime(Connection connection, long deadline) throws SQLException {
        long millis = TimeUnit.NANOSECONDS.toMillis(deadline - nanoTime.getAsLong());
        if (millis <= 0) {
            throw new SQLTimeoutException("Readiness deadline exceeded");
        }
        connection.setNetworkTimeout(Runnable::run, (int) millis);
    }

    // The primary key is the entire migration name. A newer version can coexist with a missing older one.
    private boolean allApplied(Connection connection) throws SQLException {
        try (var query = connection.prepareStatement(COUNT_APPLIED)) {
            var versions = connection.createArrayOf("text", requiredVersions);
            try {
                query.setArray(1, versions);
                try (var rows = query.executeQuery()) {
                    if (!rows.next()) {
                        throw new SQLException("Missing migration count");
                    }
                    return rows.getLong(1) >= requiredVersions.length;
                }
            } finally {
                versions.free();
            }
        }
    }
}
