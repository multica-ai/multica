package ai.multica.server.publicapi;

import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.verifyNoInteractions;
import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import java.util.Optional;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessResourceFailureException;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;

class PublicApiTest {
    private final PublicQueries queries = mock(PublicQueries.class);
    private final PublicRateLimiter limiter = mock(PublicRateLimiter.class);
    private final ApplicationEventPublisher events = mock(ApplicationEventPublisher.class);
    private final MockMvc mvc = MockMvcBuilders.standaloneSetup(
            new PublicApi(queries, limiter, events)).build();

    @Test
    void shareCodeIsTrimmedAndBlankIsRejectedBeforeLookup() throws Exception {
        mvc.perform(get("/api/share-links/{code}", " \u00a0"))
                .andExpect(status().isBadRequest())
                .andExpect(content().json("{\"error\":\"code is required\"}", true));
        verifyNoInteractions(queries);
        when(queries.preview("AbC")).thenReturn(Optional.of(
                new PublicQueries.SharePreview("Demo", "demo", "Alice", "member")));
        mvc.perform(get("/api/share-links/{code}", "\u3000AbC "))
                .andExpect(status().isOk());
    }

    @Test
    void shareLookupFailureHasTheSamePublicResponseAsAnUnknownCode() throws Exception {
        when(queries.preview("expired")).thenReturn(Optional.empty());
        when(queries.preview("failed")).thenThrow(new DataAccessResourceFailureException("unavailable"));
        for (String code : new String[]{"expired", "failed"}) {
            mvc.perform(get("/api/share-links/{code}", code))
                    .andExpect(status().isNotFound())
                    .andExpect(content().json("{\"error\":\"share link not found or expired\"}", true));
        }
    }

    @ParameterizedTest
    @ValueSource(strings = {"0", "-1", "31", "null"})
    void outOfRangeTurnsDoNotChangeCounter(String turns) throws Exception {
        mvc.perform(post("/api/site/star/turns").content("{\"turns\":" + turns + "}"))
                .andExpect(status().isBadRequest())
                .andExpect(content().json("{\"error\":\"turns is out of range\"}", true));
        verifyNoInteractions(queries);
    }

    @ParameterizedTest
    @ValueSource(strings = {"not json", "", "[]", "{\"turns\":true}", "{\"turns\":\"1\"}",
            "{\"turns\":1.0}", "{\"turns\":9223372036854775808}"})
    void malformedOrNonIntegerTurnsAreNotCoerced(String body) throws Exception {
        mvc.perform(post("/api/site/star/turns").content(body))
                .andExpect(status().isBadRequest())
                .andExpect(content().json("{\"error\":\"invalid request body\"}", true));
        verifyNoInteractions(queries);
    }

    @Test
    void spinOnlyReadsTheFirstJsonValueWithinOneKiB() throws Exception {
        when(queries.addTurns(30)).thenReturn(31L);
        mvc.perform(post("/api/site/star/turns").content(" ".repeat(1024) + "{\"turns\":1}"))
                .andExpect(status().isBadRequest())
                .andExpect(content().json("{\"error\":\"invalid request body\"}", true));
        verifyNoInteractions(queries);
        mvc.perform(post("/api/site/star/turns").content("{\"Turns\":30,\"ignored\":true} {}"))
                .andExpect(status().isOk())
                .andExpect(content().json("{\"turns\":31}", true));
    }

    @Test
    void starReadAndWriteFailuresHaveSeparateErrors() throws Exception {
        when(queries.turns()).thenThrow(new DataAccessResourceFailureException("unavailable"));
        when(queries.addTurns(1)).thenThrow(new DataAccessResourceFailureException("unavailable"));
        mvc.perform(get("/api/site/star"))
                .andExpect(status().isInternalServerError())
                .andExpect(content().json("{\"error\":\"failed to read star\"}", true));
        mvc.perform(post("/api/site/star/turns").content("{\"turns\":1}"))
                .andExpect(status().isInternalServerError())
                .andExpect(content().json("{\"error\":\"failed to spin star\"}", true));
    }

    @Test
    void throttlingPrecedesBodyParsingAndDatabaseAccess() throws Exception {
        when(limiter.exceeded(any(), any())).thenReturn(true);
        for (var request : List.of(get("/api/site/star"), post("/api/site/star/turns"))) {
            mvc.perform(request)
                    .andExpect(status().isTooManyRequests())
                    .andExpect(header().string("Retry-After", "60"))
                    .andExpect(content().json("{\"error\":\"too many requests\"}", true));
        }
        mvc.perform(post("/api/contact-sales"))
                .andExpect(status().isTooManyRequests())
                .andExpect(header().string("Retry-After", "3600"));
        verifyNoInteractions(queries);
    }

    static Stream<Arguments> invalidInquiries() {
        return Stream.of(
                Arguments.of("first_name", "\u00a0 ", "first_name is required"),
                Arguments.of("last_name", "文".repeat(27), "last_name is too long"),
                Arguments.of("company_name", "a".repeat(201), "company_name is too long"),
                Arguments.of("business_email", "Ada <ADA@GMAIL.COM>", "please use a business email address"),
                Arguments.of("business_email", "ada@yahoo.co.uk", "please use a business email address"),
                Arguments.of("business_email", "ada@", "business_email is invalid"),
                Arguments.of("business_email", "not-an-address", "business_email is invalid"),
                Arguments.of("business_email", "a@x.example,b@y.example", "business_email is invalid"),
                Arguments.of("business_email", "a".repeat(255) + "@x.example", "business_email is too long"),
                Arguments.of("company_size", "300", "company_size is invalid"),
                Arguments.of("country_region", "", "country_region is required"),
                Arguments.of("country_region", "a".repeat(81), "country_region is too long"),
                Arguments.of("use_case", "unrecognized", "use_case is invalid"),
                Arguments.of("goals", "a".repeat(2001), "goals is too long"));
    }

    @ParameterizedTest
    @MethodSource("invalidInquiries")
    void contactSalesValidatesBeforeDatabaseAccess(String field, String value, String error) throws Exception {
        var mapper = new ObjectMapper();
        var form = mapper.createObjectNode().put("first_name", "Ada").put("last_name", "Lovelace")
                .put("company_name", "Demo").put("business_email", "ada@demo.example")
                .put("company_size", "11-50").put("country_region", "UK").put("use_case", "evaluate")
                .put(field, value);
        mvc.perform(post("/api/contact-sales").content(mapper.writeValueAsBytes(form)))
                .andExpect(status().isBadRequest())
                .andExpect(content().json("{\"error\":\"" + error + "\"}", true));
        verifyNoInteractions(queries, events);
    }

    @Test
    void contactSalesRejectsOversizeOrWrongTypes() throws Exception {
        for (var body : new String[]{" ".repeat(16384) + "{}", "{\"consent_updates\":\"true\"}",
                "{\"company_name\":123}", "[]"}) {
            mvc.perform(post("/api/contact-sales").content(body))
                    .andExpect(status().isBadRequest())
                    .andExpect(content().json("{\"error\":\"invalid request body\"}", true));
        }
        verifyNoInteractions(queries, events);
    }
}
