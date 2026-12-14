package ai.multica.server.reads;

import static ai.multica.server.reads.ProjectQuery.quote;
import static java.nio.charset.StandardCharsets.UTF_8;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.node.JsonNodeFactory;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.net.URI;
import java.net.URISyntaxException;
import java.util.LinkedHashSet;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Pattern;

final class ProjectResourceRef {
    private static final Set<String> SCHEMES = Set.of("http", "https", "ssh", "git");
    private static final Pattern SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final String INVALID_REF = "github_repo: ref is not a valid branch, tag, or commit";
    private static final String INVALID_PATH = "github_repo: invalid sparse checkout path: ";

    private ProjectResourceRef() {}

    static String trim(String raw) {
        return raw == null ? "" : SPACE.matcher(raw).replaceAll("");
    }

    static ObjectNode normalize(String type, JsonNode value) {
        if (value == null) {
            throw new IllegalArgumentException("resource_ref is required");
        }
        return switch (type) {
            case "github_repo" -> repository(fields(value, type));
            case "local_directory" -> directory(fields(value, type));
            default -> throw new IllegalArgumentException("unknown resource_type " + quote(type));
        };
    }

    private static ObjectNode fields(JsonNode value, String type) {
        var fields = JsonNodeFactory.instance.objectNode();
        if (value.isNull()) {
            return fields;
        }
        if (!value.isObject()) {
            throw typeError(type, "", value, "handler." + structName(type));
        }
        value.fields().forEachRemaining(field -> fields.set(field.getKey().toLowerCase(Locale.ROOT), field.getValue()));
        return fields;
    }

    private static String structName(String type) {
        return type.equals("github_repo") ? "githubRepoRef" : "localDirectoryRef";
    }

    private static IllegalArgumentException typeError(String type, String key, JsonNode value, String expected) {
        String actual = value.isBoolean() ? "bool" : value.isTextual() ? "string" : value.isArray() ? "array"
                : value.isObject() ? "object" : "number";
        String target = key.isEmpty() ? "Go value" : "Go struct field " + structName(type) + "." + key;
        return new IllegalArgumentException("invalid " + type + " payload: json: cannot unmarshal " + actual
                + " into " + target + " of type " + expected);
    }

    private static String text(ObjectNode fields, String type, String key) {
        JsonNode value = fields.get(key);
        if (value == null || value.isNull()) {
            return "";
        }
        if (!value.isTextual()) {
            throw typeError(type, key, value, "string");
        }
        return trim(value.textValue());
    }

    private static ObjectNode repository(ObjectNode fields) {
        String url = text(fields, "github_repo", "url");
        String branch = text(fields, "github_repo", "default_branch_hint");
        String ref = text(fields, "github_repo", "ref");
        var paths = fields.path("sparse_paths");
        if (!paths.isMissingNode() && !paths.isNull() && !paths.isArray()) {
            throw typeError("github_repo", "sparse_paths", paths, "[]string");
        }
        if (url.isEmpty()) {
            throw new IllegalArgumentException("github_repo: url is required");
        }
        if (!gitUrl(url)) {
            throw new IllegalArgumentException("github_repo: url must be a valid http(s) or ssh git URL");
        }
        validateRef(ref);
        var repo = JsonNodeFactory.instance.objectNode().put("url", url);
        if (!branch.isEmpty()) {
            repo.put("default_branch_hint", branch);
        }
        if (!ref.isEmpty()) {
            repo.put("ref", ref);
        }
        if (paths.isArray() && !paths.isEmpty()) {
            var unique = new LinkedHashSet<String>();
            for (JsonNode path : paths) {
                if (!path.isTextual() && !path.isNull()) {
                    throw typeError("github_repo", "sparse_paths", path, "string");
                }
                unique.add(sparsePath(path.asText("")));
            }
            var result = repo.putArray("sparse_paths");
            unique.forEach(result::add);
        }
        return repo;
    }

