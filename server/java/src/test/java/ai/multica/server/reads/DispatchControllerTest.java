package ai.multica.server.reads;

import static org.mockito.Mockito.*;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.PropertyNamingStrategies;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.util.HexFormat;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.junit.jupiter.api.Test;
import org.springframework.http.ResponseEntity;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;

class DispatchControllerTest {
    private static final String KEY = "ab".repeat(32);
    private final WorkspaceReads workspaces = mock(WorkspaceReads.class);
    private final ObjectMapper mapper = new ObjectMapper().setPropertyNamingStrategy(PropertyNamingStrategies.SNAKE_CASE);

    @Test
    void rejectsUnsignedStaleOrIncompleteReadsBeforeQueries() throws Exception {
        var controller = new DispatchController(KEY, mapper, workspaces, mock(LabelReads.class),
                mock(InvitationReads.class), mock(WorkspaceInvitationReads.class), mock(IssueActivityReads.class),
                mock(IssueViewReads.class), mock(ProjectReads.class), mock(MemberReads.class),
                mock(DocReads.class), mock(ProjectProgress.class), mock(IssueStatusReads.class),
                mock(IssueWorkflowReads.class), mock(NotificationPreferences.class), false);
        var mvc = MockMvcBuilders.standaloneSetup(controller).build();
        long now = Instant.now().getEpochSecond();
        String body = """
                {"operation":"workspaces","issued_at":%d,"context":{
                "user_id":"1aeb5685-24a0-410f-b149-7b3ac30826da","hidden_project_ids":[]}}
                """;
        String valid = body.formatted(now);
        String signature = sign(valid);
        var endpoint = "/internal/dispatch";
        mvc.perform(post(endpoint).content(valid)).andExpect(status().isForbidden());
        mvc.perform(post(endpoint).content(valid + " ").header("X-Multica-Signature", signature))
                .andExpect(status().isForbidden());
        String stale = body.formatted(now - 300);
        mvc.perform(post(endpoint).content(stale).header("X-Multica-Signature", sign(stale)))
                .andExpect(status().isForbidden());
        String incomplete = valid.replace("[]", "null");
        mvc.perform(post(endpoint).content(incomplete).header("X-Multica-Signature", sign(incomplete)))
                .andExpect(status().isBadRequest());
        String missingScope = valid.replace("workspaces", "issue-views");
        mvc.perform(post(endpoint).content(missingScope).header("X-Multica-Signature", sign(missingScope)))
                .andExpect(status().isForbidden());
        mvc.perform(post(endpoint).content(valid).header("X-Multica-Signature", signature)
                .with(req -> { req.setRemoteAddr("192.0.2.1"); return req; })).andExpect(status().isForbidden());
        verifyNoInteractions(workspaces);
        doReturn(ResponseEntity.ok().build()).when(workspaces).list(any());
        mvc.perform(post(endpoint).content(valid).header("X-Multica-Signature", signature)).andExpect(status().isOk());
        verify(workspaces).list(any());
    }

    @Test
    void requiresAnExplicitOptInAndRejectsRepeatedWrites() throws Exception {
        var preferences = mock(NotificationPreferences.class);
        doReturn(ResponseEntity.ok().build()).when(preferences).patch(any(), any());
        String body = """
                {"operation":"patch-preferences","issued_at":%d,"nonce":"59de9eea-226b-460c-b96f-0249ee25b535",
                "body":"e30=","context":{"role":"member","workspace_id":"df25f895-f096-41c9-853d-eccf28069cf7",
                "user_id":"1aeb5685-24a0-410f-b149-7b3ac30826da","hidden_project_ids":[]}}
                """.formatted(Instant.now().getEpochSecond());
        for (boolean enabled : new boolean[]{false, true}) {
            var controller = new DispatchController(KEY, mapper, workspaces, mock(LabelReads.class),
                    mock(InvitationReads.class), mock(WorkspaceInvitationReads.class), mock(IssueActivityReads.class),
                    mock(IssueViewReads.class), mock(ProjectReads.class), mock(MemberReads.class),
                    mock(DocReads.class), mock(ProjectProgress.class), mock(IssueStatusReads.class),
                    mock(IssueWorkflowReads.class), preferences, enabled);
            var mvc = MockMvcBuilders.standaloneSetup(controller).build();
            String url = "/internal/dispatch";
            mvc.perform(post(url).content(body).header("X-Multica-Signature", sign(body)))
                    .andExpect(enabled ? status().isOk() : status().isForbidden());
            mvc.perform(post(url).content(body).header("X-Multica-Signature", sign(body)))
                    .andExpect(status().isForbidden());
        }
        verify(preferences, times(1)).patch(any(), eq("{}".getBytes(StandardCharsets.UTF_8)));
    }

    private static String sign(String body) throws Exception {
        Mac mac = Mac.getInstance("HmacSHA256");
        mac.init(new SecretKeySpec(HexFormat.of().parseHex(KEY), "HmacSHA256"));
        return HexFormat.of().formatHex(mac.doFinal(body.getBytes(StandardCharsets.UTF_8)));
    }
}
