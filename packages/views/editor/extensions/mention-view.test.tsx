/**
 * Editor mention modifier-click (MUL-5456).
 *
 * Both mention chips render a real `<a href>`, so on web the correct move is
 * to leave a modifier-click alone and let the browser do it — that keeps
 * cmd+click (background tab), shift+click (new window) and cmd+shift+click
 * (foreground tab) distinct, which `window.open` would flatten into one.
 *
 * The project mention used to `preventDefault()` at the top of the handler and
 * then return without an adapter, producing a dead click on web. These tests
 * pin the no-adapter path for both chips.
 */
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { NavigationProvider } from "../../navigation/context";
import type { NavigationAdapter } from "../../navigation/types";

// Tiptap NodeView primitives can't be instantiated without a full editor.
vi.mock("@tiptap/react", () => ({
  NodeViewWrapper: ({ children, ...rest }: any) => <span {...rest}>{children}</span>,
}));

vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/acme/issues/${id}`,
    projectDetail: (id: string) => `/acme/projects/${id}`,
  }),
}));

vi.mock("../../issues/components/issue-chip", () => ({
  useChipIssue: () => undefined,
  IssueChip: ({ fallbackLabel }: { fallbackLabel?: string }) => (
    <span data-testid="issue-chip">{fallbackLabel}</span>
  ),
}));

vi.mock("../../projects/components/project-chip", () => ({
  useChipProject: () => undefined,
  ProjectChip: ({ fallbackLabel }: { fallbackLabel?: string }) => (
    <span data-testid="project-chip">{fallbackLabel}</span>
  ),
}));

import { MentionView } from "./mention-view";

const PROJECT_ID = "8f14e45f-ceea-4d0e-a1a2-9b1c0d3e4f5a";
const PROJECT_PATH = `/acme/projects/${PROJECT_ID}`;

function makeAdapter(overrides: Partial<NavigationAdapter> = {}): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p) => `https://app.example${p}`,
    ...overrides,
  };
}

function renderMention(
  attrs: { type: string; id: string; label?: string },
  adapter: NavigationAdapter,
) {
  return render(
    <NavigationProvider value={adapter}>
      <MentionView {...({ node: { attrs } } as any)} />
    </NavigationProvider>,
  );
}

function renderProjectMention(adapter: NavigationAdapter) {
  return renderMention({ type: "project", id: PROJECT_ID, label: "Roadmap" }, adapter);
}

describe("MentionView project mention", () => {
  it("renders an anchor carrying the project path", () => {
    renderProjectMention(makeAdapter());

    expect(screen.getByTestId("project-chip").closest("a")).toHaveAttribute(
      "href",
      PROJECT_PATH,
    );
  });

  it("pushes on plain click and prevents the anchor's default navigation", () => {
    const push = vi.fn();
    renderProjectMention(makeAdapter({ push }));

    // fireEvent returns false when preventDefault was called.
    const defaultNotPrevented = fireEvent.click(screen.getByTestId("project-chip"));

    expect(defaultNotPrevented).toBe(false);
    expect(push).toHaveBeenCalledWith(PROJECT_PATH);
  });

  it("uses openInNewTab for cmd/ctrl click when available (desktop)", () => {
    const push = vi.fn();
    const openInNewTab = vi.fn();
    renderProjectMention(makeAdapter({ push, openInNewTab }));

    const defaultNotPrevented = fireEvent.click(screen.getByTestId("project-chip"), {
      metaKey: true,
    });

    expect(defaultNotPrevented).toBe(false);
    expect(openInNewTab).toHaveBeenCalledWith(PROJECT_PATH, "Roadmap");
    expect(push).not.toHaveBeenCalled();
  });

  it("leaves modifier-click to the browser when openInNewTab is absent (web)", () => {
    const push = vi.fn();
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    renderProjectMention(makeAdapter({ push }));

    for (const modifier of [{ metaKey: true }, { ctrlKey: true }, { shiftKey: true }]) {
      const defaultNotPrevented = fireEvent.click(
        screen.getByTestId("project-chip"),
        modifier,
      );
      expect(defaultNotPrevented).toBe(true);
    }

    expect(push).not.toHaveBeenCalled();
    // Native anchor behaviour, not window.open — the latter would collapse
    // background tab / new window / foreground tab into one outcome.
    expect(open).not.toHaveBeenCalled();
    open.mockRestore();
  });
});

