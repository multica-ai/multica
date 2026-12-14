package ai.multica.server.reads;

import static ai.multica.server.reads.IssuePropertyDefinition.trim;
import static ai.multica.server.reads.ProjectQuery.quote;

import ai.multica.server.reads.IssuePropertyDefinition.Failure;
import ai.multica.server.reads.IssuePropertyDefinition.Option;
import com.fasterxml.jackson.databind.JsonNode;
import java.math.BigDecimal;
import java.net.URI;
import java.net.URISyntaxException;
import java.nio.charset.StandardCharsets;
import java.time.LocalDate;
import java.time.format.DateTimeParseException;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.StringJoiner;
import java.util.UUID;

/** The stored JSON, its member references, and the compact activity representation. */
record IssuePropertyValue(Object stored, List<UUID> members, String display) {
    private static final String DATE = "value must be a date string in YYYY-MM-DD format";
    private static final String LIST = "value must be a non-empty array of strings";
    private static final String URL = "value must be an http(s) URL";

    private IssuePropertyValue(Object stored, String display) {
        this(stored, List.of(), display);
    }

    static IssuePropertyValue parse(IssuePropertyDefinition def, JsonNode value) {
        if (value == null) {
            throw new Failure("value is required");
        }
        if (value.isNull()) {
            throw new Failure("value cannot be null (use DELETE to unset a property)");
        }
        return switch (def.type()) {
            case "text", "url" -> {
                boolean url = def.type().equals("url");
                if (!value.isTextual()) {
                    throw new Failure(url ? "value must be a URL string" : "value must be a string");
                }
                String text = url ? url(value.textValue()) : text(value.textValue());
                yield new IssuePropertyValue(text, compact(text));
            }
            case "multi_text", "multi_url" -> strings(value, def.type().equals("multi_url"));
            case "number" -> {
                if (!value.isNumber() || !Double.isFinite(value.doubleValue())) {
                    throw new Failure("value must be a number");
                }
                var number = BigDecimal.valueOf(value.doubleValue()).stripTrailingZeros();
                yield new IssuePropertyValue(number, number.toPlainString());
            }
            case "checkbox" -> {
                if (!value.isBoolean()) {
                    throw new Failure("value must be true or false");
                }
                yield new IssuePropertyValue(value.booleanValue(), value.asText());
            }
            case "date" -> {
                if (!value.isTextual() || !value.textValue().matches("[0-9]{4}-[0-9]{2}-[0-9]{2}")) {
                    throw new Failure(DATE);
                }
                try {
                    LocalDate.parse(value.textValue());
                } catch (DateTimeParseException e) {
                    throw new Failure(DATE);
                }
                yield new IssuePropertyValue(value.textValue(), value.textValue());
            }
            case "select", "multi_select" -> select(def.config().options(), value, def.type().equals("multi_select"));
            case "actor", "multi_actor" -> actors(value, def.type().equals("multi_actor"));
            default -> throw new Failure("unsupported property type " + quote(def.type()));
        };
    }

    private static String compact(String raw) {
        String value = trim(raw);
        return value.codePointCount(0, value.length()) <= 120 ? value
                : value.substring(0, value.offsetByCodePoints(0, 120)) + "…";
    }

    private static String text(String input) {
        if (trim(input).isEmpty()) {
            throw new Failure("value cannot be empty (use DELETE to unset a property)");
        }
        if (input.codePointCount(0, input.length()) > 2000) {
            throw new Failure("value must be 2000 characters or fewer");
        }
        return input.replace("\0", "");
    }

    private static String url(String raw) {
        String value = trim(raw);
        if (value.getBytes(StandardCharsets.UTF_8).length > 2048) {
            throw new Failure("value must be 2048 characters or fewer");
        }
        try {
            var uri = new URI(value.replace(" ", "%20"));
            if (!("http".equalsIgnoreCase(uri.getScheme()) || "https".equalsIgnoreCase(uri.getScheme()))
                    || uri.getRawAuthority() == null) {
                throw new Failure(URL);
            }
            // A Unicode host or an underscore can be accepted even when URI.getHost() is null.
            String authority = uri.getRawAuthority();
            String host = authority.substring(authority.lastIndexOf('@') + 1);
            int colon = host.lastIndexOf(':');
            if (host.isEmpty() || host.contains("%20")
                    || (colon > host.lastIndexOf(']') && !host.substring(colon + 1).matches("[0-9]*"))) {
                throw new Failure(URL);
            }
        } catch (URISyntaxException e) {
            throw new Failure(URL);
        }
        return value;
    }

