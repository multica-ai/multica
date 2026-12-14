package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.verifyNoInteractions;

import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.springframework.jdbc.core.simple.JdbcClient;

class ProjectQueryTest {
    @ParameterizedTest
    @CsvSource(delimiter = '|', textBlock = """
            status | done | invalid status "done": use one of planned, in_progress, paused, completed, cancelled
            priority | p0 | invalid priority "p0": use one of urgent, high, medium, low, none
            archived | yes | invalid archived "yes": use only
            lead | squad:123 | invalid lead "squad:123": use member:<id>, agent:<id> or none
            lead | member:no | invalid lead "member:no": "no" is not a uuid
            sort | updated | invalid sort "updated": use one of created_at, due_date, last_activity_at, name, priority, progress, start_date, status
            direction | up | invalid direction "up": use asc or desc
            limit | 0 | invalid limit "0": use 1 to 200
            limit | 201 | invalid limit "201": use 1 to 200
            offset | -1 | invalid offset: use a number of projects to skip, 0 or more
            offset | 9223372036854775808 | invalid offset: use a number of projects to skip, 0 or more
            """)
    void invalidFiltersAreRejectedBeforeAnyLookup(String key, String value, String message) {
        var jdbc = mock(JdbcClient.class);
        var ctx = new ReadContext(UUID.randomUUID(), UUID.randomUUID(), "member", "", "", List.of(), false);
        var response = new ProjectReads(jdbc).list(ctx, Map.of(key, List.of(value)));
        assertThat(response.getStatusCode().value()).isEqualTo(400);
        assertThat(response.getBody()).isEqualTo(Map.of("error", message));
        verifyNoInteractions(jdbc);
    }
}
