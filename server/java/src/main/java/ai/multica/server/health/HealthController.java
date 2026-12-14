package ai.multica.server.health;

import ai.multica.server.auth.NoSessionRequired;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonProperty;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@NoSessionRequired
class HealthController {
    private final ReadinessProbe probe;
    private final Liveness liveness;

    HealthController(ReadinessProbe probe, @Value("${multica.commit:unknown}") String commit) {
        this.probe = probe;
        this.liveness = new Liveness("ok", ProcessHandle.current().pid(), commit,
                Instant.now().truncatedTo(ChronoUnit.SECONDS).toString());
    }

    @GetMapping("/health")
    Liveness live() {
        return liveness;
    }

    @GetMapping({"/readyz", "/healthz"})
    ResponseEntity<Readiness> ready() {
        var checks = probe.check();
        if (checks.ready()) {
            return ResponseEntity.ok(new Readiness("ok", checks));
        }
        return ResponseEntity.status(HttpStatus.SERVICE_UNAVAILABLE).body(new Readiness("not_ready", checks));
    }

    @JsonInclude(JsonInclude.Include.NON_EMPTY)
    record Liveness(String status, long pid, String commit, @JsonProperty("started_at") String startedAt) {}

    record Readiness(String status, ReadinessProbe.Checks checks) {}
}
