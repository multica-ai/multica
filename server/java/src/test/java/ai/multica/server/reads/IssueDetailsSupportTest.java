package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.verifyNoInteractions;
import static org.mockito.Mockito.when;

import ai.multica.server.auth.CloudFrontCookies;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.reads.IssueDetailsMarkdown.Change;
import ai.multica.server.reads.IssueDetailsSource.Attachment;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.springframework.mock.env.MockEnvironment;
import org.springframework.mock.web.MockHttpServletRequest;

class IssueDetailsSupportTest {
    @Test
    void attachmentClonesPreserveCommentsWhileDescriptionChangesTrackTheDisplayedReference() {
        String original = UUID.randomUUID().toString();
        String clone = UUID.randomUUID().toString();
        String id = UUID.randomUUID().toString();
        var markdown = new IssueDetailsMarkdown(
                List.of(new Attachment(clone, original, "issue", id, "note.txt", "text/plain", 3, "")),
                List.of(new Attachment(original, null, "issue", id, "note.txt", "text/plain", 3, "")));
        String oldLink = "!file[note.txt](/api/attachments/" + clone + "/download)";
        String liveLink = "!file[note.txt](https://api.example.test/api/attachments/" + original + "/download?preview=1)";
        assertThat(markdown.project(oldLink, true)).isEqualTo(markdown.project(liveLink, true));
        var before = markdown.project("Body\r\n\r\n" + oldLink + "\r\n\r\nNext", false);
        assertThat(before.body()).isEqualTo("Body\n\nNext");
        var after = markdown.project("Body\n\n" + liveLink.replace("note.txt", "new.txt") + "\n\nNext", false);
        assertThat(IssueDetailsMarkdown.changes(before.references(), after.references()))
                .containsExactly(new Change("replaced", original, "new.txt", "note.txt"));
        assertThat(IssueDetailsMarkdown.changes(before.references(), List.of()))
                .containsExactly(new Change("removed", original, "note.txt", null));
        assertThat(IssueDetailsMarkdown.changes(List.of(), after.references()))
                .containsExactly(new Change("added", original, "new.txt", null));
        assertThat(markdown.project("[external](https://example.test/file)", false).references()).isEmpty();
    }

    @Test
    void attachmentPolicyKeepsStableLinksAndRefusesIncompleteSigners() {
        assertThat(IssueDetailsAttachments.durable("https://cdn.example.test/a.png")).isTrue();
        for (String url : List.of("/uploads/a", "https://cdn.example.test/a?Expires=123",
                "https://cdn.example.test/a?X-Amz-Signature=1", "https://example.test/a?%53ignature=test")) {
            assertThat(IssueDetailsAttachments.durable(url)).isFalse();
        }
        var env = new MockEnvironment().withProperty("CLOUDFRONT_KEY_PAIR_ID", "local-test")
                .withProperty("ATTACHMENT_DOWNLOAD_URL_TTL", "1h15m");
        var signer = mock(CloudFrontCookies.class);
        var files = new IssueDetailsAttachments(null, signer, env);
        String raw = "https://cdn.example.test/a.png";
        assertThatThrownBy(() -> files.download(raw, "/download", false))
                .isInstanceOf(IssueDetailsAttachments.SigningUnavailable.class);
        when(signer.enabled()).thenReturn(true);
        assertThat(files.download(raw, "/download", true)).isEqualTo("/download");
        var expiry = ArgumentCaptor.forClass(Instant.class);
        when(signer.signedUrl(any(), expiry.capture())).thenReturn("signed");
        Instant start = Instant.now();
        assertThat(files.download(raw, "/download", false)).isEqualTo("signed");
        assertThat(expiry.getValue()).isBetween(start.plusSeconds(4500), Instant.now().plusSeconds(4500));
    }

    @Test
    @SuppressWarnings("unchecked")
    void onlyAuthenticatedTasksFlushLiveDescriptionsAndNeverTrustCallerIdentityHeaders() throws Exception {
        var client = mock(HttpClient.class);
        var env = new MockEnvironment().withProperty("COLLAB_INTERNAL_URL", "http://collab.example.test/instance/")
                .withProperty("COLLAB_SECRET", "fixture").withProperty("FF_ISSUE_DESCRIPTION_LIVE", "true");
        var service = new IssueDetailsCollaboration(env, client);
        var request = new MockHttpServletRequest("GET", "/api/issues/ABC-1");
        request.addHeader("X-Actor-Source", "task_token");
        UUID issue = UUID.randomUUID();
        assertThat(service.flush(request, issue)).isFalse();
        verifyNoInteractions(client);
        request.setAttribute(TaskActor.ATTRIBUTE, new TaskActor(UUID.randomUUID(), UUID.randomUUID(),
                UUID.randomUUID(), UUID.randomUUID(), null, null, null));
        var response = (HttpResponse<byte[]>) mock(HttpResponse.class);
        when(response.statusCode()).thenReturn(200, 502, 200, 404, 200);
        when(response.body()).thenReturn("{}".getBytes(java.nio.charset.StandardCharsets.UTF_8));
        var call = ArgumentCaptor.forClass(HttpRequest.class);
        when(client.<byte[]>send(call.capture(), any())).thenReturn(response);
        assertThat(service.flush(request, issue)).isTrue();
        assertThat(call.getValue().method()).isEqualTo("POST");
        assertThat(call.getValue().uri().getPath()).isEqualTo("/instance/internal/documents/issue:" + issue + "/flush");
        assertThat(call.getValue().timeout()).contains(Duration.ofSeconds(2));
        assertThat(call.getValue().headers().firstValue("X-Collab-Secret")).contains("fixture");
        assertThat(service.flush(request, issue)).isFalse();
        env.setProperty("FF_ISSUE_DESCRIPTION_LIVE", "0%");
        assertThat(new IssueDetailsCollaboration(env, client).flush(request, issue)).isFalse();
        env.setProperty("FF_ISSUE_DESCRIPTION_LIVE", "100%");
        assertThat(new IssueDetailsCollaboration(env, client).flush(request, issue)).isTrue();
        assertThat(new IssueDetailsCollaboration(env, client).flush(request, issue)).isTrue();
        var missing = new MockEnvironment().withProperty("COLLAB_INTERNAL_URL", "http://collab.example.test/")
                .withProperty("COLLAB_SECRET", "fixture")
                .withProperty("MULTICA_FEATURE_FLAGS_FILE", "missing-" + UUID.randomUUID() + ".yaml");
        assertThatThrownBy(() -> new IssueDetailsCollaboration(missing, client).flush(request, issue))
                .isInstanceOf(IssueDetailsCollaboration.ConfigurationUnavailable.class);
        missing.setProperty("FF_ISSUE_DESCRIPTION_LIVE", "true");
        assertThat(new IssueDetailsCollaboration(missing, client).flush(request, issue)).isTrue();
    }
}
