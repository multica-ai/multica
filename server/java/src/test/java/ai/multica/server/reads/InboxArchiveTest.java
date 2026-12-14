package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.springframework.mock.web.MockHttpServletRequest;

class InboxArchiveTest {
    private final ReadContext ctx = new ReadContext(new UUID(0, 2), new UUID(0, 1), "member",
            "", "", List.of(), false);

    @Test
    void cursorBindsNormalizedFiltersAndPreservesMicrosecondsAcrossPages() {
        var request = new MockHttpServletRequest();
        request.addParameter("types", "mention,comment,comment");
        request.addParameter("notification_types", "b,a");
        request.addParameter("due_dates", "today");
        request.addParameter("today", "2026-04-01");
        request.addParameter("received_after", "2026-04-01T08:00:00.123400+08:00");
        request.addParameter("unread_only", "true");
        var archive = InboxArchive.page(ctx, request);
        assertThat(archive.scope()).isEqualTo("75961d6945d62dfafd195cc27d0691798e527d5e7c825618bcbbdd0f2f5dd84f");
        Instant timestamp = Instant.parse("2026-05-10T12:00:00.123456Z");
        UUID id = UUID.randomUUID();
        request.addParameter("cursor", archive.cursor(timestamp, id));
        request.setParameter("types", "comment,mention");
        request.setParameter("limit", "10");
        var continued = InboxArchive.page(ctx, request);
        assertThat(continued.beforeTime()).isEqualTo(timestamp);
        assertThat(continued.beforeId()).isEqualTo(id);
        request.setParameter("notification_types", "a");
        assertThatThrownBy(() -> InboxArchive.page(ctx, request)).hasMessage("invalid archive cursor");
    }

    @Test
    void rejectsMalformedFiltersBeforeQueryingTheArchive() {
        var cases = Map.ofEntries(
                Map.entry("status", List.of("statuses", "a,,b", "empty filter value")),
                Map.entry("types", List.of("types", "other", "invalid types filter")),
                Map.entry("negated", List.of("negated", "creator", "invalid negated filter")),
                Map.entry("due", List.of("due_dates", "later", "invalid due_dates filter")),
                Map.entry("today", List.of("due_dates", "today", "due_dates requires today")),
                Map.entry("date", List.of("today", "2025-02-29", "invalid today")),
                Map.entry("after", List.of("received_after", "yesterday", "invalid received_after")),
                Map.entry("unread", List.of("unread_only", "True", "invalid unread_only")),
                Map.entry("limit", List.of("limit", "101", "limit must be between 1 and 100")),
                Map.entry("many", List.of("types", "a,".repeat(100) + "a", "too many filter values")),
                Map.entry("long", List.of("notification_types", "中".repeat(2800), "filter is too long")),
                Map.entry("id", List.of("group_id", "invalid", "invalid group_id")),
                Map.entry("cursor", List.of("cursor", "broken", "invalid archive cursor")));
        for (var row : cases.values()) {
            var request = new MockHttpServletRequest();
            request.addParameter(row.get(0), row.get(1));
            assertThatThrownBy(() -> InboxArchive.page(ctx, request)).hasMessage(row.get(2));
        }
    }
}
