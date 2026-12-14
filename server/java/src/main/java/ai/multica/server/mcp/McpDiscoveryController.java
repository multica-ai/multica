package ai.multica.server.mcp;

import ai.multica.server.auth.NoSessionRequired;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.nio.charset.StandardCharsets;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.HttpHeaders;
import org.springframework.http.HttpStatus;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestMethod;
import org.springframework.web.bind.annotation.ResponseStatus;
import org.springframework.web.bind.annotation.RestController;
import org.springframework.web.util.HtmlUtils;

@RestController
@NoSessionRequired
class McpDiscoveryController {
    private static final String RESOURCE = "/.well-known/oauth-protected-resource/{*suffix}";
    private static final String AUTHORIZATION_SERVER = "/.well-known/oauth-authorization-server";
    private static final String OPENID_CONFIGURATION = "/.well-known/openid-configuration";
    private static final String AUTHORIZE = "/oauth/authorize";
    private static final List<String> SCOPES = List.of("mcp:read", "mcp:write");
    private final String publicUrl;
    private final String appUrl;

    McpDiscoveryController(@Value("${MULTICA_PUBLIC_URL:}") String publicUrl,
                           @Value("${MULTICA_APP_URL:}") String appUrl,
                           @Value("${FRONTEND_ORIGIN:}") String frontendOrigin) {
        this.publicUrl = trimUrl(publicUrl);
        String app = trimUrl(appUrl);
        this.appUrl = app.isEmpty() ? trimUrl(frontendOrigin) : app;
    }

    @GetMapping(RESOURCE)
    Map<String, Object> resource(@PathVariable String suffix, HttpServletRequest request, HttpServletResponse response) {
        publicCors(response);
        String issuer = issuer(request);
        String path = trimUrl(suffix);
        return new TreeMap<>(Map.of(
                "authorization_servers", List.of(issuer),
                "bearer_methods_supported", List.of("header"),
                "resource", issuer + (path.isEmpty() ? "/mcp" : path),
                "scopes_supported", SCOPES));
    }

    @GetMapping({AUTHORIZATION_SERVER, OPENID_CONFIGURATION})
    Map<String, Object> server(HttpServletRequest request, HttpServletResponse response) {
        publicCors(response);
        String issuer = issuer(request);
        var metadata = new TreeMap<String, Object>();
        metadata.put("issuer", issuer);
        metadata.put("authorization_endpoint", issuer + AUTHORIZE);
        metadata.put("token_endpoint", issuer + "/oauth/token");
        metadata.put("registration_endpoint", issuer + "/oauth/register");
        metadata.put("revocation_endpoint", issuer + "/oauth/revoke");
        metadata.put("response_types_supported", List.of("code"));
        metadata.put("grant_types_supported", List.of("authorization_code", "refresh_token"));
        metadata.put("code_challenge_methods_supported", List.of("S256"));
        metadata.put("token_endpoint_auth_methods_supported", List.of("none", "client_secret_post", "client_secret_basic"));
        metadata.put("scopes_supported", SCOPES);
        metadata.put("authorization_response_iss_parameter_supported", true);
        return metadata;
    }

    @GetMapping(AUTHORIZE)
    ResponseEntity<?> authorize(HttpServletRequest request, HttpServletResponse response) {
        publicCors(response);
        if (appUrl.isEmpty() || appUrl.equalsIgnoreCase(issuer(request))) {
            return ResponseEntity.status(HttpStatus.NOT_FOUND)
                    .body(Map.of("error", "oauth authorize page is served by the web app"));
        }
        // Preserve the raw query, including repeated values and the exact encoding of OAuth state.
        String query = request.getQueryString();
        String target = appUrl + AUTHORIZE + (query == null || query.isEmpty() ? "" : "?" + query);
        String link = HtmlUtils.htmlEscape(target, StandardCharsets.UTF_8.name()).replace("&quot;", "&#34;");
        return ResponseEntity.status(HttpStatus.FOUND)
                .header(HttpHeaders.CACHE_CONTROL, "no-store")
                .header(HttpHeaders.LOCATION, asciiLocation(target))
                .contentType(new MediaType("text", "html", StandardCharsets.UTF_8))
                .body("<a href=\"" + link + "\">Found</a>.\n\n");
    }

    @RequestMapping(path = {RESOURCE, AUTHORIZATION_SERVER, OPENID_CONFIGURATION}, method = RequestMethod.OPTIONS)
    @ResponseStatus(HttpStatus.NO_CONTENT)
    void options(HttpServletResponse response) {
        publicCors(response);
    }

    private String issuer(HttpServletRequest request) {
        if (!publicUrl.isEmpty()) {
            return publicUrl;
        }
        String scheme = first(request.getHeader("X-Forwarded-Proto"));
        if (!scheme.equals("https") && !scheme.equals("http")) {
            scheme = request.isSecure() ? "https" : "http";
        }
        String host = first(request.getHeader("X-Forwarded-Host"));
        if (host.isEmpty()) {
            String header = request.getHeader(HttpHeaders.HOST);
            host = header == null ? "" : header.strip();
        }
        return host.isEmpty() ? "" : scheme + "://" + host;
    }

    private static String first(String header) {
        return header == null ? "" : header.split(",", 2)[0].strip();
    }

    private static String trimUrl(String value) {
        return value.strip().replaceFirst("/+$", "");
    }

    private static String asciiLocation(String target) {
        StringBuilder result = new StringBuilder(target.length());
        for (byte b : target.getBytes(StandardCharsets.UTF_8)) {
            if (b < 0) {
                result.append('%').append(HexFormat.of().toHexDigits(b));
            } else {
                result.append((char) b);
            }
        }
        return result.toString();
    }

    private static void publicCors(HttpServletResponse response) {
        response.setHeader(HttpHeaders.ACCESS_CONTROL_ALLOW_ORIGIN, "*");
        response.setHeader(HttpHeaders.ACCESS_CONTROL_ALLOW_METHODS, "GET, POST, OPTIONS");
        response.setHeader(HttpHeaders.ACCESS_CONTROL_ALLOW_HEADERS, "Authorization, Content-Type, Accept, MCP-Protocol-Version");
        response.setHeader(HttpHeaders.ACCESS_CONTROL_EXPOSE_HEADERS, "WWW-Authenticate");
    }
}
