package ai.multica.server;

import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import jakarta.servlet.http.HttpServletResponseWrapper;
import java.io.IOException;
import java.net.URI;
import java.util.Arrays;
import java.util.EnumSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.stream.Stream;
import org.springframework.beans.factory.ObjectProvider;
import org.springframework.core.annotation.Order;
import org.springframework.core.env.Environment;
import org.springframework.http.server.PathContainer;
import org.springframework.stereotype.Component;
import org.springframework.web.bind.annotation.RequestMethod;
import org.springframework.web.filter.OncePerRequestFilter;
import org.springframework.web.servlet.mvc.method.annotation.RequestMappingHandlerMapping;

@Component
@Order(0)
class HttpBoundary extends OncePerRequestFilter {
    private static final String CSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "
            + "img-src 'self' https: data:; connect-src 'self' wss:; frame-ancestors 'none'; "
            + "object-src 'none'; base-uri 'self'; form-action 'self'";
    private static final Set<String> METHODS = Set.of("GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS");
    private static final Set<String> HEADERS = Set.of("accept", "authorization", "content-type", "idempotency-key",
            "if-match", "origin", "x-workspace-id", "x-workspace-slug", "x-request-id", "x-agent-id", "x-task-id",
            "x-csrf-token", "x-client-platform", "x-client-version", "x-client-os", "x-client-capabilities",
            "x-multica-plugin-installation");
    private static final String EXPOSED = "Etag, X-Request-Id, X-Comments-Truncated, X-Timeline-Truncated, "
            + "X-Active-Runs-Truncated, X-Agent-Tasks-Next-Cursor, X-Dashboard-History-Limit-Days";
    private final List<String> origins;
    private final String pluginHost;
    private final ObjectProvider<RequestMappingHandlerMapping> routes;

    HttpBoundary(Environment env, ObjectProvider<RequestMappingHandlerMapping> routes) {
        this.routes = routes;
        String frontend = env.getProperty("FRONTEND_ORIGIN", "");
        String configured = env.getProperty("CORS_ALLOWED_ORIGINS", "");
        var allowed = split(configured.isBlank() ? frontend : configured);
        origins = allowed.isEmpty() ? List.of("http://localhost:3000", "http://localhost:5173", "http://localhost:5174")
                : allowed.stream().map(o -> o.toLowerCase(Locale.ROOT)).toList();
        String plugin = authority(env.getProperty("MULTICA_PLUGIN_SURFACE_ORIGIN", ""));
        String app = env.getProperty("MULTICA_APP_URL", "");
        boolean shared = Stream.concat(origins.stream(),
                        Stream.of(env.getProperty("MULTICA_PUBLIC_URL", ""), app.isBlank() ? frontend : app))
                .map(HttpBoundary::authority).anyMatch(plugin::equalsIgnoreCase);
        pluginHost = shared ? "" : plugin;
    }

    private static String authority(String value) {
        try {
            URI uri = URI.create(value.strip().replaceFirst("/+$", ""));
            if (("http".equalsIgnoreCase(uri.getScheme()) || "https".equalsIgnoreCase(uri.getScheme()))
                    && uri.getHost() != null && uri.getRawUserInfo() == null && uri.getPath().isEmpty()
                    && uri.getQuery() == null && uri.getFragment() == null) {
                return uri.getRawAuthority();
            }
        } catch (IllegalArgumentException ignored) {
            // A malformed URL cannot be a dedicated origin.
        }
        return "";
    }

    private static List<String> split(String value) {
        return value == null ? List.of() : Arrays.stream(value.split(","))
                .map(String::strip).filter(s -> !s.isEmpty()).toList();
    }

    private boolean allowedOrigin(String origin) {
        String value = origin.toLowerCase(Locale.ROOT);
        for (String pattern : origins) {
            int star = pattern.indexOf('*');
            if (star < 0 ? value.equals(pattern) : value.length() >= pattern.length() - 1
                    && value.startsWith(pattern.substring(0, star)) && value.endsWith(pattern.substring(star + 1))) {
                return true;
            }
        }
        return false;
    }

