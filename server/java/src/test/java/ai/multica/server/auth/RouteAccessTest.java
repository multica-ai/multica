package ai.multica.server.auth;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.request;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.ServerApplication;
import java.net.URI;
import java.util.Set;
import java.util.TreeSet;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.autoconfigure.web.servlet.error.BasicErrorController;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.HttpMethod;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.mock.web.MockHttpServletResponse;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.web.method.HandlerMethod;
import org.springframework.web.servlet.mvc.method.annotation.RequestMappingHandlerMapping;

@SpringBootTest(properties = {"JWT_SECRET=local-synthetic-route-test", "REDIS_URL=", "MULTICA_CLOUD_URL="})
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
class RouteAccessTest {
    private static final Set<String> PUBLIC = Set.of(
            "GET /health", "GET /readyz", "GET /healthz", "GET /api/config",
            "GET /api/share-links/{code}", "GET /api/site/star", "POST /api/site/star/turns",
            "POST /api/contact-sales", "POST /auth/logout", "POST /auth/send-code", "POST /auth/verify-code",
            "POST /auth/google", "GET /oauth/authorize", "GET /.well-known/oauth-authorization-server",
            "GET /.well-known/openid-configuration", "GET /.well-known/oauth-protected-resource/{*suffix}",
            "OPTIONS /.well-known/oauth-authorization-server", "OPTIONS /.well-known/openid-configuration",
            "OPTIONS /.well-known/oauth-protected-resource/{*suffix}", "POST /internal/dispatch");

    @Autowired RequestMappingHandlerMapping mapping;
    @Autowired MockMvc mvc;
    @Autowired Authentication authentication;

    @Test
    void aNewHandlerInTheApplicationRootPackageIsProtectedByDefault() throws Exception {
        var handler = new HandlerMethod(new ServerApplication(), ServerApplication.class.getMethod("main", String[].class));
        var response = new MockHttpServletResponse();
        assertThat(authentication.preHandle(new MockHttpServletRequest("GET", "/"), response, handler)).isFalse();
        assertThat(response.getStatus()).isEqualTo(401);
    }

    @Test
    void everyApplicationMappingOutsideTheExplicitExceptionsRequiresCredentials() throws Exception {
        var exceptions = new TreeSet<String>();
        var protectedRoutes = new TreeSet<String>();
        for (var route : mapping.getHandlerMethods().entrySet()) {
            var method = route.getValue();
            if (BasicErrorController.class.isAssignableFrom(method.getBeanType())) {
                continue;
            }
            boolean anonymous = method.getBeanType().isAnnotationPresent(NoSessionRequired.class)
                    || method.hasMethodAnnotation(NoSessionRequired.class);
            var verbs = route.getKey().getMethodsCondition().getMethods();
            assertThat(verbs).as("explicit method for %s", method).isNotEmpty();
            for (var verb : verbs) {
                for (String pattern : route.getKey().getPatternValues()) {
                    String key = verb + " " + pattern;
                    if (anonymous) {
                        exceptions.add(key);
                        continue;
                    }
                    protectedRoutes.add(key);
                    var target = URI.create(pattern.replaceAll("\\{[^}]+}", UUID.randomUUID().toString()));
                    mvc.perform(request(HttpMethod.valueOf(verb.name()), target)
                            .header("X-User-ID", UUID.randomUUID()).header("X-Actor-Source", "task_token")
                            .header("X-Workspace-ID", UUID.randomUUID())).andExpect(status().isUnauthorized());
                }
            }
        }
        assertThat(exceptions).containsExactlyInAnyOrderElementsOf(PUBLIC);
        assertThat(protectedRoutes).contains("GET /api/me", "POST /api/cli-token", "POST /api/tokens");
    }
}
