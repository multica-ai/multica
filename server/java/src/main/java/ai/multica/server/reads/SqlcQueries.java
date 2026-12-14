package ai.multica.server.reads;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.springframework.core.io.ClassPathResource;

/** Adapts named statements from bundled sqlc resources to JDBC named parameters. */
final class SqlcQueries {
    private static final Pattern NAME = Pattern.compile("(?m)^-- name: (\\w+) :\\w+[ \\t]*\\r?$");
    // Consume SQL comments, strings, identifiers and dollar quotes before considering macros.
    private static final Pattern TOKEN = Pattern.compile(
            "(?s)--[^\\r\\n]*|/\\*.*?\\*/|'(?:''|[^'])*'|\"(?:\"\"|[^\"])*\""
            + "|(\\$(?:[A-Za-z_]\\w*)?\\$).*?\\1"
            + "|\\bsqlc\\.(n?arg|embed)\\(\\s*'?(\\w+)'?\\s*\\)|\\$(\\d+)"
            + "|(?<![\\w@<])@([A-Za-z_]\\w*)|;");
    private static final Pattern TRAILING = Pattern.compile("(?s)(?:\\s++|--[^\\r\\n]*+|/\\*.*?\\*/)*+");
    private final Map<String, String> statements = new HashMap<>();

    static SqlcQueries load(String file) {
        try {
            var resource = new ClassPathResource("queries/" + file);
            return new SqlcQueries(resource.getContentAsString(StandardCharsets.UTF_8));
        } catch (IOException e) {
            throw new IllegalStateException("Missing SQL resource " + file, e);
        }
    }

    SqlcQueries(String sql) {
        var header = NAME.matcher(sql);
        String name = null;
        int start = 0;
        while (header.find()) {
            if (name != null) {
                add(name, sql.substring(start, header.start()));
            }
            name = header.group(1);
            start = header.end();
        }
        if (name != null) {
            add(name, sql.substring(start));
        }
    }

    private void add(String name, String sql) {
        if (sql.isBlank() || statements.putIfAbsent(name, sql.strip()) != null) {
            throw new IllegalArgumentException("Empty or duplicate SQL statement " + name);
        }
    }

    String statement(String name, String... positionalNames) {
        String source = statements.get(name);
        if (source == null) {
            throw new IllegalArgumentException("Missing SQL statement " + name);
        }
        // pgJDBC can treat a trailing comment after the terminator as a second result.
        // Inspect only unquoted semicolons and reject a second executable statement.
        var tokens = TOKEN.matcher(source);
        while (tokens.find()) {
            if (";".equals(tokens.group())) {
                if (!TRAILING.matcher(source).region(tokens.end(), source.length()).matches()) {
                    throw new IllegalArgumentException("Multiple SQL statements in " + name);
                }
                source = source.substring(0, tokens.end());
                break;
            }
        }
        return TOKEN.matcher(source).replaceAll(token -> {
            if (token.group(2) != null) {
                return "embed".equals(token.group(2)) ? token.group(3) + ".*" : ":" + token.group(3);
            }
            if (token.group(4) != null) {
                int index = Integer.parseInt(token.group(4)) - 1;
                if (index < 0 || index >= positionalNames.length || !positionalNames[index].matches("\\w+")) {
                    throw new IllegalArgumentException("Missing parameter " + token.group() + " in " + name);
                }
                return ":" + positionalNames[index];
            }
            if (token.group(5) != null) {
                return ":" + token.group(5);
            }
            return Matcher.quoteReplacement(token.group());
        });
    }
}
