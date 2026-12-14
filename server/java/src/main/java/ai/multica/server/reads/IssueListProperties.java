package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.reads.IssueListParameters.Failure;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.node.ArrayNode;
import com.fasterxml.jackson.databind.node.JsonNodeFactory;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.io.IOException;
import java.math.BigDecimal;
import java.time.LocalDate;
import java.time.format.DateTimeParseException;
import java.util.ArrayList;
import java.util.Map;
import java.util.UUID;
import java.util.regex.Pattern;

/** One validated AND-of-ORs representation for the static open query and the indexed page query. */
final class IssueListProperties {
    private static final String SHAPE = "properties filter must be a JSON object of {definitionId: [values]}";
    private static final String VALUES = "properties filter values must be strings or {op, value} objects";
    private static final Map<String, String> COMPARISONS = Map.of(
            "gt", ">", "gte", ">=", "lt", "<", "lte", "<=", "before", "<", "after", ">");
    private static final Pattern METADATA_KEY = Pattern.compile("^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$");
    private static final JsonNodeFactory JSON = JsonNodeFactory.instance;
    private final ArrayNode groups = JSON.arrayNode();

    private static JsonNode object(String raw, String message) {
        try {
            JsonNode value = RequestJson.reader(JsonNode.class).with(DeserializationFeature.FAIL_ON_TRAILING_TOKENS)
                    .readValue(raw);
            if (value != null && (value.isObject() || value.isNull())) {
                return value;
            }
        } catch (IOException e) {
            throw new Failure(message);
        }
        throw new Failure(message);
    }

    static String metadata(String raw) {
        if (raw.isEmpty()) {
            return null;
        }
        var value = object(raw, "metadata filter must be a JSON object");
        value.fields().forEachRemaining(entry -> {
            if (entry.getKey().isEmpty()) {
                throw new Failure("metadata filter key is required");
            }
            if (!METADATA_KEY.matcher(entry.getKey()).matches()) {
                throw new Failure("metadata filter key must match " + METADATA_KEY);
            }
            JsonNode item = entry.getValue();
            if (!item.isTextual() && !item.isBoolean() && !item.isNumber()) {
                throw new Failure("metadata filter values must be primitives (string, number, bool)");
            }
            if (item.isNumber() && !Double.isFinite(item.doubleValue())) {
                throw new Failure("metadata filter must be a JSON object");
            }
        });
        return value.toString();
    }

    // Property definitions accept the bracketed and URN forms used by the Go UUID library.
    static UUID definition(String raw) {
        if (raw.length() == 38 && raw.startsWith("{") && raw.endsWith("}")) {
            raw = raw.substring(1, 37);
        } else if (raw.length() == 45 && raw.regionMatches(true, 0, "urn:uuid:", 0, 9)) {
            raw = raw.substring(9);
        }
        return ReadContext.parseId(raw);
    }

    IssueListProperties(String raw) {
        if (raw.isEmpty()) {
            return;
        }
        var parsed = object(raw, SHAPE);
        for (var group : parsed) {
            if (!group.isArray() && !group.isNull()) {
                throw new Failure(SHAPE);
            }
        }
        if (parsed.size() > 20) {
            throw new Failure("properties filter cannot cover more than 20 definitions");
        }
        int alternatives = 0;
        var fields = parsed.fields();
        while (fields.hasNext()) {
            var entry = fields.next();
            String key = entry.getKey();
            var values = entry.getValue();
            if (definition(key) == null) {
                throw new Failure("properties filter key " + JSON.textNode(key) + " is not a definition id");
            }
            if (values.isEmpty()) {
                continue;
            }
            if (values.size() > 50) {
                throw new Failure("properties filter for " + key + " cannot list more than 50 values");
            }
            var group = groups.addArray();
            boolean none = false;
            for (var value : values) {
                if (value.isObject()) {
                    group.add(operator(key, value));
                    continue;
                }
                if (!value.isTextual() && !value.isNull()) {
                    throw new Failure(VALUES);
                }
                String text = value.asText("");
                if (text.isEmpty()) {
                    throw new Failure("properties filter values cannot be empty");
                }
                if ("__none__".equals(text)) {
                    if (!none) {
                        group.addObject().put("__none__", key);
                        none = true;
                    }
                    continue;
                }
                group.addObject().put(key, text);
                group.addObject().putArray(key).add(text);
                if ("true".equals(text) || "false".equals(text)) {
                    group.addObject().put(key, Boolean.parseBoolean(text));
                }
                var number = number(text);
                if (number != null) {
                    group.addObject().put(key, number);
                }
            }
            alternatives += group.size();
        }
        if (alternatives > 256) {
            throw new Failure("properties filter is too large");
        }
    }

