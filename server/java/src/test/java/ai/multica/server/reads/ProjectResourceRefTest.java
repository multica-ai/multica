package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import org.junit.jupiter.api.Test;

class ProjectResourceRefTest {
    private final ObjectMapper json = new ObjectMapper();

    @Test
    void acceptsRemoteGitUrlsAndRejectsMalformedShorthand() {
        for (String url : List.of("https://example.test/user/repo", "http://example.test/user/repo.git",
                "ssh://git@example.test:22/group/sub/repo.git", "git@example.test:org/repo.git",
                "git://example.test/repo", "example.test:path")) {
            var repo = ProjectResourceRef.normalize("github_repo", json.createObjectNode().put("url", url));
            assertThat(repo.required("url").asText()).isEqualTo(url);
        }
        for (String url : List.of("not-a-url", "example.test/a", "https://", "git@example.test", "git@:foo",
                "git@example.test:", "ftp://example.test/repo", "file:///repo", "not a url",
                "example.test:org/repo@branch", "foo:bar@baz", ":foo/bar")) {
            assertThatThrownBy(() -> ProjectResourceRef.normalize("github_repo", json.createObjectNode().put("url", url)))
                    .isInstanceOf(IllegalArgumentException.class).hasMessageContaining("github_repo: url");
        }
    }

    @Test
    void rejectsInvalidRefsAndCountsTheirUtf8Bytes() {
        var repo = json.createObjectNode().put("url", "https://example.test/org/repo");
        for (String ref : List.of("bad ref", "main..branch", "a@{b", "@", "/bad", "x/", "x//y", "x.",
                "y/.start", "feature/x.lock", "a~3", "b:c", "bad\\ref", "x\u007f", "x?y", "界".repeat(86))) {
            assertThatThrownBy(() -> ProjectResourceRef.normalize("github_repo", repo.put("ref", ref)))
                    .isInstanceOf(IllegalArgumentException.class).hasMessageStartingWith("github_repo: ref");
        }
        for (String ref : List.of("main", "release/2026-09", "refs/tags/v3.0", "a".repeat(40), "界".repeat(85))) {
            assertThat(ProjectResourceRef.normalize("github_repo", repo.put("ref", ref)).required("ref").asText())
                    .isEqualTo(ref);
        }
    }

    @Test
    void sparsePathsMustBePortableAndRepositoryRelative() {
        for (String path : List.of(" ", "a\nb", "a\rb", "/src", "\\share", "c:\\src", "..", "a/../b",
                "x/./b", "x//b", "x/.git/z")) {
            var repo = json.createObjectNode().put("url", "https://example.test/org/repo");
            repo.putArray("sparse_paths").add(path);
            assertThatThrownBy(() -> ProjectResourceRef.normalize("github_repo", repo))
                    .isInstanceOf(IllegalArgumentException.class)
                    .hasMessageStartingWith("github_repo: invalid sparse checkout path");
        }
    }

    @Test
    void acceptsAbsoluteWindowsAndUnixPathsAndChecksExecutionMode() {
        var local = json.createObjectNode().put("daemon_id", "machine");
        for (String path : List.of("/", "/work/project", "C:\\code\\repo", "d:/folder", "\\\\server\\share")) {
            assertThat(ProjectResourceRef.normalize("local_directory", local.put("local_path", path))
                    .required("local_path").asText()).isEqualTo(path);
        }
        for (String path : List.of("", "  ", "work/my-game", "./relative", "../relative", "~/work", "C:rel", "C:")) {
            assertThatThrownBy(() -> ProjectResourceRef.normalize("local_directory", local.put("local_path", path)))
                    .hasMessageStartingWith("local_directory: local_path");
        }
        local.put("local_path", "/repo").put("execution_mode", "unknown");
        assertThatThrownBy(() -> ProjectResourceRef.normalize("local_directory", local))
                .hasMessage("local_directory: execution_mode must be \"in_place\" or \"worktree\", got \"unknown\"");
        local.put("execution_mode", " in_place ").put("daemon_id", "   ");
        assertThatThrownBy(() -> ProjectResourceRef.normalize("local_directory", local))
                .hasMessage("local_directory: daemon_id is required");
    }
}
