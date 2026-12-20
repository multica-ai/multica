// @vitest-environment node
import { describe, it, expect } from "vitest";
import { githubRepoWebUrl, repoShortLabel, midTruncate } from "./github-url";

describe("repoShortLabel", () => {
  it("extracts owner/repo from an https URL", () => {
    expect(repoShortLabel("https://github.com/octocat/hello-world")).toBe(
      "octocat/hello-world",
    );
  });

  it("ignores extra path segments after owner/repo", () => {
    expect(
      repoShortLabel("https://github.com/octocat/hello-world/tree/main"),
    ).toBe("octocat/hello-world");
  });

  it("strips a trailing .git suffix", () => {
    expect(repoShortLabel("https://github.com/octocat/hello-world.git")).toBe(
      "octocat/hello-world",
    );
  });

  it("handles the www.github.com host", () => {
    expect(repoShortLabel("https://www.github.com/octocat/hello-world")).toBe(
      "octocat/hello-world",
    );
  });

  it("handles ssh:// URLs and strips .git", () => {
    expect(
      repoShortLabel("ssh://git@github.com/octocat/hello-world.git"),
    ).toBe("octocat/hello-world");
  });

  it("handles scp-style shorthand (git@github.com:owner/repo.git)", () => {
    expect(repoShortLabel("git@github.com:octocat/hello-world.git")).toBe(
      "octocat/hello-world",
    );
  });

  it("handles scp-style shorthand without a .git suffix", () => {
    expect(repoShortLabel("git@github.com:octocat/hello-world")).toBe(
      "octocat/hello-world",
    );
  });

  it("middle-truncates so a shared long prefix stays distinguishable", () => {
    const a = repoShortLabel(
      "https://github.com/example-organization/very-long-repository-name-for-customer-alpha.git",
    );
    const b = repoShortLabel(
      "https://github.com/example-organization/very-long-repository-name-for-customer-beta.git",
    );
    expect(a).not.toBe(b);
    expect(a.length).toBeLessThanOrEqual(40);
    expect(a.endsWith("alpha")).toBe(true);
    expect(b.endsWith("beta")).toBe(true);
  });

  it("shortens repositories on other hosts too (#12182)", () => {
    expect(repoShortLabel("https://github.enterprise.com/octocat/hello-world")).toBe(
      "octocat/hello-world",
    );
    expect(repoShortLabel("https://gitlab.com/group/subgroup/project.git")).toBe(
      "group/subgroup/project",
    );
    expect(repoShortLabel("ssh://git@git.example.com:2222/team/service.git")).toBe(
      "team/service",
    );
    expect(repoShortLabel("git@git.example.com:team/service.git")).toBe(
      "team/service",
    );
  });

  it("keeps the repository name visible for long non-GitHub paths (#12182)", () => {
    const label = repoShortLabel(
      "git@git.example.com:engineering-platform-and-infrastructure/internal-developer-experience/continuous-integration-and-release-automation/build-runner.git",
    );
    expect(label.length).toBeLessThanOrEqual(40);
    expect(label.endsWith("/build-runner")).toBe(true);
  });

  it("drops GitLab browse paths after the /-/ separator", () => {
    expect(
      repoShortLabel("https://gitlab.example.com/group/project/-/tree/main"),
    ).toBe("group/project");
  });

  it("splits scp-style addresses at the colon outside IPv6 brackets", () => {
    expect(repoShortLabel("git@[2001:db8::1]:team/service.git")).toBe(
      "team/service",
    );
    expect(repoShortLabel("[2001:db8::1]:team/service.git")).toBe(
      "team/service",
    );
  });

  it("keeps the full path of clone addresses that contain a /-/ segment", () => {
    expect(repoShortLabel("git@host.example:archives/-/service.git")).toBe(
      "archives/-/service",
    );
    expect(repoShortLabel("ssh://git@host.example/archives/-/service.git")).toBe(
      "archives/-/service",
    );
    expect(repoShortLabel("https://host.example/archives/-/service.git")).toBe(
      "archives/-/service",
    );
  });

  it("returns an ssh URL without a host unchanged", () => {
    expect(repoShortLabel("ssh:///team/service.git")).toBe(
      "ssh:///team/service.git",
    );
  });

  it("returns a URL without a repository path unchanged", () => {
    expect(repoShortLabel("https://git.example.com/")).toBe(
      "https://git.example.com/",
    );
  });

  it("returns malformed input unchanged", () => {
    expect(repoShortLabel("not a url")).toBe("not a url");
  });

  it("returns a github URL without a repo segment unchanged", () => {
    const url = "https://github.com/octocat";
    expect(repoShortLabel(url)).toBe(url);
  });
});

describe("midTruncate", () => {
  it("leaves short strings untouched", () => {
    expect(midTruncate("short")).toBe("short");
  });

  it("caps the result at maxLen and inserts an ellipsis", () => {
    const out = midTruncate("a".repeat(100), 21);
    expect(out.length).toBe(21);
    expect(out).toContain("…");
    expect(out.startsWith("aaaaaaaaaa")).toBe(true);
    expect(out.endsWith("aaaaaaaaaa")).toBe(true);
  });
});


describe("githubRepoWebUrl", () => {
  it("keeps the full repository slug and returns an HTTPS page for SSH remotes", () => {
    expect(githubRepoWebUrl("git@github.com:example/a-long-repository-name-without-truncation.git"))
      .toBe("https://github.com/example/a-long-repository-name-without-truncation");
  });

  it("rejects other hosts and paths with encoded separators", () => {
    expect(githubRepoWebUrl("https://git.example.com/example/project")).toBeNull();
    expect(githubRepoWebUrl("https://github.com/example/project%2Fbranch")).toBeNull();
  });
});
