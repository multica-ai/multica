// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  encodeEntityWindowArgument,
  encodeIssueWindowArgument,
  entityWindowDedupeKey,
  isEntityWindowContext,
  parseDocWindowPath,
  parseEntityWindowPath,
  parseEntityWindowRequest,
  parseInAppWorkspacePath,
  readDesktopWindowContext,
} from "./entity-window";

describe("entity window request & paths", () => {
  it("accepts and canonicalizes doc detail and doc history paths", () => {
    expect(
      parseEntityWindowRequest({
        path: "/acme/docs/doc-123?thread=t-1#top",
        title: "  Architecture Notes  ",
      }),
    ).toEqual({
      kind: "doc",
      path: "/acme/docs/doc-123?thread=t-1#top",
      title: "Architecture Notes",
      workspaceSlug: "acme",
      docId: "doc-123",
    });

    expect(
      parseEntityWindowRequest({
        path: "/acme/docs/doc-123/history",
        title: "  ",
      }),
    ).toEqual({
      kind: "doc",
      path: "/acme/docs/doc-123/history",
      title: "Document",
      workspaceSlug: "acme",
      docId: "doc-123",
      subroute: "history",
    });
  });

  it.each([
    "/acme/docs",
    "/acme/docs/",
    "/acme/docs/folders",
    "/acme/docs/folders/folder-1",
    "/acme/docs/doc-1/edit",
    "/acme/docs/doc-1/history/extra",
    "https://example.com/acme/docs/doc-1",
    "//example.com/acme/docs/doc-1",
    "/acme/docs/doc%2F1",
    "/UPPERCASE/docs/doc-1",
  ])("rejects non-doc or unsafe doc paths: %s", (path) => {
    expect(parseDocWindowPath(path)).toBeNull();
    expect(parseEntityWindowPath(path)).toBeNull();
  });

  it("round-trips doc and issue entity contexts via Electron launch args", () => {
    const docArg = encodeEntityWindowArgument({
      path: "/acme/docs/doc-1?thread=t1",
      title: "Runbook",
    });
    const docContext = readDesktopWindowContext(["electron", docArg]);
    expect(docContext).toEqual({
      kind: "doc",
      path: "/acme/docs/doc-1?thread=t1",
      title: "Runbook",
      workspaceSlug: "acme",
      docId: "doc-1",
    });
    expect(isEntityWindowContext(docContext)).toBe(true);

    const legacyIssueArg = encodeIssueWindowArgument({
      path: "/acme/issues/MUL-1",
      title: "MUL-1",
    });
    expect(readDesktopWindowContext(["electron", legacyIssueArg])).toEqual({
      kind: "issue",
      path: "/acme/issues/MUL-1",
      title: "MUL-1",
      workspaceSlug: "acme",
      issueId: "MUL-1",
    });
  });

  it("dedupes docs by workspace and docId across subroutes and queries, while keeping issues non-deduped", () => {
    const docDetail = parseEntityWindowPath("/acme/docs/doc-1?thread=t1")!;
    const docHistory = parseEntityWindowPath("/acme/docs/doc-1/history")!;
    const otherDoc = parseEntityWindowPath("/acme/docs/doc-2")!;
    const issue = parseEntityWindowPath("/acme/issues/MUL-1")!;

    expect(entityWindowDedupeKey(docDetail)).toBe("acme:doc:doc-1");
    expect(entityWindowDedupeKey(docHistory)).toBe("acme:doc:doc-1");
    expect(entityWindowDedupeKey(otherDoc)).toBe("acme:doc:doc-2");
    expect(entityWindowDedupeKey(issue)).toBeNull();
  });

  it("validates workspace-scoped in-app paths for main-window handoff", () => {
    expect(parseInAppWorkspacePath("/acme/docs")).toEqual({
      workspaceSlug: "acme",
      path: "/acme/docs",
    });
    expect(parseInAppWorkspacePath("/acme/docs/folders/f-1?sort=name")).toEqual({
      workspaceSlug: "acme",
      path: "/acme/docs/folders/f-1?sort=name",
    });
    expect(parseInAppWorkspacePath("https://evil.example/acme/docs")).toBeNull();
    expect(parseInAppWorkspacePath("//evil.example/acme/docs")).toBeNull();
    expect(parseInAppWorkspacePath("/UPPER/docs")).toBeNull();
    expect(parseInAppWorkspacePath("/")).toBeNull();
  });
});