    private static BigDecimal number(String value) {
        if (value.isEmpty() || !value.equals(value.strip()) || "dDfF".indexOf(value.charAt(value.length() - 1)) >= 0) {
            return null;
        }
        if (value.contains("_")) {
            boolean hex = value.matches("[+-]?0[xX].*");
            String digits = hex ? "[0-9a-fA-F]" : "[0-9]";
            value = value.replaceAll("(?<=" + digits + ")_(?=" + digits + ")", "");
        }
        try {
            double parsed = Double.parseDouble(value);
            return Double.isFinite(parsed) ? BigDecimal.valueOf(parsed).stripTrailingZeros() : null;
        } catch (NumberFormatException e) {
            return null;
        }
    }

    private record Operator(String op, String value) {}

    private static ObjectNode operator(String key, JsonNode node) {
        Operator input;
        try {
            input = RequestJson.reader(Operator.class).readValue(node);
        } catch (IOException e) {
            throw new Failure(VALUES);
        }
        String op = input.op();
        String value = input.value();
        if (op == null || op.isEmpty()) {
            throw new Failure(VALUES);
        }
        String prefix = "properties filter op " + JSON.textNode(op);
        if (!"contains".equals(op) && !COMPARISONS.containsKey(op)) {
            throw new Failure(prefix + " is not supported");
        }
        if (value == null || value.isEmpty()) {
            throw new Failure("properties filter operator values cannot be empty");
        }
        var pattern = JSON.objectNode().put("__op__", op).put("def", key);
        switch (op) {
            case "contains" -> {
                if (value.codePointCount(0, value.length()) > 2000) {
                    throw new Failure("properties filter value must be 2000 characters or fewer");
                }
                String escaped = IssueListParameters.escape(value);
                if (value.chars().noneMatch(c -> c == '"' || c == '\\' || c < 32)) {
                    pattern.put("prefilter", escaped);
                }
                return pattern.put("value", escaped);
            }
            case "before", "after" -> {
                try {
                    LocalDate.parse(value);
                } catch (DateTimeParseException e) {
                    throw new Failure(prefix + " requires a YYYY-MM-DD date");
                }
                if (value.length() != 10) {
                    throw new Failure(prefix + " requires a YYYY-MM-DD date");
                }
                return pattern.put("value", value);
            }
            default -> {
                BigDecimal number = number(value);
                if (number == null) {
                    throw new Failure(prefix + " requires a finite number");
                }
                return pattern.put("value", number.toPlainString());
            }
        }
    }

    String openFilter() {
        return groups.isEmpty() ? null : groups.toString();
    }

    void filter(IssueListSql sql) {
        for (var group : groups) {
            var choices = new ArrayList<String>();
            for (var alt : group) {
                if (alt.has("__none__")) {
                    choices.add("NOT jsonb_exists(i.properties, " + sql.bind(alt.get("__none__").asText()) + ")");
                } else if (alt.has("__op__")) {
                    choices.add(comparison(sql, alt));
                } else {
                    choices.add("i.properties @> " + sql.bind(alt.toString()) + "::jsonb");
                }
            }
            sql.alternatives(choices);
        }
    }

    private static String comparison(IssueListSql sql, JsonNode alt) {
        String op = alt.get("__op__").asText();
        String key = sql.bind(alt.get("def").asText()) + "::text";
        String type = "jsonb_typeof(i.properties -> " + key + ")";
        String value = "(i.properties ->> " + key + ")";
        String operand = alt.get("value").asText();
        if ("contains".equals(op)) {
            String pattern = sql.bind("%" + operand + "%");
            String prefilter = alt.has("prefilter") ? "LOWER(i.properties::text) LIKE LOWER(" + pattern + ") AND " : "";
            return "(" + prefilter + type + " = 'string' AND " + value + " ILIKE " + pattern + ")";
        }
        String comparison = COMPARISONS.get(op) + " " + sql.bind(operand);
        if ("before".equals(op) || "after".equals(op)) {
            return "(" + type + " = 'string' AND " + value + " " + comparison + ")";
        }
        return "(CASE WHEN " + type + "='number' THEN " + value + "::numeric END " + comparison + "::numeric)";
    }
}