describe("MentionView issue mention", () => {
  const ISSUE_ID = "1b9d6bcd-bbfd-4b2d-9b5d-ab8dfbbd4bed";
  const ISSUE_PATH = `/acme/issues/${ISSUE_ID}`;

  it("pushes in place on plain click — same as the readonly chip", () => {
    const push = vi.fn();
    const openInNewTab = vi.fn();
    renderMention(
      { type: "issue", id: ISSUE_ID, label: "MUL-7" },
      makeAdapter({ push, openInNewTab }),
    );

    fireEvent.click(screen.getByTestId("issue-chip"));
    expect(push).toHaveBeenCalledWith(ISSUE_PATH);
    expect(openInNewTab).not.toHaveBeenCalled();
  });

  // The reference implementation the project mention was aligned to — guard it
  // so the two chips can't drift apart again.
  it("leaves modifier-click to the browser when openInNewTab is absent (web)", () => {
    const push = vi.fn();
    renderMention({ type: "issue", id: ISSUE_ID, label: "MUL-7" }, makeAdapter({ push }));

    const defaultNotPrevented = fireEvent.click(screen.getByTestId("issue-chip"), {
      metaKey: true,
    });

    expect(defaultNotPrevented).toBe(true);
    expect(push).not.toHaveBeenCalled();
  });

  it("uses openInNewTab for cmd/ctrl click when available (desktop)", () => {
    const push = vi.fn();
    const openInNewTab = vi.fn();
    renderMention(
      { type: "issue", id: ISSUE_ID, label: "MUL-7" },
      makeAdapter({ push, openInNewTab }),
    );

    const defaultNotPrevented = fireEvent.click(screen.getByTestId("issue-chip"), {
      metaKey: true,
    });

    expect(defaultNotPrevented).toBe(false);
    expect(openInNewTab).toHaveBeenCalledWith(ISSUE_PATH, "MUL-7");
    expect(push).not.toHaveBeenCalled();
  });
});

// #12498: plain-text inline NodeViews must sit on the text baseline like the
// readonly renderer; only the chip mentions are vertically centered. The
// shared `[data-node-view-wrapper]` rule used to center every wrapper, which
// pushed `@Name` ~1.8px below the adjacent text in the editor.
describe("MentionView line-box alignment", () => {
  const wrapperOf = (el: HTMLElement) => el.parentElement as HTMLElement;

  it("keeps plain-text member mentions on the baseline", () => {
    renderMention({ type: "member", id: "u1", label: "Alice" }, makeAdapter());
    expect(wrapperOf(screen.getByText("@Alice"))).not.toHaveClass("align-middle");
  });

  it("vertically centers issue and project chips, matching readonly content", () => {
    renderMention({ type: "issue", id: "i1", label: "MUL-7" }, makeAdapter());
    renderMention({ type: "project", id: PROJECT_ID, label: "Roadmap" }, makeAdapter());
    expect(screen.getByTestId("issue-chip").closest(".inline")).toHaveClass("align-middle");
    expect(screen.getByTestId("project-chip").closest(".inline")).toHaveClass("align-middle");
  });

  it("does not center every NodeView wrapper from the shared editor CSS", () => {
    const css = readFileSync(join(__dirname, "../styles/shell.css"), "utf8");
    const rule = css.match(/\.rich-text-editor \[data-node-view-wrapper\] \{([^}]*)\}/);
    expect(rule).not.toBeNull();
    expect(rule![1]).not.toMatch(/vertical-align/);
  });
});
