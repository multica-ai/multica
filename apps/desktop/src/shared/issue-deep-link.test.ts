// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseIssueDeepLink } from "./issue-deep-link";

const link = (url: string) => `multica://open/issue?url=${encodeURIComponent(url)}`;

describe("parseIssueDeepLink", () => {
  it("keeps the workspace, query and comment on a self-hosted instance", () => {
    expect(parseIssueDeepLink(link("https://tasks.example/acme/issues/ACM-42?view=activity#comment-c1"), "https://tasks.example")).toEqual({
      kind: "issue",
      workspaceSlug: "acme",
      path: "/acme/issues/ACM-42?view=activity#comment-c1",
    });
  });

  it("accepts UUID issue links and an app URL with a base path", () => {
    const path = "/acme/issues/01a1b5e5-e4c5-78d1-ab0e-9c6e708a9939";
    expect(parseIssueDeepLink(link(`http://localhost:3000/multica${path}`), "http://localhost:3000/multica/")).toEqual({
      kind: "issue", workspaceSlug: "acme", path,
    });
  });

  it.each([
    "http://tasks.example/acme/issues/ACM-42",
    "https://tasks.example:8443/acme/issues/ACM-42",
    "https://tasks.example.evil.test/acme/issues/ACM-42",
    "https://other.example/acme/issues/ACM-42",
  ])("rejects a different instance: %s", (url) => {
    expect(parseIssueDeepLink(link(url), "https://tasks.example")).toEqual({ kind: "other-instance" });
  });

  it("does not mistake another deployment on the same origin for the configured base path", () => {
    expect(parseIssueDeepLink(link("https://tasks.example/app-two/acme/issues/ACM-42"), "https://tasks.example/app")).toEqual({ kind: "other-instance" });
  });

  it.each([
    "multica://open/issue",
    "https://open/issue?url=https://tasks.example/acme/issues/ACM-42",
    "multica://auth/callback?token=secret",
    link("javascript:alert(1)"),
    link("file:///acme/issues/ACM-42"),
    link("https://user:secret@tasks.example/acme/issues/ACM-42"),
    link("https://tasks.example/acme/settings"),
    link("https://tasks.example/acme/issues/ACM-42/extra"),
    link("https://tasks.example/acme%2Fevil/issues/ACM-42"),
    "invalid",
  ])("ignores malformed or non-issue links: %s", (url) => {
    expect(parseIssueDeepLink(url, "https://tasks.example")).toBeNull();
  });
});

const chatLink = (url: string) => `multica://open/chat?url=${encodeURIComponent(url)}`;

describe("parseIssueDeepLink for chats", () => {
  it("opens the chat session named in the link", () => {
    expect(parseIssueDeepLink(chatLink("https://tasks.example/acme/chat?session=01a1f1b6-b59b-7a48-beae-5a459ff72200"), "https://tasks.example")).toEqual({
      kind: "chat",
      workspaceSlug: "acme",
      path: "/acme/chat?session=01a1f1b6-b59b-7a48-beae-5a459ff72200",
    });
  });

  it("opens the chat page without a session, behind a base path", () => {
    expect(parseIssueDeepLink(chatLink("http://localhost:3000/multica/acme/chat"), "http://localhost:3000/multica/")).toEqual({
      kind: "chat", workspaceSlug: "acme", path: "/acme/chat",
    });
  });

  it("keeps only the session from the chat address", () => {
    expect(parseIssueDeepLink(chatLink("https://tasks.example/acme/chat?session=s-1&agent=a-1#x"), "https://tasks.example")).toEqual({
      kind: "chat", workspaceSlug: "acme", path: "/acme/chat?session=s-1",
    });
  });

  it("rejects a chat on a different instance", () => {
    expect(parseIssueDeepLink(chatLink("https://other.example/acme/chat?session=s-1"), "https://tasks.example")).toEqual({ kind: "other-instance" });
  });

  it.each([
    chatLink("https://tasks.example/acme/issues/ACM-42"),
    link("https://tasks.example/acme/chat?session=s-1"),
    chatLink("https://tasks.example/acme/chat/extra"),
    chatLink("https://tasks.example/acme%2Fevil/chat"),
    chatLink("https://tasks.example/acme/chat?session=../settings"),
    chatLink("https://tasks.example/acme/chat?session="),
    "multica://open/settings?url=https%3A%2F%2Ftasks.example%2Facme%2Fchat",
  ])("ignores a link whose kind and address do not match: %s", (url) => {
    expect(parseIssueDeepLink(url, "https://tasks.example")).toBeNull();
  });
});

const projectLink = (url: string) => `multica://open/project?url=${encodeURIComponent(url)}`;