    private static boolean gitUrl(String value) {
        if (value.contains("://")) {
            try {
                var uri = new URI(value.replace(" ", "%20"));
                if (uri.getScheme() == null || !SCHEMES.contains(uri.getScheme().toLowerCase(Locale.ROOT))
                        || uri.getRawAuthority() == null) {
                    return false;
                }
                String authority = uri.getRawAuthority();
                String host = authority.substring(authority.lastIndexOf('@') + 1);
                if (host.isEmpty() || host.contains("%20")) {
                    return false;
                }
                int port = host.lastIndexOf(':');
                return port < 0 || port < host.lastIndexOf(']') || host.substring(port + 1).matches("[0-9]*");
            } catch (URISyntaxException e) {
                return false;
            }
        }
        // SCP-style [user@]host:path. An @ in the path cannot be a user separator.
        int colon = value.indexOf(':');
        int at = value.indexOf('@');
        return !value.contains(" ") && colon > at + 1 && colon < value.length() - 1;
    }

    private static void validateRef(String ref) {
        if (ref.getBytes(UTF_8).length > 255) {
            throw new IllegalArgumentException("github_repo: ref must be at most 255 characters");
        }
        if (ref.chars().anyMatch(c -> c <= ' ' || c == 127 || "~^:?*[\\".indexOf(c) >= 0)) {
            throw new IllegalArgumentException("github_repo: ref must not contain spaces, control characters, or any of ~ ^ : ? * [ \\");
        }
        if (ref.contains("..") || ref.contains("@{") || ref.equals("@") || ref.startsWith("/")
                || ref.endsWith("/") || ref.contains("//") || ref.endsWith(".")) {
            throw new IllegalArgumentException(INVALID_REF);
        }
        for (String segment : ref.split("/")) {
            if (segment.startsWith(".") || segment.endsWith(".lock")) {
                throw new IllegalArgumentException(INVALID_REF);
            }
        }
    }

    private static String sparsePath(String raw) {
        if (raw.indexOf(0) >= 0 || raw.contains("\r") || raw.contains("\n")) {
            throw new IllegalArgumentException(INVALID_PATH + quote(raw) + " contains control characters");
        }
        String path = trim(raw).replace('\\', '/');
        if (path.isEmpty()) {
            throw new IllegalArgumentException(INVALID_PATH + "path must not be empty");
        }
        if (path.startsWith("/") || (path.length() >= 2 && path.charAt(1) == ':')) {
            throw new IllegalArgumentException(INVALID_PATH + quote(raw) + " must be a relative path");
        }
        int end = path.length();
        while (path.charAt(end - 1) == '/') {
            end--;
        }
        path = path.substring(0, end);
        for (String part : path.split("/")) {
            if (part.isEmpty() || part.equals(".") || part.equals("..")) {
                throw new IllegalArgumentException(INVALID_PATH + quote(raw)
                        + " contains disallowed path segment " + quote(part));
            }
            if (part.equals(".git")) {
                throw new IllegalArgumentException(INVALID_PATH + quote(raw) + " must not reference .git");
            }
        }
        return path;
    }

    private static ObjectNode directory(ObjectNode fields) {
        String path = text(fields, "local_directory", "local_path");
        String daemon = text(fields, "local_directory", "daemon_id");
        String label = text(fields, "local_directory", "label");
        String mode = text(fields, "local_directory", "execution_mode");
        if (path.isEmpty()) {
            throw new IllegalArgumentException("local_directory: local_path is required");
        }
        if (!path.startsWith("/") && !path.startsWith("\\\\") && !path.matches("(?s)[A-Za-z]:[/\\\\].*")) {
            throw new IllegalArgumentException("local_directory: local_path must be an absolute path");
        }
        if (daemon.isEmpty()) {
            throw new IllegalArgumentException("local_directory: daemon_id is required");
        }
        if (!mode.isEmpty() && !mode.equals("in_place") && !mode.equals("worktree")) {
            throw new IllegalArgumentException("local_directory: execution_mode must be \"in_place\" or \"worktree\", got "
                    + quote(mode));
        }
        var directory = JsonNodeFactory.instance.objectNode().put("local_path", path).put("daemon_id", daemon);
        if (!label.isEmpty()) {
            directory.put("label", label);
        }
        if (!mode.isEmpty()) {
            directory.put("execution_mode", mode);
        }
        return directory;
    }
}