    private static IssuePropertyValue strings(JsonNode value, boolean url) {
        if (!value.isArray() || value.isEmpty()) {
            throw new Failure(LIST);
        }
        if (value.size() > 20) {
            throw new Failure("value cannot list more than 20 entries");
        }
        var items = new LinkedHashSet<String>();
        for (JsonNode item : value) {
            if (!item.isTextual()) {
                throw new Failure(LIST);
            }
            items.add(url ? url(item.textValue()) : text(item.textValue()));
        }
        return new IssuePropertyValue(List.copyOf(items), compact(String.join(", ", items)));
    }

    private static String hint(List<Option> options) {
        var hint = new StringJoiner(", ");
        options.stream().limit(20).forEach(option -> hint.add(option.id() + " (" + option.name() + ")"));
        if (options.size() > 20) {
            hint.add("... (" + (options.size() - 20) + " more options; retrieve the property definition for the full list)");
        }
        return hint.toString();
    }

    private static IssuePropertyValue select(List<Option> options, JsonNode value, boolean multi) {
        var names = new LinkedHashMap<String, String>();
        options.forEach(option -> names.put(option.id(), option.name()));
        if (!multi) {
            if (!value.isTextual() || !names.containsKey(value.textValue())) {
                throw new Failure("value must be one of the option ids: " + hint(options));
            }
            return new IssuePropertyValue(value.textValue(), compact(names.get(value.textValue())));
        }
        if (!value.isArray() || value.isEmpty()) {
            throw new Failure("value must be a non-empty array of option ids: " + hint(options));
        }
        var selected = new HashSet<String>();
        for (JsonNode item : value) {
            if (!item.isTextual()) {
                throw new Failure("value must be a non-empty array of option ids: " + hint(options));
            }
            if (!names.containsKey(item.textValue())) {
                throw new Failure("unknown option id " + quote(item.textValue()) + "; valid option ids: " + hint(options));
            }
            selected.add(item.textValue());
            if (selected.size() > 50) {
                throw new Failure("value cannot list more than 50 options");
            }
        }
        var ordered = names.keySet().stream().filter(selected::contains).toList();
        return new IssuePropertyValue(ordered, compact(String.join(", ", ordered.stream().map(names::get).toList())));
    }

    private static UUID actor(String ref) {
        int colon = ref.indexOf(':');
        if (colon < 0) {
            throw new Failure("value must look like \"<kind>:<uuid>\" where kind is one of: member");
        }
        if (!ref.startsWith("member:")) {
            throw new Failure("unknown actor kind " + quote(ref.substring(0, colon)) + "; valid kinds: member");
        }
        UUID id = IssueListProperties.definition(ref.substring(colon + 1));
        if (id == null) {
            throw new Failure("actor id in " + quote(ref) + " must be a UUID");
        }
        return id;
    }

    private static IssuePropertyValue actors(JsonNode value, boolean multi) {
        if (!multi) {
            if (!value.isTextual()) {
                throw new Failure("value must be an actor reference string like \"member:<uuid>\" (kinds: member)");
            }
            UUID member = actor(value.textValue());
            return new IssuePropertyValue("member:" + member, List.of(member), null);
        }
        if (!value.isArray()) {
            throw new Failure("value must be an array of actor reference strings like \"member:<uuid>\" (kinds: member)");
        }
        if (value.isEmpty()) {
            throw new Failure("value must be a non-empty array of actor references");
        }
        if (value.size() > 20) {
            throw new Failure("value cannot list more than 20 actors");
        }
        var members = new LinkedHashSet<UUID>();
        for (JsonNode item : value) {
            if (!item.isTextual()) {
                throw new Failure("value must be an array of actor reference strings");
            }
            members.add(actor(item.textValue()));
        }
        return new IssuePropertyValue(members.stream().map(id -> "member:" + id).toList(), List.copyOf(members), null);
    }

    static Map<String, Object> activity(IssuePropertyDefinition def, IssuePropertyValue value) {
        var details = new LinkedHashMap<String, Object>();
        details.put("property_id", def.id());
        details.put("property_name", def.name());
        details.put("property_type", def.type());
        details.put("op", value == null ? "cleared" : "set");
        if (value != null && !value.members().isEmpty()) {
            details.put("actor_refs", value.members().stream().map(id -> Map.of("type", "member", "id", id)).toList());
        } else if (value != null) {
            details.put("value", value.display());
        }
        return details;
    }
}