describe("parseIssueDeepLink for projects", () => {
  it("opens a project detail preserving query and hash", () => {
    expect(
      parseIssueDeepLink(
        projectLink("https://tasks.example/acme/projects/01a1b5e5-e4c5-78d1-ab0e-9c6e708a9939?tab=activity#top"),
        "https://tasks.example",
      ),
    ).toEqual({
      kind: "project",
      workspaceSlug: "acme",
      path: "/acme/projects/01a1b5e5-e4c5-78d1-ab0e-9c6e708a9939?tab=activity#top",
    });
  });

  it("handles a configured base path", () => {
    expect(
      parseIssueDeepLink(
        projectLink("http://localhost:3000/multica/acme/projects/proj-1"),
        "http://localhost:3000/multica/",
      ),
    ).toEqual({
      kind: "project",
      workspaceSlug: "acme",
      path: "/acme/projects/proj-1",
    });
  });

  it("rejects a project on a different instance", () => {
    expect(
      parseIssueDeepLink(projectLink("https://other.example/acme/projects/proj-1"), "https://tasks.example"),
    ).toEqual({ kind: "other-instance" });
  });

  it.each([
    projectLink("https://tasks.example/acme/projects"),
    projectLink("https://tasks.example/acme/projects/proj-1/extra"),
    projectLink("https://tasks.example/acme/issues/ACM-42"),
    link("https://tasks.example/acme/projects/proj-1"),
    projectLink("https://tasks.example/acme%2Fevil/projects/proj-1"),
  ])("ignores malformed or mismatched project links: %s", (url) => {
    expect(parseIssueDeepLink(url, "https://tasks.example")).toBeNull();
  });
});

const docLink = (url: string) => `multica://open/doc?url=${encodeURIComponent(url)}`;

describe("parseIssueDeepLink for docs", () => {
  it("opens a doc detail preserving query and comment hash", () => {
    expect(
      parseIssueDeepLink(
        docLink("https://tasks.example/acme/docs/01a1b5e5-e4c5-78d1-ab0e-9c6e708a9939?comment=c1#comment-c1"),
        "https://tasks.example",
      ),
    ).toEqual({
      kind: "doc",
      workspaceSlug: "acme",
      path: "/acme/docs/01a1b5e5-e4c5-78d1-ab0e-9c6e708a9939?comment=c1#comment-c1",
    });
  });

  it("opens a doc history route behind a base path", () => {
    expect(
      parseIssueDeepLink(
        docLink("http://localhost:3000/multica/acme/docs/doc-1/history"),
        "http://localhost:3000/multica/",
      ),
    ).toEqual({
      kind: "doc",
      workspaceSlug: "acme",
      path: "/acme/docs/doc-1/history",
    });
  });

  it("rejects a doc on a different instance", () => {
    expect(
      parseIssueDeepLink(docLink("https://other.example/acme/docs/doc-1"), "https://tasks.example"),
    ).toEqual({ kind: "other-instance" });
  });

  it.each([
    docLink("https://tasks.example/acme/docs"),
    docLink("https://tasks.example/acme/docs/folders/folder-1"),
    docLink("https://tasks.example/acme/docs/doc-1/extra"),
    docLink("https://tasks.example/acme/issues/ACM-42"),
    link("https://tasks.example/acme/docs/doc-1"),
  ])("ignores malformed, collection, folder, or mismatched doc links: %s", (url) => {
    expect(parseIssueDeepLink(url, "https://tasks.example")).toBeNull();
  });
});

const settingsLink = (url: string) => `multica://open/settings?url=${encodeURIComponent(url)}`;
const grant = `eyJ3b3Jrc3BhY2VfaWQiOiIxIn0.${"a1".repeat(32)}`;

describe("parseIssueDeepLink for GitHub confirmations", () => {
  it("opens Settings → Code with only the grant from the link", () => {
    expect(
      parseIssueDeepLink(
        settingsLink(`http://localhost:3000/multica/acme/settings?tab=members&github_grant=${grant}&x=1#top`),
        "http://localhost:3000/multica/",
      ),
    ).toEqual({
      kind: "settings",
      workspaceSlug: "acme",
      path: `/acme/settings?tab=code&github_grant=${grant}`,
    });
  });

  it("rejects a grant for a different instance", () => {
    expect(
      parseIssueDeepLink(settingsLink(`https://other.example/acme/settings?github_grant=${grant}`), "https://tasks.example"),
    ).toEqual({ kind: "other-instance" });
  });

  it.each([
    settingsLink("https://tasks.example/acme/settings?tab=code"),
    settingsLink("https://tasks.example/acme/settings?github_grant=not-a-grant"),
    settingsLink(`https://tasks.example/acme/issues?github_grant=${grant}`),
    settingsLink(`https://tasks.example/acme%2Fevil/settings?github_grant=${grant}`),
    link(`https://tasks.example/acme/settings?github_grant=${grant}`),
  ])("ignores settings links without a grant: %s", (url) => {
    expect(parseIssueDeepLink(url, "https://tasks.example")).toBeNull();
  });
});
