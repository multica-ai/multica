package ai.multica.server.reads;

import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.regex.Pattern;

/** Filters and stable ordering shared by all pages of GET /api/projects. */
record ProjectQuery(boolean includeArchived, boolean archivedOnly, String search, List<String> statuses,
                    List<String> priorities, List<String> leads, String sort, boolean descending,
                    int limit, long offset) {
    private static final List<String> STATUSES = List.of("planned", "in_progress", "paused", "completed", "cancelled");
    private static final List<String> PRIORITIES = List.of("urgent", "high", "medium", "low", "none");
    private static final List<String> SORTS = List.of("created_at", "due_date", "last_activity_at", "name",
            "priority", "progress", "start_date", "status");
    private static final Pattern EDGE_SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final Pattern INTEGER = Pattern.compile("[+-]?[0-9]+");

    static ProjectQuery parse(Map<String, List<String>> values) {
        String archived = first(values, "archived");
        if (!archived.isEmpty() && !archived.equals("only")) {
            throw invalid("archived", archived, "use only");
        }
        boolean only = archived.equals("only");
        boolean include = only || "true".equals(first(values, "include_archived"));
        var statuses = split(values, "status");
        var priorities = split(values, "priority");
        statuses.forEach(value -> check("status", value, STATUSES));
        priorities.forEach(value -> check("priority", value, PRIORITIES));
        var leads = split(values, "lead");
        leads.replaceAll(ProjectQuery::lead);

        String sort = first(values, "sort");
        if (sort.isEmpty()) {
            sort = "created_at";
        }
        check("sort", sort, SORTS);
        String direction = first(values, "direction");
        boolean descending = switch (direction) {
            case "asc" -> false;
            case "desc" -> true;
            case "" -> switch (sort) {
                case "created_at", "last_activity_at", "priority", "progress" -> true;
                default -> false;
            };
            default -> throw invalid("direction", direction, "use asc or desc");
        };
        String limit = first(values, "limit");
        long size = number(limit, Integer.MAX_VALUE);
        if (!limit.isEmpty() && (size < 1 || size > 200)) {
            throw invalid("limit", limit, "use 1 to 200");
        }
        long offset = number(first(values, "offset"), 0);
        if (offset < 0) {
            throw new IllegalArgumentException("invalid offset: use a number of projects to skip, 0 or more");
        }
        String search = EDGE_SPACE.matcher(first(values, "q")).replaceAll("");
        return new ProjectQuery(include, only, lower(search), statuses, priorities, leads, sort, descending,
                (int) size, offset);
    }

    private static String first(Map<String, List<String>> values, String key) {
        var items = values.get(key);
        return items == null || items.isEmpty() ? "" : items.getFirst();
    }

    private static List<String> split(Map<String, List<String>> query, String key) {
        var values = new ArrayList<String>();
        for (String raw : query.getOrDefault(key, List.of())) {
            for (String part : raw.split(",")) {
                String value = EDGE_SPACE.matcher(part).replaceAll("");
                if (!value.isEmpty()) {
                    values.add(value);
                }
            }
        }
        return values;
    }

    private static String lead(String value) {
        if (value.equals("none")) {
            return value;
        }
        if (!value.startsWith("member:") && !value.startsWith("agent:")) {
            throw invalid("lead", value, "use member:<id>, agent:<id> or none");
        }
        int start = value.indexOf(':') + 1;
        String raw = value.substring(start);
        UUID id = ReadContext.parseId(raw);
        if (id == null) {
            throw invalid("lead", value, quote(raw) + " is not a uuid");
        }
        return value.substring(0, start) + id;
    }

    private static long number(String value, long fallback) {
        if (value.isEmpty()) {
            return fallback;
        }
        try {
            return INTEGER.matcher(value).matches() ? Long.parseLong(value) : -1;
        } catch (NumberFormatException e) {
            return -1;
        }
    }

    private static void check(String key, String value, List<String> valid) {
        if (!valid.contains(value)) {
            throw invalid(key, value, "use one of " + String.join(", ", valid));
        }
    }

    private static IllegalArgumentException invalid(String key, String value, String hint) {
        return new IllegalArgumentException("invalid " + key + " " + quote(value) + ": " + hint);
    }

    // Go's %q quotes the value inside the error string before the response is encoded as JSON.
    private static String quote(String value) {
        StringBuilder result = new StringBuilder("\"");
        value.codePoints().forEach(cp -> {
            switch (cp) {
                case '"', '\\' -> result.append('\\').appendCodePoint(cp);
                case '\n' -> result.append("\\n");
                case '\r' -> result.append("\\r");
                case '\t' -> result.append("\\t");
                case '\b' -> result.append("\\b");
                case '\f' -> result.append("\\f");
                case 7 -> result.append("\\a");
                case 11 -> result.append("\\v");
                default -> {
                    if (cp < 32 || cp == 127) {
                        result.append("\\x%02x".formatted(cp));
                    } else if (cp != ' ' && (Character.isSpaceChar(cp) || Character.isISOControl(cp)
                            || Character.getType(cp) == Character.FORMAT || !Character.isDefined(cp))) {
                        result.append((cp <= 0xffff ? "\\u%04x" : "\\U%08x").formatted(cp));
                    } else {
                        result.appendCodePoint(cp);
                    }
                }
            }
        });
        return result.append('"').toString();
    }

    // Go lowercases each rune independently, including Greek sigma.
    private static String lower(String value) {
        var result = new StringBuilder(value.length());
        value.codePoints().map(Character::toLowerCase).forEach(result::appendCodePoint);
        return result.toString();
    }

    boolean matches(ProjectReads.Row row) {
        var fields = row.fields();
        String lead = fields.leadType() == null || fields.leadId() == null
                ? "none" : fields.leadType() + ":" + fields.leadId();
        return (!archivedOnly || row.extra().archivedAt() != null)
                && (search.isEmpty() || lower(fields.title()).contains(search))
                && (statuses.isEmpty() || statuses.contains(fields.status()))
                && (priorities.isEmpty() || priorities.contains(fields.priority()))
                && (leads.isEmpty() || leads.contains(lead));
    }

    Comparator<ProjectReads.Project> order() {
        Comparator<ProjectReads.Project> title = (a, b) -> compareTitles(a.fields().title(), b.fields().title());
        Comparator<String> direction = descending ? Comparator.reverseOrder() : Comparator.naturalOrder();
        Comparator<String> dates = Comparator.nullsLast(direction);
        Comparator<ProjectReads.Project> order = switch (sort) {
            case "name" -> title;
            case "priority" -> Comparator.comparingInt(p -> -PRIORITIES.indexOf(p.fields().priority()));
            case "status" -> Comparator.comparingInt(p -> STATUSES.indexOf(p.fields().status()));
            case "progress" -> Comparator.comparingDouble(p -> p.progress().ratio());
            case "start_date" -> Comparator.comparing(p -> p.fields().startDate(), dates);
            case "due_date" -> Comparator.comparing(p -> p.fields().dueDate(), dates);
            case "last_activity_at" -> Comparator.comparingLong(ProjectReads.Project::activitySecond);
            default -> Comparator.comparingLong(p -> p.fields().creationSecond());
        };
        if (descending && !sort.equals("start_date") && !sort.equals("due_date")) {
            order = order.reversed();
        }
        if (!sort.equals("name")) {
            order = order.thenComparing(title);
        }
        return order.thenComparing(p -> p.fields().id().toString());
    }

    // UTF-8 string order follows code points, unlike Java's UTF-16 code unit order.
    private static int compareTitles(String a, String b) {
        int i = 0;
        int j = 0;
        while (i < a.length() && j < b.length()) {
            int left = a.codePointAt(i);
            int right = b.codePointAt(j);
            int comparison = Integer.compare(Character.toLowerCase(left), Character.toLowerCase(right));
            if (comparison != 0) {
                return comparison;
            }
            i += Character.charCount(left);
            j += Character.charCount(right);
        }
        return Integer.compare(a.length() - i, b.length() - j);
    }
}
