package ai.multica.server.reads;

import jakarta.servlet.http.HttpServletRequest;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.core.NestedRuntimeException;
import org.springframework.dao.QueryTimeoutException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.RowMapper;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.support.TransactionTemplate;

@Service
class SearchSupport {
    private static final Pattern WHITESPACE = Pattern.compile("(?U)\\s+");
    private final JdbcClient jdbc;
    private final TransactionTemplate transaction;
    private final long memory;

    SearchSupport(JdbcClient jdbc, PlatformTransactionManager manager,
                  @Value("${DATABASE_SEARCH_WORK_MEM_MB:}") String workMem) {
        this.jdbc = jdbc;
        transaction = new TransactionTemplate(manager);
        transaction.setReadOnly(true);
        long value = number(workMem.strip(), 64);
        memory = value < 0 || value > 64 ? 64 : value;
    }

    <T> List<T> list(HttpServletRequest request, String query, JdbcClient.StatementSpec statement, RowMapper<T> mapper) {
        String raw = ProjectQuery.lower(query);
        String phrase = escape(raw);
        String[] words = terms(raw);
        String[] patterns = Arrays.stream(words).map(term -> "%" + escape(term) + "%").toArray(String[]::new);
        long size = number(request.getParameter("limit"), 20);
        return transaction.execute(status -> {
            jdbc.sql("SET LOCAL statement_timeout = 8000").update();
            if (memory > 0) {
                jdbc.sql("SET LOCAL work_mem = '" + memory + "MB'").update();
            }
            return statement.param("raw", raw).param("anchor", words.length > 1 ? words[0] : raw)
                    .param("phrase", phrase).param("prefix", phrase + "%").param("contains", "%" + phrase + "%")
                    .param("multiple", words.length > 1).param("terms", new SqlArrayValue("text", (Object[]) patterns))
                    .param("limit", size <= 0 ? 20 : Math.min(50, size))
                    .param("offset", Math.max(0, number(request.getParameter("offset"), 0)))
                    .query(mapper).list();
        });
    }

    static ResponseEntity<?> failure(NestedRuntimeException e, String resource) {
        if (e instanceof QueryTimeoutException || (e.getMostSpecificCause() instanceof java.sql.SQLException sql
                && "57014".equals(sql.getSQLState()))) {
            return ResponseEntity.status(503).body(Map.of("error", "search timed out; please refine your query or try again"));
        }
        return ResponseEntity.internalServerError().body(Map.of("error", "failed to search " + resource));
    }

    private static long number(String value, long fallback) {
        try {
            return Long.parseLong(value);
        } catch (NumberFormatException e) {
            return fallback;
        }
    }

    private static String escape(String text) {
        return text.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_");
    }

    private static String[] terms(String phrase) {
        return WHITESPACE.splitAsStream(phrase).filter(term -> !term.isEmpty()).toArray(String[]::new);
    }

    static String snippet(String description, String query) {
        String text = ProjectQuery.lower(description);
        String phrase = ProjectQuery.lower(query);
        int index = text.indexOf(phrase);
        if (index < 0) {
            String[] words = terms(phrase);
            if (words.length > 1) {
                for (String term : words) {
                    int found = text.indexOf(term);
                    if (found >= 0 && (index < 0 || found < index)) {
                        index = found;
                        phrase = term;
                    }
                }
            }
        }
        int length = description.codePointCount(0, description.length());
        int match = index < 0 ? 0 : text.codePointCount(0, index);
        int start = Math.max(0, match - 40);
        int end = Math.min(length, index < 0 ? 120 : match + phrase.codePointCount(0, phrase.length()) + 80);
        return (start > 0 ? "..." : "") + description.substring(description.offsetByCodePoints(0, start),
                description.offsetByCodePoints(0, end)) + (end < length ? "..." : "");
    }
}
