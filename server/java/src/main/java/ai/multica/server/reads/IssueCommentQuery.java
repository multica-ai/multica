package ai.multica.server.reads;

import jakarta.servlet.http.HttpServletRequest;
import java.sql.Timestamp;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.Objects;
import java.util.UUID;

record IssueCommentQuery(Instant since, boolean roots, boolean summary, boolean fold,
                         String anchor, UUID thread, int recent, Integer tail, Instant before, UUID beforeId) {
    static final int CAP = 2000;
    static final IssueCommentQuery TIMELINE = new IssueCommentQuery(
            null, false, false, false, "", null, 0, null, null, null);

    static IssueCommentQuery parse(HttpServletRequest request) {
        Instant since = timestamp(param(request, "since"), "since");
        String anchor = param(request, "thread");
        String recent = param(request, "recent");
        String tail = param(request, "tail");
        String before = param(request, "before");
        String beforeId = alias(request, "before_id");
        boolean roots = flag(alias(request, "roots_only"), "roots_only");
        boolean summary = flag(param(request, "summary"), "summary");
        boolean fold = flag(param(request, "fold"), "fold");

        reject(fold && since != null, "fold and since are mutually exclusive: since returns a partial thread, "
                + "and a fold over a partial thread could hide a resolution that was not fetched");
        reject(fold && !tail.isEmpty(), "fold and tail are mutually exclusive: tail returns a partial thread, "
                + "which cannot be folded safely");
        reject(fold && roots, "fold and roots_only are mutually exclusive: roots_only returns no replies to fold");
        reject(roots && !anchor.isEmpty(), "roots_only and thread are mutually exclusive");
        reject(roots && !recent.isEmpty(), "roots_only and recent are mutually exclusive");
        reject(roots && !tail.isEmpty(), "roots_only and tail are mutually exclusive");
        reject(roots && (!before.isEmpty() || !beforeId.isEmpty()), "roots_only does not support before / before_id");
        reject(!anchor.isEmpty() && !recent.isEmpty(), "thread and recent are mutually exclusive");
        reject(!tail.isEmpty() && anchor.isEmpty(), "tail requires thread (it is a thread-scoped limit)");
        reject(before.isEmpty() != beforeId.isEmpty(), "before and before_id must be set together (composite cursor)");
        reject(!before.isEmpty() && recent.isEmpty() && (anchor.isEmpty() || tail.isEmpty()),
                "before / before_id require recent (thread cursor) or thread + tail (reply cursor)");

        Instant cursor = timestamp(before, "before");
        UUID id = uuid(beforeId, "before_id");
        int threads = recent.isEmpty() ? 0 : limit(recent, 1, "invalid recent parameter; expected positive integer");
        Integer replies = tail.isEmpty() ? null : limit(tail, 0, "invalid tail parameter; expected non-negative integer");
        return new IssueCommentQuery(since, roots, summary, fold, anchor, uuid(anchor, "thread"), threads, replies, cursor, id);
    }

    private static void reject(boolean invalid, String message) {
        if (invalid) {
            throw new IllegalArgumentException(message);
        }
    }

    private static String param(HttpServletRequest request, String name) {
        return Objects.requireNonNullElse(request.getParameter(name), "");
    }

    private static String alias(HttpServletRequest request, String name) {
        String standard = param(request, name);
        return standard.isEmpty() ? param(request, name.replace('_', '-')) : standard;
    }

    private static boolean flag(String raw, String name) {
        return switch (raw) {
            case "true" -> true;
            case "", "false" -> false;
            default -> throw new IllegalArgumentException("invalid " + name + " parameter; expected boolean");
        };
    }

    private static int limit(String value, int min, String error) {
        try {
            if (value.matches("[+-]?[0-9]+")) {
                long parsed = Long.parseLong(value);
                if (parsed >= min) {
                    return (int) Math.min(CAP, parsed);
                }
            }
        } catch (NumberFormatException ignored) {
            // Go's Atoi also rejects a value outside signed 64-bit range.
        }
        throw new IllegalArgumentException(error);
    }

    private static UUID uuid(String raw, String name) {
        if (raw.isEmpty()) {
            return null;
        }
        UUID value = ReadContext.parseId(raw);
        reject(value == null, "invalid " + name + " parameter; expected UUID");
        return value;
    }

    private static Instant timestamp(String raw, String name) {
        if (raw.isEmpty()) {
            return null;
        }
        try {
            return InboxArchive.timestamp(raw, name);
        } catch (IllegalArgumentException e) {
            throw new IllegalArgumentException("invalid " + name + " parameter; expected RFC3339 format");
        }
    }

    boolean afterSince(Timestamp date) {
        return since == null || date.toInstant().isAfter(since);
    }

    // Match pgx's microsecond precision when binding a timestamp to PostgreSQL.
    static Timestamp sqlTime(Instant value) {
        return value == null ? null : Timestamp.from(value.truncatedTo(ChronoUnit.MICROS));
    }
}
