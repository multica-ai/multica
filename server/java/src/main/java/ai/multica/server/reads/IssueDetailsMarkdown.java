package ai.multica.server.reads;

import ai.multica.server.reads.IssueDetailsSource.Attachment;
import com.fasterxml.jackson.annotation.JsonInclude;
import java.net.URI;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.regex.Pattern;

/** Compare editor attachment nodes by their source IDs, even after capture cloned their files. */
final class IssueDetailsMarkdown {
    private static final Pattern DOWNLOAD = Pattern.compile("/api/attachments/([^/]+)/download");
    private static final Pattern ESCAPED = Pattern.compile("\\\\([\\[\\]()\\\\])");
    private final Map<String, String> names = new LinkedHashMap<>();
    private final Map<String, String> aliases = new HashMap<>();

    record Reference(String id, String name) {}
    record Projection(String body, List<Reference> references) {}
    record Change(String kind, String attachmentId, String filename,
                  @JsonInclude(JsonInclude.Include.NON_EMPTY) String previousFilename) {}

    IssueDetailsMarkdown(List<Attachment> captured, List<Attachment> live) {
        register(captured);
        register(live);
    }

    private void register(List<Attachment> files) {
        if (files == null) {
            return;
        }
        for (var file : files) {
            String canonical = file.original().toLowerCase(Locale.ROOT);
            if (!canonical.isEmpty()) {
                names.put(canonical, file.filename());
                aliases.put(canonical, canonical);
                if (!file.id().isEmpty()) {
                    String clone = file.id().toLowerCase(Locale.ROOT);
                    names.put(clone, file.filename());
                    aliases.put(clone, canonical);
                }
            }
        }
    }

    private String attachment(String input) {
        String raw = input.strip();
        try {
            URI uri = URI.create(raw);
            String scheme = uri.getScheme();
            if ((scheme == null ? uri.getRawAuthority() == null :
                    "http".equalsIgnoreCase(scheme) || "https".equalsIgnoreCase(scheme)) && uri.getPath() != null) {
                var match = DOWNLOAD.matcher(uri.getPath());
                if (match.matches()) {
                    var id = ReadContext.parseId(match.group(1));
                    if (id != null) {
                        return id.toString();
                    }
                }
            }
        } catch (IllegalArgumentException ignored) {
            // Older object URLs may contain spaces. Match a known ID in their stable portion.
        }
        String path = raw.split("[?#]", 2)[0].toLowerCase(Locale.ROOT);
        for (String id : names.keySet()) {
            if (path.contains(id)) {
                return id;
            }
        }
        return null;
    }

    // Comments keep the authored label and position. In descriptions the editor treats
    // the whole node, including an adjacent blank separator, as a separate attachment.
    Projection project(String raw, boolean comment) {
        String text = raw == null ? "" : raw.replace("\r\n", "\n");
        var references = new ArrayList<Reference>();
        var body = new StringBuilder();
        int last = 0;
        for (int offset = 0; offset < text.length();) {
            int start = offset++;
            if (start > 0 && text.charAt(start - 1) == '\\') {
                continue;
            }
            int width = text.startsWith("!file[", start) ? 6 : text.startsWith("![", start) ? 2 :
                    text.charAt(start) == '[' ? 1 : 0;
            if (width == 0) {
                continue;
            }
            int labelStart = start + width;
            int labelEnd = delimiter(text, labelStart, ']');
            if (labelEnd < 0) {
                break;
            }
            if (!text.startsWith("(", labelEnd + 1)) {
                offset = labelEnd + 1;
                continue;
            }
            int urlStart = labelEnd + 2;
            int urlEnd = delimiter(text, urlStart, ')');
            if (urlEnd < 0) {
                break;
            }
            offset = urlEnd + 1;
            String id = attachment(text.substring(urlStart, urlEnd));
            if (id == null) {
                continue;
            }
            if (comment) {
                if (aliases.containsKey(id)) {
                    body.append(text, last, urlStart).append("source-context-attachment:").append(aliases.get(id));
                    last = urlEnd;
                }
                continue;
            }
            id = aliases.getOrDefault(id, id);
            String label = ESCAPED.matcher(text.substring(labelStart, labelEnd)).replaceAll("$1");
            references.add(new Reference(id, label.isEmpty() ? names.getOrDefault(id, "") : label));
            int from = start;
            int to = offset;
            int begin = text.lastIndexOf('\n', start - 1) + 1;
            int end = afterLine(text, offset);
            if (text.substring(begin, start).isBlank() && text.substring(offset, end).isBlank()) {
                from = begin;
                to = end;
                int prev = text.lastIndexOf('\n', begin - 2) + 1;
                if (begin > 0 && text.substring(prev, begin).isBlank()) {
                    from = prev;
                } else if (end < text.length() && text.substring(end, afterLine(text, end)).isBlank()) {
                    to = afterLine(text, end);
                }
                if (from < last) {
                    from = start;
                    to = offset;
                }
            }
            body.append(text, last, from);
            last = to;
        }
        body.append(text, last, text.length());
        return new Projection(comment ? body.toString() : body.toString().strip(), references);
    }

    private static int afterLine(String text, int start) {
        int newline = text.indexOf('\n', start);
        return newline < 0 ? text.length() : newline + 1;
    }

    private static int delimiter(String text, int from, char target) {
        for (int i = from; i < text.length(); i++) {
            if (text.charAt(i) == '\\') {
                i++;
            } else if (text.charAt(i) == target) {
                return i;
            }
        }
        return -1;
    }

    static List<Change> changes(List<Reference> captured, List<Reference> live) {
        var links = new HashMap<String, List<Reference>>();
        for (var ref : live) {
            links.computeIfAbsent(ref.id(), key -> new ArrayList<>()).add(ref);
        }
        var result = new ArrayList<Change>();
        var matched = new HashMap<String, Integer>();
        for (var ref : captured) {
            int index = matched.getOrDefault(ref.id(), 0);
            var candidates = links.getOrDefault(ref.id(), List.of());
            if (index >= candidates.size()) {
                result.add(new Change("removed", ref.id(), ref.name(), null));
            } else {
                matched.put(ref.id(), index + 1);
                String name = candidates.get(index).name();
                if (!name.equals(ref.name())) {
                    result.add(new Change("replaced", ref.id(), name, ref.name()));
                }
            }
        }
        var seen = new HashMap<String, Integer>();
        for (var ref : live) {
            if (seen.merge(ref.id(), 1, Integer::sum) > matched.getOrDefault(ref.id(), 0)) {
                result.add(new Change("added", ref.id(), ref.name(), null));
            }
        }
        return result;
    }
}
