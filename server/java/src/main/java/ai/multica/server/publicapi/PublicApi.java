package ai.multica.server.publicapi;

import static ai.multica.server.publicapi.PublicRateLimiter.Route.CONTACT_SALES;
import static ai.multica.server.publicapi.PublicRateLimiter.Route.STAR_READ;
import static ai.multica.server.publicapi.PublicRateLimiter.Route.STAR_SPIN;

import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.MapperFeature;
import com.fasterxml.jackson.databind.PropertyNamingStrategies;
import com.fasterxml.jackson.databind.cfg.CoercionAction;
import com.fasterxml.jackson.databind.cfg.CoercionInputShape;
import com.fasterxml.jackson.databind.json.JsonMapper;
import com.fasterxml.jackson.databind.type.LogicalType;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import java.util.regex.Pattern;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class PublicApi {
    private static final Logger log = LoggerFactory.getLogger(PublicApi.class);
    private static final Pattern EDGE_SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    // Decode only the first JSON value, matching the Go request handlers. In particular
    // Jackson's default conversion of quoted integers and booleans is not allowed here.
    private static final JsonMapper INPUT = JsonMapper.builder()
            .propertyNamingStrategy(PropertyNamingStrategies.SNAKE_CASE)
            .enable(MapperFeature.ACCEPT_CASE_INSENSITIVE_PROPERTIES)
            .disable(MapperFeature.ALLOW_COERCION_OF_SCALARS)
            .disable(DeserializationFeature.ACCEPT_FLOAT_AS_INT, DeserializationFeature.FAIL_ON_UNKNOWN_PROPERTIES)
            .withCoercionConfig(LogicalType.Textual, config -> config
                    .setCoercion(CoercionInputShape.Integer, CoercionAction.Fail)
                    .setCoercion(CoercionInputShape.Float, CoercionAction.Fail)
                    .setCoercion(CoercionInputShape.Boolean, CoercionAction.Fail))
            .build();

    private final PublicQueries queries;
    private final PublicRateLimiter limiter;
    private final ApplicationEventPublisher events;

    PublicApi(PublicQueries queries, PublicRateLimiter limiter, ApplicationEventPublisher events) {
        this.queries = queries;
        this.limiter = limiter;
        this.events = events;
    }

    static String trim(String value) {
        return value == null ? "" : EDGE_SPACE.matcher(value).replaceAll("");
    }

    @GetMapping("/api/share-links/{code}")
    ResponseEntity<?> preview(@PathVariable String code) {
        String trimmed = trim(code);
        if (trimmed.isEmpty()) {
            return error(400, "code is required");
        }
        try {
            var result = queries.preview(trimmed);
            if (result.isPresent()) {
                return ResponseEntity.ok(result.get());
            }
        } catch (DataAccessException e) {
            // Keep the public error indistinguishable from an unavailable invitation.
            log.warn("Share preview query failed ({})", e.getClass().getSimpleName());
        }
        return error(404, "share link not found or expired");
    }

    @GetMapping("/api/site/star")
    ResponseEntity<?> readStar(HttpServletRequest request) {
        if (limiter.exceeded(request, STAR_READ)) {
            return tooManyRequests(STAR_READ);
        }
        try {
            return ResponseEntity.ok(Map.of("turns", queries.turns()));
        } catch (DataAccessException e) {
            log.warn("Star counter read failed ({})", e.getClass().getSimpleName());
            return error(500, "failed to read star");
        }
    }

    private record Spin(long turns) {}

    @PostMapping("/api/site/star/turns")
    ResponseEntity<?> spinStar(HttpServletRequest request) {
        if (limiter.exceeded(request, STAR_SPIN)) {
            return tooManyRequests(STAR_SPIN);
        }
        long turns;
        try {
            Spin spin = read(request, 1024, Spin.class);
            turns = spin == null ? 0 : spin.turns();
        } catch (IOException e) {
            return error(400, "invalid request body");
        }
        if (turns < 1 || turns > 30) {
            return error(400, "turns is out of range");
        }
        try {
            return ResponseEntity.ok(Map.of("turns", queries.addTurns(turns)));
        } catch (DataAccessException e) {
            log.warn("Star counter update failed ({})", e.getClass().getSimpleName());
            return error(500, "failed to spin star");
        }
    }

    @PostMapping("/api/contact-sales")
    ResponseEntity<?> contactSales(HttpServletRequest request) {
        if (limiter.exceeded(request, CONTACT_SALES)) {
            return tooManyRequests(CONTACT_SALES);
        }
        ContactSales form;
        try {
            ContactSales submitted = read(request, 16 * 1024, ContactSales.class);
            if (submitted == null) {
                return error(400, "first_name is required");
            }
            form = submitted.validated();
        } catch (IOException e) {
            return error(400, "invalid request body");
        } catch (IllegalArgumentException e) {
            return error(400, e.getMessage());
        }
        try {
            if (queries.recentInquiries(form.businessEmail()) >= 3) {
                return error(429, "too many recent inquiries from this email");
            }
            var inquiry = queries.createInquiry(form, ClientIp.submitterIp(request), request.getHeader("User-Agent"));
            events.publishEvent(form.submitted(inquiry.id()));
            return ResponseEntity.status(201).body(inquiry);
        } catch (DataAccessException e) {
            log.warn("Contact sales submission failed ({})", e.getClass().getSimpleName());
            return error(500, "failed to submit inquiry");
        }
    }

    private static <T> T read(HttpServletRequest request, int limit, Class<T> type) throws IOException {
        byte[] bytes = request.getInputStream().readNBytes(limit);
        return INPUT.readValue(new String(bytes, StandardCharsets.UTF_8), type);
    }

    private static ResponseEntity<?> tooManyRequests(PublicRateLimiter.Route route) {
        return ResponseEntity.status(429).header("Retry-After", route.seconds)
                .body(Map.of("error", "too many requests"));
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