    private static String canonicalHeader(String header) {
        var parts = header.toLowerCase(Locale.ROOT).split("-");
        for (int i = 0; i < parts.length; i++) {
            parts[i] = Character.toUpperCase(parts[i].charAt(0)) + parts[i].substring(1);
        }
        return String.join("-", parts);
    }

    // Spring supplies implicit HEAD and OPTIONS handlers. chi only accepts explicitly registered methods.
    private boolean explicitMethod(HttpServletRequest request, HttpServletResponse response) {
        var path = PathContainer.parsePath(request.getRequestURI());
        var allowed = EnumSet.noneOf(RequestMethod.class);
        for (var route : routes.getObject().getHandlerMethods().keySet()) {
            var patterns = route.getPathPatternsCondition();
            if (patterns != null && patterns.getPatterns().stream().anyMatch(pattern -> pattern.matches(path))) {
                allowed.addAll(route.getMethodsCondition().getMethods());
            }
        }
        if (allowed.isEmpty() || allowed.contains(RequestMethod.valueOf(request.getMethod()))) {
            return true;
        }
        response.setStatus(405);
        allowed.forEach(method -> response.addHeader("Allow", method.name()));
        return false;
    }

    @Override
    protected void doFilterInternal(HttpServletRequest request, HttpServletResponse response, FilterChain chain)
            throws ServletException, IOException {
        if (!pluginHost.isEmpty() && pluginHost.equalsIgnoreCase(request.getHeader("Host"))) {
            response.setStatus(404);
            response.setContentType("text/plain; charset=utf-8");
            response.setHeader("X-Content-Type-Options", "nosniff");
            response.getWriter().write("404 page not found\n");
            return;
        }
        response.setHeader("Content-Security-Policy", CSP);
        response.addHeader("Vary", "Origin");
        String origin = request.getHeader("Origin");
        String method = request.getHeader("Access-Control-Request-Method");
        boolean preflight = request.getMethod().equals("OPTIONS") && origin != null && method != null && !method.isEmpty();
        if (preflight) {
            response.addHeader("Vary", "Access-Control-Request-Method");
            response.addHeader("Vary", "Access-Control-Request-Headers");
        }
        String verb = preflight ? method.toUpperCase(Locale.ROOT) : request.getMethod();
        if (origin != null && allowedOrigin(origin) && METHODS.contains(verb)) {
            if (preflight) {
                var headers = split(request.getHeader("Access-Control-Request-Headers"));
                if (headers.stream().anyMatch(name -> !HEADERS.contains(name.toLowerCase(Locale.ROOT)))) {
                    return;
                }
                response.setHeader("Access-Control-Allow-Methods", verb);
                if (!headers.isEmpty()) {
                    response.setHeader("Access-Control-Allow-Headers",
                            String.join(", ", headers.stream().map(HttpBoundary::canonicalHeader).toList()));
                }
                response.setHeader("Access-Control-Max-Age", "300");
            } else {
                response.setHeader("Access-Control-Expose-Headers", EXPOSED);
            }
            response.setHeader("Access-Control-Allow-Origin", origins.contains("*") ? "*" : origin);
            response.setHeader("Access-Control-Allow-Credentials", "true");
        }
        // chi terminates every preflight with 200. Disallowed requests get no allow headers.
        if (preflight) {
            return;
        }
        boolean options = request.getMethod().equals("OPTIONS");
        if ((options || request.getMethod().equals("HEAD")) && !explicitMethod(request, response)) {
            return;
        }
        if (options) {
            // Prevent HttpServlet.doOptions from appending a servlet-wide Allow list after dispatch.
            response = new HttpServletResponseWrapper(response) {
                @Override
                public boolean containsHeader(String name) {
                    return "Allow".equalsIgnoreCase(name) || super.containsHeader(name);
                }
            };
        }
        chain.doFilter(request, response);
    }
}
