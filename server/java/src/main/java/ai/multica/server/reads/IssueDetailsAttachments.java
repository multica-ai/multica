package ai.multica.server.reads;

import static java.util.stream.Collectors.groupingBy;

import ai.multica.server.GoDuration;
import ai.multica.server.auth.CloudFrontCookies;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import jakarta.servlet.http.HttpServletRequest;
import java.net.URI;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.time.Instant;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.core.env.Environment;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueDetailsAttachments {
    static final SqlcQueries FILES = SqlcQueries.load("attachment.sql");
    private static final String LIST = FILES.statement("ListAttachmentsByIssue", "issue_id", "workspace_id");
    private static final String COMMENTS = FILES.statement("ListAttachmentsByCommentIDs", "comment_ids", "workspace_id");
    private static final String ORIGINS = IssueDetailsSource.COMMENTS.statement("ListCommentOriginsForIssue");
    private static final Pattern STABLE = Pattern.compile("(?U)(?:^|,)\\s*stable_attachment_urls\\s*(?:,|$)");
    private static final Set<String> SIGNATURE = Set.of(
            "Signature", "X-Amz-Signature", "Key-Pair-Id", "Expires", "X-Amz-Expires");
    private final JdbcClient jdbc;
    private final CloudFrontCookies signer;
    private final boolean local;
    private final boolean cdn;
    private final boolean signing;
    private final String base;
    private final Duration ttl;

    IssueDetailsAttachments(JdbcClient jdbc, CloudFrontCookies signer, Environment env) {
        this.jdbc = jdbc;
        this.signer = signer;
        local = env.getProperty("S3_BUCKET", "").isEmpty();
        cdn = !env.getProperty("CLOUDFRONT_DOMAIN", "").isEmpty();
        signing = !env.getProperty("CLOUDFRONT_KEY_PAIR_ID", "").isEmpty();
        base = env.getProperty("MULTICA_PUBLIC_URL", "").strip().replaceFirst("/+$", "");
        ttl = lifetime(env.getProperty("ATTACHMENT_DOWNLOAD_URL_TTL", ""));
    }

    static final class SigningUnavailable extends RuntimeException {}

    record File(UUID id, UUID workspaceId, UUID issueId, UUID commentId, UUID chatSessionId,
                UUID chatMessageId, String uploaderType, UUID uploaderId, String filename, String url,
                String downloadUrl, String markdownUrl, String contentType, long sizeBytes, String createdAt,
                @JsonInclude(JsonInclude.Include.NON_NULL) Integer width,
                @JsonInclude(JsonInclude.Include.NON_NULL) Integer height,
                @JsonInclude(JsonInclude.Include.NON_NULL) String thumbnailUrl) {}

    private record Origin(String commentAuthorType, UUID commentAuthorId, String commentCreatedAt) {}
    private record Entry(@JsonUnwrapped File file, @JsonUnwrapped Origin origin) {}

    ResponseEntity<?> inventory(ReadContext ctx, UUID issue, String capabilities) {
        try {
            var files = readFiles(byIssue(ctx, issue), capabilities);
            var ids = files.stream().map(File::commentId).filter(Objects::nonNull).distinct().toArray();
            if (ids.length == 0) {
                return ResponseEntity.ok(files);
            }
            var origins = new HashMap<UUID, Origin>();
            jdbc.sql(ORIGINS).param("workspace_id", ctx.workspaceId()).param("issue_id", issue)
                    .param("ids", new SqlArrayValue("uuid", ids)).query(rs -> {
                        origins.put(rs.getObject("id", UUID.class), new Origin(rs.getString("author_type"),
                                rs.getObject("author_id", UUID.class), ReadContext.timestamp(rs.getTimestamp("created_at"))));
                    });
            return ResponseEntity.ok(files.stream().map(file -> new Entry(file, origins.get(file.commentId()))).toList());
        } catch (SigningUnavailable e) {
            return ResponseEntity.status(503).body(Map.of("error", "attachment signing unavailable"));
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to list attachments"));
        }
    }

    private JdbcClient.StatementSpec byIssue(ReadContext ctx, UUID issue) {
        return jdbc.sql(LIST).param("workspace_id", ctx.workspaceId()).param("issue_id", issue);
    }

    List<File> list(ReadContext ctx, UUID issue, String capabilities) {
        return embeddedFiles(byIssue(ctx, issue), capabilities);
    }

    Map<UUID, List<File>> byComments(ReadContext ctx, List<UUID> ids, HttpServletRequest request) {
        if (ids.isEmpty()) {
            return Map.of();
        }
        var query = jdbc.sql(COMMENTS).param("workspace_id", ctx.workspaceId())
                .param("comment_ids", new SqlArrayValue("uuid", ids.toArray()));
        return embeddedFiles(query, request.getHeader("X-Client-Capabilities")).stream().collect(groupingBy(File::commentId));
    }

    private List<File> embeddedFiles(JdbcClient.StatementSpec query, String capabilities) {
        try {
            return readFiles(query, capabilities);
        } catch (DataAccessException e) {
            return List.of();
        }
    }

    private List<File> readFiles(JdbcClient.StatementSpec query, String capabilities) {
        boolean stable = capabilities != null && STABLE.matcher(capabilities).find();
        return query.query((rs, n) -> {
            UUID id = rs.getObject("id", UUID.class);
            String path = "/api/attachments/" + id;
            String raw = rs.getString("url");
            String download = download(raw, path + "/download", stable);
            String markdown = !local && cdn && !signing && durable(raw) ? raw : base + path + "/download";
            String type = rs.getString("content_type");
            long size = rs.getLong("size_bytes");
            Integer width = rs.getObject("width", Integer.class);
            Integer height = rs.getObject("height", Integer.class);
            if (width == null || height == null) {
                width = height = null;
            }
            return new File(id, rs.getObject("workspace_id", UUID.class), rs.getObject("issue_id", UUID.class),
                    rs.getObject("comment_id", UUID.class),
                    rs.getObject("chat_session_id", UUID.class), rs.getObject("chat_message_id", UUID.class),
                    rs.getString("uploader_type"), rs.getObject("uploader_id", UUID.class), rs.getString("filename"),
                    local ? markdown : raw, download, markdown, type, size, ReadContext.timestamp(rs.getTimestamp("created_at")),
                    width, height, thumbnail(raw, type, size, width, height) ? path + "/thumbnail" : null);
        }).list();
    }

    String download(String raw, String path, boolean stable) {
        if (!signing) {
            return path;
        }
        if (!signer.enabled()) {
            throw new SigningUnavailable();
        }
        if (stable) {
            return path;
        }
        String url = signer.signedUrl(raw, Instant.now().plus(ttl));
        if (url == null) {
            throw new SigningUnavailable();
        }
        return url;
    }

    static boolean durable(String raw) {
        try {
            URI uri = URI.create(raw);
            if (uri.getHost() == null || !("https".equalsIgnoreCase(uri.getScheme()) || "http".equalsIgnoreCase(uri.getScheme()))) {
                return false;
            }
            if (uri.getRawQuery() != null) {
                for (String pair : uri.getRawQuery().split("&")) {
                    int at = pair.indexOf('=');
                    if (at > 0 && at + 1 < pair.length()
                            && SIGNATURE.contains(URLDecoder.decode(pair.substring(0, at), StandardCharsets.UTF_8))) {
                        return false;
                    }
                }
            }
            return true;
        } catch (IllegalArgumentException e) {
            return false;
        }
    }

    private static boolean thumbnail(String raw, String type, long size, Integer width, Integer height) {
        int dot = raw.lastIndexOf('.');
        return dot > raw.lastIndexOf('/') && size <= (64L << 20)
                && Set.of(".jpg", ".jpeg", ".png", ".webp").contains(raw.substring(dot).toLowerCase(Locale.ROOT))
                && Set.of("image/jpeg", "image/png", "image/webp").contains(type)
                && (size >= (512L << 10) || width != null && (long) width * height >= 4_000_000L);
    }

    private static Duration lifetime(String raw) {
        try {
            long nanos = GoDuration.nanos(raw.startsWith("+") ? raw.substring(1) : raw);
            if (nanos > 0) {
                return Duration.ofNanos(nanos);
            }
        } catch (ArithmeticException | NumberFormatException ignored) {
            // Invalid or nonpositive TTLs use the server default.
        }
        return Duration.ofMinutes(30);
    }
}
