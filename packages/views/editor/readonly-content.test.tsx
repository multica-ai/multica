import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

const { getAttachmentTextContentMock, resolveIssueIdentifierMock } = vi.hoisted(
  () => ({
    getAttachmentTextContentMock: vi.fn(),
    resolveIssueIdentifierMock: vi.fn(),
  }),
);

vi.mock("../issues/hooks", () => ({
  useResolveIssueIdentifier: (identifier: string) =>
    resolveIssueIdentifierMock(identifier),
}));

// i18next is not initialized in this suite, so `t()` would resolve every label
// to "". Resolve against the real EN bundle instead — the editor tree only ever
// uses the `editor` namespace — so tests can select controls by accessible name.
vi.mock("../i18n", async () => {
  const editor = (await import("../locales/en/editor.json")).default;
  return {
    useT: () => ({ t: (select: (bundle: typeof editor) => string) => select(editor) }),
    useTimeAgo: () => "just now",
  };
});

vi.mock("@multica/core/api", () => ({
  api: { getAttachmentTextContent: getAttachmentTextContentMock },
  PreviewTooLargeError: class extends Error {},
  PreviewUnsupportedError: class extends Error {},
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/test/issues/${id}`,
  }),
  useWorkspaceSlug: () => "test",
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), openInNewTab: vi.fn() }),
  useOptionalNavigation: () => ({ push: vi.fn(), openInNewTab: vi.fn() }),
  resolveClickIntent: () => "push",
  useAppOrigin: () => null,
}));

vi.mock("../issues/components/issue-mention-card", () => ({
  IssueMentionCard: ({ issueId, fallbackLabel }: { issueId: string; fallbackLabel?: string }) => (
    <span data-testid="issue-mention-card">{fallbackLabel ?? issueId}</span>
  ),
}));

vi.mock("./extensions/image-view", () => ({
  ImageLightbox: () => null,
}));

vi.mock("./link-hover-card", () => ({
  useLinkHover: () => ({}),
  LinkHoverCard: () => null,
}));

// Partial: only navigation is stubbed. The pure URL predicates stay real so
// these autolink fixtures assert the renderer's actual link/chip dispatch.
vi.mock("./utils/link-handler", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./utils/link-handler")>()),
  openLink: vi.fn(),
  isMentionHref: (href?: string) => Boolean(href?.startsWith("mention://")),
}));

vi.mock("mermaid", () => ({
  default: {
    initialize: vi.fn(),
    render: vi.fn().mockResolvedValue({
      svg: '<svg viewBox="0 0 123 45"><g><text>mock diagram</text></g></svg>',
    }),
  },
}));

Object.defineProperty(HTMLCanvasElement.prototype, "getContext", {
  value: () => ({
    fillStyle: "#000",
    fillRect: vi.fn(),
    getImageData: () => ({ data: new Uint8ClampedArray([12, 34, 56, 255]) }),
  }),
});

import mermaid from "mermaid";
import { ReadonlyContent } from "./readonly-content";
import { composeAnnotatedReply } from "@multica/core/drafts/reply-annotation";

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("ReadonlyContent math rendering", () => {
  it("renders inline and block LaTeX with KaTeX markup", () => {
    const { container } = render(
      <ReadonlyContent
        content={[
          "Inline math: $$E = mc^2$$",
          "",
          "$$",
          "\\int_0^1 x^2 \\, dx",
          "$$",
        ].join("\n")}
      />,
    );

    const text = container.textContent?.replace(/\s+/g, " ") ?? "";
    expect(container.querySelectorAll(".katex").length).toBeGreaterThanOrEqual(2);
    expect(container.querySelector(".katex-display")).not.toBeNull();
    expect(text).toContain("E = mc^2");
    expect(text).toContain("\\int_0^1 x^2 \\, dx");
  });
});

describe("ReadonlyContent line breaks", () => {
  // Issue panel comments are the primary user-visible surface for agent
  // output. CommonMark's default soft-break behavior collapses single
  // newlines into spaces; agent text often relies on a single newline as a
  // visible break. remark-breaks must remain wired into ReadonlyContent's
  // remark plugin chain or comments lose their formatting again.
  it("converts a single newline into a <br>", () => {
    const { container } = render(<ReadonlyContent content={"line one\nline two"} />);
    expect(container.querySelector("br")).not.toBeNull();
  });

  it("renders a blank-line gap as separate paragraphs", () => {
    const { container } = render(<ReadonlyContent content={"para one\n\npara two"} />);
    expect(container.querySelectorAll("p").length).toBeGreaterThanOrEqual(2);
  });
});

describe("ReadonlyContent annotated replies", () => {
  it.each([
    "steps:\n  - name: build\n    run: make\n  - name: test\n    run: make test",
    "Summary\n---\nDetails\n===",
    "5. alpha\n6) beta\n+ added\n- removed\n    indented code",
  ])("preserves literal block markers and indentation in a selected quote: %s", (text) => {
    const { container } = render(<ReadonlyContent content={composeAnnotatedReply("", [{
      id: "literal", sourceCommentId: "source", sourceActorName: "Agent",
      quote: text, note: "Keep the source intact", start: 0, prefix: "", suffix: "",
    }])} />);
    const quote = container.querySelector("blockquote")!;
    expect(quote.querySelector("ul, ol, li, h1, h2, hr, pre")).toBeNull();
    expect(quote.textContent?.replace(/\u00a0/g, " ").trim()).toBe(text);
  });

  it.each(["A note", "A note\n\nWith another paragraph"])("keeps a visible blank paragraph between annotations (note: %s)", (note) => {
    const first = {
      id: "first", sourceCommentId: "source", sourceActorName: "Agent",
      quote: "First quote", note, start: 0, prefix: "", suffix: "",
    };
    const { container } = render(<ReadonlyContent content={composeAnnotatedReply("Overall reply", [
      first, { ...first, id: "second", quote: "Second quote" },
    ])} />);
    const quotes = container.querySelectorAll("blockquote");
    expect(quotes).toHaveLength(2);
    expect(quotes[1]?.previousElementSibling?.tagName).toBe("P");
    expect(quotes[1]?.previousElementSibling?.textContent).toBe("\u00a0");
    expect(container.querySelectorAll("p").length).toBeGreaterThan(2);
    expect(container.querySelector("a, ol")).toBeNull();
    expect(container.querySelectorAll("hr")).toHaveLength(1);
    expect(container.querySelector("hr")?.previousElementSibling?.textContent).toBe(note.split("\n\n").at(-1));
    expect(container.querySelector("hr")?.nextElementSibling?.textContent).toBe("Overall reply");
  });

  it("renders quote snapshots and notes without generated links or numbered lists", () => {
    const content = composeAnnotatedReply("", [{
      id: "annotation", sourceCommentId: "source", sourceActorName: "Agent",
      quote: "First <check>\nSecond line", note: "Please revise this.",
      start: 0, prefix: "", suffix: "",
    }]);
    const { container } = render(<ReadonlyContent content={content} />);
    const quote = container.querySelector("blockquote");
    expect(quote?.textContent).toContain("First <check>");
    expect(quote?.querySelector("br")).not.toBeNull();
    expect(container.textContent).toContain("Please revise this.");
    expect(quote?.textContent).not.toContain("Please revise this.");
    expect(container.querySelector("a, ol, check")).toBeNull();
    expect(container.textContent).not.toContain("Agent");
  });
});

describe("ReadonlyContent autolink policy", () => {
  it("keeps historical bare filenames and domains as plain text", () => {
    const { container } = render(
      <ReadonlyContent content="plan.md 4399.com ai.md" />,
    );

    expect(container.textContent).toContain("plan.md 4399.com ai.md");
    expect(container.querySelector("a")).toBeNull();
  });

  it("still links explicit web URLs, www URLs, and email addresses", () => {
    const { container } = render(
      <ReadonlyContent
        content="https://4399.com www.4399.com contact@example.com"
      />,
    );

    const hrefs = Array.from(container.querySelectorAll("a"), (anchor) =>
      anchor.getAttribute("href"),
    );
    expect(hrefs).toEqual([
      "https://4399.com",
      "https://www.4399.com",
      "mailto:contact@example.com",
    ]);
  });
});

describe("ReadonlyContent task lists", () => {
  it("renders `- [ ]` / `- [x]` as checkboxes and preserves the checked state", () => {
    const { container } = render(
      <ReadonlyContent content={"- [ ] todo\n- [x] done"} />,
    );

    const boxes = container.querySelectorAll<HTMLInputElement>(
      'input[type="checkbox"]',
    );
    expect(boxes).toHaveLength(2);
    // The completed item must render checked, not just present.
    expect(boxes[0]!.checked).toBe(false);
    expect(boxes[1]!.checked).toBe(true);
    // Checkboxes are display-only in readonly mode.
    expect(boxes[1]!.disabled).toBe(true);
  });

  it("nests a child task list inside its parent item (not as a sibling)", () => {
    const { container } = render(
      <ReadonlyContent content={"- [ ] parent\n  - [x] child\n  - [ ] child2"} />,
    );

    // One top-level list with a single parent item.
    const root = container.querySelector("ul.contains-task-list");
    expect(root).not.toBeNull();
    const topItems = root!.querySelectorAll(":scope > li.task-list-item");
    expect(topItems).toHaveLength(1);

    // The child list lives INSIDE the parent <li> — this is the structural
    // assumption the readonly CSS depends on (no <div> body wrapper, so the
    // parent item must stay a block, not flex, or the nested <ul> shares the
    // parent's row). If remark-gfm ever wrapped the body, this fails loudly.
    const parent = topItems[0]!;
    const nested = parent.querySelector(":scope > ul.contains-task-list");
    expect(nested).not.toBeNull();

    const childItems = nested!.querySelectorAll(":scope > li.task-list-item");
    expect(childItems).toHaveLength(2);
    const childBoxes = nested!.querySelectorAll<HTMLInputElement>(
      'input[type="checkbox"]',
    );
    expect(childBoxes[0]!.checked).toBe(true);
    expect(childBoxes[1]!.checked).toBe(false);
  });
});

describe("ReadonlyContent highlight Markdown", () => {
  // `==text==` is lowered to a raw <mark> by highlightToHtml; rehype-raw turns
  // it into an element and the sanitize schema must whitelist <mark> or it gets
  // stripped. These guard both halves of that contract.
  it("renders ==text== as a <mark> element", () => {
    const { container } = render(<ReadonlyContent content={"a ==hi== b"} />);
    const mark = container.querySelector("mark");
    expect(mark).not.toBeNull();
    expect(mark?.textContent).toBe("hi");
  });

  it("keeps inner Markdown formatting inside a highlight", () => {
    const { container } = render(<ReadonlyContent content={"==**bold**=="} />);
    expect(container.querySelector("mark strong")).not.toBeNull();
  });

  it("does not highlight == inside inline code", () => {
    const { container } = render(<ReadonlyContent content={"`a ==b== c`"} />);
    expect(container.querySelector("mark")).toBeNull();
    expect(container.querySelector("code")?.textContent).toBe("a ==b== c");
  });

  // Boundary regressions (Emacs review, PR #3661).

  it("wraps the whole span when an inner == lives in inline code", () => {
    const { container } = render(<ReadonlyContent content={"==a `b==c` d=="} />);
    const mark = container.querySelector("mark");
    expect(mark).not.toBeNull();
    // inner `==` stays inside the code, not consumed as the closing fence
    expect(mark?.querySelector("code")?.textContent).toBe("b==c");
    expect(mark?.textContent).toBe("a b==c d");
  });

  it("does not highlight across a blank line", () => {
    const { container } = render(<ReadonlyContent content={"==a\n\nb=="} />);
    expect(container.querySelector("mark")).toBeNull();
  });
});

describe("ReadonlyContent issue mention Markdown", () => {
  it("renders an issue mention inside a task list as an issue mention card", () => {
    const { container, getByTestId } = render(
      <ReadonlyContent content="- [ ] [MUL-123](mention://issue/issue-123)" />,
    );

    expect(container.querySelector('input[type="checkbox"]')).not.toBeNull();
    expect(getByTestId("issue-mention-card").textContent).toBe("MUL-123");
  });

  it("autolinks a resolved bare identifier as an issue mention card", () => {
    resolveIssueIdentifierMock.mockImplementation((id: string) =>
      id === "MUL-7" ? { id: "issue-7", identifier: "MUL-7" } : null,
    );

    const { getByTestId } = render(
      <ReadonlyContent content="See MUL-7 for context" />,
    );

    expect(getByTestId("issue-mention-card").textContent).toBe("MUL-7");
    expect(resolveIssueIdentifierMock).toHaveBeenCalledWith("MUL-7");
  });

  it("leaves an unresolved bare identifier as plain text", () => {
    resolveIssueIdentifierMock.mockReturnValue(null);

    const { container, queryByTestId } = render(
      <ReadonlyContent content="See MUL-999 for context" />,
    );

    expect(queryByTestId("issue-mention-card")).toBeNull();
    expect(container.textContent).toContain("MUL-999");
  });

  it("does not autolink a bare identifier inside inline code", () => {
    resolveIssueIdentifierMock.mockReturnValue(null);

    const { queryByTestId } = render(
      <ReadonlyContent content={"use `MUL-7` here"} />,
    );

    expect(resolveIssueIdentifierMock).not.toHaveBeenCalled();
    expect(queryByTestId("issue-mention-card")).toBeNull();
  });
});

describe("ReadonlyContent CJK emphasis", () => {
  it.each([
    ["Chinese punctuation", "**水温适度。**水的温度", "水温适度。"],
    ["Japanese punctuation", "**テスト。**テスト", "テスト。"],
    [
      "Korean punctuation before a particle",
      '**"무엇을 먼저 정해두고 시작할지"**가',
      '"무엇을 먼저 정해두고 시작할지"',
    ],
  ])("renders CJK-friendly strong emphasis: %s", (_name, content, strongText) => {
    const { container } = render(<ReadonlyContent content={content} />);

    expect(container.querySelector("strong")?.textContent).toBe(strongText);
    expect(container.textContent).not.toContain("**");
  });

  it("repairs a trailing space before a CJK strong closing delimiter", () => {
    const { container } = render(
      <ReadonlyContent content="**为什么做，收益是什么。 **Multica 的能力边界" />,
    );

    expect(container.querySelector("strong")?.textContent).toBe(
      "为什么做，收益是什么。",
    );
    expect(container.textContent).toBe("为什么做，收益是什么。 Multica 的能力边界");
  });

  it.each([
    ["inline code", "`**中文。 **后文`"],
    ["fenced code", "```md\n**中文。 **后文\n```"],
    ["indented code", "    **中文。 **后文"],
    ["escaped Markdown", "\\**中文。 **后文"],
    ["non-CJK prose", "**English sentence. **next"],
  ])("does not repair trailing-space emphasis in %s", (_name, content) => {
    const { container } = render(<ReadonlyContent content={content} />);

    expect(container.querySelector("strong")).toBeNull();
    expect(container.textContent).toContain("**");
  });
});

describe("ReadonlyContent code styling", () => {
  const literalCode = "uv run --extra dev pytest -q";

  it("renders inline and fenced code through rich-text-editor code selectors", () => {
    const { container } = render(
      <ReadonlyContent
        content={[
          `<code>${literalCode}</code>`,
          "",
          "```",
          literalCode,
          "```",
        ].join("\n")}
      />,
    );

    const inlineCode = Array.from(container.querySelectorAll("code")).find(
      (code) => !code.closest("pre"),
    );
    const blockCode = container.querySelector("pre code");

    expect(inlineCode?.textContent).toBe(literalCode);
    expect(blockCode?.textContent).toBe(literalCode);
  });

  it("renders code blocks without a language tag as plaintext", () => {
    const token = "const answer = 42;";
    const { container } = render(
      <ReadonlyContent content={["```", token, "```"].join("\n")} />,
    );
    const blockCode = container.querySelector("pre code");
    expect(blockCode?.textContent?.trim()).toBe(token);
    expect(blockCode?.querySelector("span")).toBeNull();
  });

  it("copies the whole fenced code block from the readonly toolbar", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    const source = ["pnpm install", "pnpm test"].join("\n");
    const { getByRole } = render(
      <ReadonlyContent content={["```bash", source, "```"].join("\n")} />,
    );

    fireEvent.click(getByRole("button", { name: "Copy code" }));

    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(source);
    });
  });
});

describe("ReadonlyContent Mermaid rendering", () => {
  it("renders mermaid code fences in a sized sandbox iframe with legacy rgb colors", async () => {
    const originalGetComputedStyle = window.getComputedStyle;
    vi.spyOn(window, "getComputedStyle").mockImplementation((element, pseudoElt) => {
      if (element instanceof HTMLElement && element.style.color.startsWith("var(")) {
        return { color: "oklch(60% 0.2 120)" } as CSSStyleDeclaration;
      }
      return originalGetComputedStyle.call(window, element, pseudoElt);
    });

    const { container } = render(
      <ReadonlyContent
        content={["```mermaid", "graph LR", "  A[Start] --> B[Done]", "```"].join("\n")}
      />,
    );

    expect(container.querySelector(".mermaid-diagram")).not.toBeNull();
    expect(container.querySelector("pre code.language-mermaid")).toBeNull();

    await waitFor(() => {
      const iframe = container.querySelector<HTMLIFrameElement>(".mermaid-diagram-frame");
      expect(iframe).not.toBeNull();
      expect(iframe?.getAttribute("sandbox")).toBe("");
      expect(iframe?.srcdoc).toContain("mock diagram");
      expect(iframe?.style.width).toBe("123px");
      expect(iframe?.style.height).toBe("45px");
    });

    expect(mermaid.initialize).toHaveBeenCalledWith(
      expect.objectContaining({
        themeVariables: expect.objectContaining({
          lineColor: "rgb(12, 34, 56)",
          primaryBorderColor: "rgb(12, 34, 56)",
          primaryColor: "rgb(12, 34, 56)",
          primaryTextColor: "rgb(12, 34, 56)",
        }),
      }),
    );
  });

  it("does not regress Mermaid unwrap after the HtmlBlockPreview branch was added", async () => {
    // Both Mermaid and HtmlBlockPreview rely on react-markdown's `code`
    // renderer returning a non-<code> React element, and on the `pre`
    // renderer recognizing the element by reference and unwrapping it. If
    // someone tightens the `pre` check to a single component, the other
    // one quietly regresses into a `<pre>`-wrapped DOM. This test pins the
    // contract.
    const { container } = render(
      <ReadonlyContent
        content={["```mermaid", "graph LR", "  A --> B", "```"].join("\n")}
      />,
    );
    expect(container.querySelector(".mermaid-diagram")).not.toBeNull();
    // No outer <pre> envelope.
    expect(container.querySelector("pre")).toBeNull();
  });

  it("opens the fullscreen viewer from the block's title bar and closes it with Escape", async () => {
    const { container } = render(
      <ReadonlyContent
        content={["```mermaid", "graph LR", "  A[Start] --> B[Done]", "```"].join("\n")}
      />,
    );

    await waitFor(() => {
      expect(container.querySelector(".mermaid-diagram-frame")).not.toBeNull();
    });
    const expandButton = container.querySelector<HTMLButtonElement>(
      '[data-dynamic-block="mermaid"] button[aria-label="Fullscreen"]',
    )!;
    expect(expandButton).not.toBeNull();

    expect(document.querySelector(".zoom-canvas")).toBeNull();

    fireEvent.click(expandButton);

    const viewerFrame = await waitFor(() => {
      const found = document.querySelector<HTMLIFrameElement>(".mermaid-viewer-frame");
      expect(found).not.toBeNull();
      return found!;
    });
    expect(viewerFrame.getAttribute("sandbox")).toBe("");
    expect(viewerFrame.srcdoc).toContain("mock diagram");
    // The viewer draws at natural size and lets the host transform handle zoom;
    // an inline-style max-width clamp here would cap how far it can scale.
    expect(viewerFrame.srcdoc).toContain("width: 123px");
    expect(viewerFrame.srcdoc).toContain("max-width: none");

    fireEvent.keyDown(document, { key: "Escape" });
    await waitFor(() => {
      expect(document.querySelector(".zoom-canvas")).toBeNull();
    });
  });

  it("keeps the controls in the title bar, outside the scroll container, so wide diagrams stay openable", async () => {
    const { container } = render(
      <ReadonlyContent
        content={["```mermaid", "graph LR", "  A[Start] --> B[Done]", "```"].join("\n")}
      />,
    );

    await waitFor(() => {
      expect(container.querySelector(".mermaid-diagram-scroll")).not.toBeNull();
    });

    // A control inside the horizontally-scrolling element would scroll out of
    // view with a wide diagram and leave no way to open or copy it. The frame
    // owns the controls, so the diagram's own hover toolbar is not drawn.
    const scroller = container.querySelector(".mermaid-diagram-scroll")!;
    expect(container.querySelector(".mermaid-diagram-toolbar")).toBeNull();
    expect(scroller.querySelector("button")).toBeNull();
    expect(container.querySelector('button[aria-label="Fullscreen"]')).not.toBeNull();
    expect(container.querySelector('button[aria-label="Copy source"]')).not.toBeNull();
  });

  it("explains a parse error inside the block instead of embedding Mermaid's error SVG", async () => {
    // With suppressErrorRendering enabled, invalid syntax makes render() reject
    // instead of emitting Mermaid's built-in error graphic.
    vi.mocked(mermaid.render).mockRejectedValueOnce(
      new Error("Parse error on line 3"),
    );

    const chart = "graph LR\n  A -->";
    const { container } = render(
      <ReadonlyContent content={["```mermaid", chart, "```"].join("\n")} />,
    );

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Couldn't draw this diagram");
    expect(alert.textContent).toContain("Parse error on line 3");
    expect(container.querySelector(".mermaid-diagram-frame")).toBeNull();
    // Nothing to blow up once the diagram failed.
    expect(container.querySelector('button[aria-label="Fullscreen"]')).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "View source" }));
    await waitFor(() => {
      expect(container.querySelector("pre code")?.textContent).toBe(chart);
    });
  });
});

describe("ReadonlyContent HTML block rendering", () => {
  // `language=html` fenced blocks should default to a preview iframe with
  // sandbox="allow-scripts" (chart JS executes in an opaque origin) and
  // must NOT be wrapped by react-markdown's default <pre>, which would
  // clamp the iframe with monospace / overflow styles. The two-layer
  // code+pre unwrap mirror's Mermaid's pattern.
  it("renders an iframe with sandbox='allow-scripts' for ```html and skips the outer <pre>", () => {
    const { container } = render(
      <ReadonlyContent
        content={["```html", '<h1 id="x">hi</h1>', "```"].join("\n")}
      />,
    );
    const frame = container.querySelector<HTMLIFrameElement>("iframe");
    expect(frame).not.toBeNull();
    expect(frame?.getAttribute("sandbox")).toBe("allow-scripts");
    expect(frame?.getAttribute("srcdoc")).toContain('<h1 id="x">hi</h1>');
    expect(container.querySelector("pre")).toBeNull();
  });

  it("keeps the <pre><code> wrapper for adjacent languages like htmlbars / mermaidx", () => {
    // Regression: the previous `className.includes("language-html")` check
    // matched `language-htmlbars` too, so an htmlbars fence lost its outer
    // <pre> envelope and rendered as bare lowlight-highlighted spans. The
    // unwrap rule must match the exact class token, not a prefix.
    const { container } = render(
      <ReadonlyContent
        content={[
          "```htmlbars",
          "<div>{{name}}</div>",
          "```",
          "",
          "```mermaidx",
          "not a real lang",
          "```",
        ].join("\n")}
      />,
    );
    const pres = container.querySelectorAll("pre");
    // Both fences keep their <pre> wrapper.
    expect(pres.length).toBe(2);
    // And the inner <code> still carries the original language class.
    expect(
      container.querySelector("pre code.language-htmlbars"),
    ).not.toBeNull();
    expect(
      container.querySelector("pre code.language-mermaidx"),
    ).not.toBeNull();
  });
});

describe("ReadonlyContent file-card routing", () => {
  // The `div data-type=fileCard` branch renders through the unified
  // <Attachment> renderer, which shows every non-image file — HTML included
  // (MUL-7649) — as file-card chrome.
  function renderWithQuery(ui: ReactElement) {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
    });
    return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
  }

  // Reverses the MUL-2330 pin: a file referenced in the body is still a file.
  // HTML meant to be read in place is written as a ```html block.
  it("renders a !file[](url) HTML attachment as file-card chrome, not an embedded preview", () => {
    const attachment = {
      id: "att-1",
      url: "/uploads/report.html",
      filename: "report.html",
      content_type: "text/html",
      size_bytes: 0,
    } as any;
    const { container, getByText } = renderWithQuery(
      <ReadonlyContent
        content="!file[report.html](/uploads/report.html)"
        attachments={[attachment]}
      />,
    );
    expect(getByText("report.html")).toBeTruthy();
    expect(container.querySelector("iframe")).toBeNull();
    expect(getAttachmentTextContentMock).not.toHaveBeenCalled();
  });

  it("renders a stable attachment download URL as file-card chrome", () => {
    const id = "11111111-2222-3333-4444-555555555555";
    const href = `/api/attachments/${id}/download`;
    const attachment = {
      id,
      url: "/uploads/report.pdf",
      filename: "report.pdf",
      content_type: "application/pdf",
      size_bytes: 1024,
      markdown_url: href,
      download_url: href,
    } as any;

    const { container, getByText } = renderWithQuery(
      <ReadonlyContent
        content={`!file[report.pdf](${href})`}
        attachments={[attachment]}
      />,
    );

    expect(getByText("report.pdf")).toBeTruthy();
    expect(container.querySelector("iframe")).toBeNull();
    expect(container.querySelector("img")).toBeNull();
  });

  it("resolves a markdown image whose src is the response download_url", () => {
    const href = "https://cdn.example.test/shot.png?Signature=stale";
    const fresh = "https://cdn.example.test/shot.png?Signature=fresh";
    const attachment = {
      id: "11111111-2222-3333-4444-555555555555",
      url: "https://cdn.example.test/shot.png",
      download_url: fresh,
      markdown_url: "/api/attachments/11111111-2222-3333-4444-555555555555/download",
      filename: "shot.png",
      content_type: "image/png",
      size_bytes: 1024,
    } as any;

    const { container } = renderWithQuery(
      <ReadonlyContent
        content={`![](${href})`}
        attachments={[attachment]}
      />,
    );

    const img = container.querySelector("img");
    expect(img?.getAttribute("src")).toBe(fresh);
    expect(img?.getAttribute("alt")).toBe("shot.png");
  });

  it("renders markdown after a list file card and keeps fenced file cards literal", () => {
    const content = [
      "- Deliverable:",
      "  !file[prototype.html](/uploads/prototype.html)",
      "  - **Screenshots**:",
      "    ![state-1.png](/uploads/state-1.png)",
      "",
      "```md",
      "!file[example.pdf](/uploads/example.pdf)",
      "```",
    ].join("\n");
    const { container, getByText } = renderWithQuery(<ReadonlyContent content={content} />);
    const parentItem = container.querySelector("ul > li");
    expect(parentItem?.contains(getByText("prototype.html"))).toBe(true);
    expect(parentItem?.querySelector("ul > li strong")?.textContent).toBe("Screenshots");
    expect(parentItem?.querySelector("img")?.getAttribute("src")).toBe("/uploads/state-1.png");
    expect(container.querySelector("pre code")?.textContent).toContain("!file[example.pdf](/uploads/example.pdf)");
  });
});

describe("ReadonlyContent inline data-URI images", () => {
  // Issue comments render through ReadonlyContent, which has its own sanitize
  // schema + urlTransform separate from the base Markdown component. Agents
  // inline auth QR codes as `![](data:image/png;base64,...)`; both gates used
  // to strip the src and surface a broken image (MUL-3961).
  const PNG_1X1 =
    "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

  function renderWithQuery(ui: ReactElement) {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
    });
    return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
  }

  it("preserves the src of an inline data:image/png image", () => {
    const { container } = renderWithQuery(
      <ReadonlyContent content={`![QR Code](${PNG_1X1})`} />,
    );

    expect(container.querySelector("img")?.getAttribute("src")).toBe(PNG_1X1);
  });

  it("strips non-image data URIs (data:text/html)", () => {
    const { container } = renderWithQuery(
      <ReadonlyContent content={"![x](data:text/html,<script>alert(1)</script>)"} />,
    );

    // The value allow-list rejects non-image data URIs, so no usable src reaches
    // the <img>. AttachmentRenderer still mounts an <img>, but with an empty src.
    expect(container.querySelector("img")?.getAttribute("src") ?? "").toBe("");
  });

  it("keeps the src of a raw HTML <img>", () => {
    const { container } = renderWithQuery(
      <ReadonlyContent
        content={'Text\n\n<img src="https://host/a.png" width="400" />\n\nEnd'}
      />,
    );

    expect(container.querySelector("img")?.getAttribute("src")).toBe(
      "https://host/a.png",
    );
  });
});

describe("ReadonlyContent slash command rendering", () => {
  it("renders slash skill links as slash command pills", () => {
    const { container } = render(
      <ReadonlyContent content="[/deploy](slash://skill/abc-123)" />,
    );

    const pill = container.querySelector(".slash-command");
    expect(pill).not.toBeNull();
    expect(pill?.textContent).toBe("/deploy");
  });

  it("does not affect regular links", () => {
    const { container } = render(
      <ReadonlyContent content="[docs](https://example.com)" />,
    );

    expect(container.querySelector(".slash-command")).toBeNull();
    expect(container.querySelector("a")).not.toBeNull();
  });
});

describe("ReadonlyContent bare URL autolinking (MUL-4242)", () => {
  // A bare URL wrapped in bold used to be linkified into [url**](url**), which
  // swallowed the closing `**`: the bold never closed (leading `**` showed as
  // literal asterisks) and the href was corrupted with a trailing `**`. The
  // shared linkify now drops a trailing markdown-delimiter run from the URL, so
  // the closing `**` stays as emphasis outside a clean [url](url).
  it("renders a bold-wrapped bare URL as bold plus a clean link", () => {
    const url = "https://github.com/multica-ai/multica/pull/5081";
    const { container } = render(<ReadonlyContent content={`**PR：${url}**`} />);

    const strong = container.querySelector("strong");
    expect(strong).not.toBeNull();
    const anchor = strong!.querySelector("a");
    expect(anchor?.getAttribute("href")).toBe(url);
    // No literal asterisks leak into the text, no trailing `**` in the href.
    expect(container.textContent).not.toContain("**");
    expect(anchor?.getAttribute("href")).not.toContain("*");
  });

  it("bolds a bare URL even when a CJK punctuation immediately follows (variant B)", () => {
    // `**url**（MUL）` — the closing `**` is glued to a fullwidth paren. gfm
    // autolink swallowed the `**` here; the shared string linkify does not.
    const url = "https://github.com/multica-ai/multica/pull/5133";
    const { container } = render(
      <ReadonlyContent content={`PR：**${url}**（MUL-4277）。`} />,
    );

    const strong = container.querySelector("strong");
    expect(strong).not.toBeNull();
    expect(strong!.querySelector("a")?.getAttribute("href")).toBe(url);
    expect(container.textContent).not.toContain("**");
    expect(container.textContent).toContain("（MUL-4277）");
  });

  it("still autolinks a plain bare URL", () => {
    const { container } = render(
      <ReadonlyContent content={"see https://example.com/foo here"} />,
    );
    expect(container.querySelector('a[href="https://example.com/foo"]')).not.toBeNull();
  });

  it("stops an autolinked URL at CJK punctuation instead of swallowing it", () => {
    const { container } = render(
      <ReadonlyContent content={"见 https://example.com/foo。后面还有字"} />,
    );
    const anchor = container.querySelector("a");
    expect(anchor?.getAttribute("href")).toBe("https://example.com/foo");
    expect(anchor?.textContent).toBe("https://example.com/foo");
    // The CJK tail stays outside the link.
    expect(container.textContent).toContain("。后面还有字");
  });

  it("keeps every URL in a CJK-separated run linked, not just the first", () => {
    // `url1、url2` — linkify-it merges both across the CJK comma; collectLinkify
    // truncates at 、 and rescans the tail so both URLs become their own link.
    const { container } = render(
      <ReadonlyContent content={"两个地址 https://a.com/x、https://b.com/y"} />,
    );
    const hrefs = Array.from(container.querySelectorAll("a")).map((a) =>
      a.getAttribute("href"),
    );
    expect(hrefs).toContain("https://a.com/x");
    expect(hrefs).toContain("https://b.com/y");
    // The 、 separator stays as text between the two links.
    expect(container.textContent).toContain("、");
  });

  it("leaves an explicit link's destination untouched even when it ends in CJK", () => {
    const { container } = render(
      <ReadonlyContent content={"[看](https://example.com/x。)后文"} />,
    );
    const anchor = container.querySelector("a");
    // react-markdown percent-encodes the CJK char; the point is it is NOT
    // trimmed off the way an autolink literal would be.
    expect(decodeURIComponent(anchor?.getAttribute("href") ?? "")).toBe(
      "https://example.com/x。",
    );
    expect(anchor?.textContent).toBe("看");
  });
});

describe("ReadonlyContent task prefix issue chip", () => {
  it("marks task items with a leading issue chip followed by text, but not chip-only rows", () => {
    const { container } = render(
      <ReadonlyContent
        content={[
          "- [ ] [MUL-101](mention://issue/id-1) - Draft onboarding checklist",
          "- [ ] [MUL-102](mention://issue/id-2)",
          "- [ ] Plain task with [MUL-103](mention://issue/id-3) in the middle",
        ].join("\n")}
      />,
    );

    const items = Array.from(container.querySelectorAll("li.task-list-item"));
    expect(items).toHaveLength(3);
    expect(items[0]?.getAttribute("data-task-prefix-chip")).toBe("true");
    expect(items[1]?.getAttribute("data-task-prefix-chip")).toBeNull();
    expect(items[2]?.getAttribute("data-task-prefix-chip")).toBeNull();
  });

  it("scopes key-only collapsing to the leading chip, leaving same-line and nested chips untouched", () => {
    const { container } = render(
      <ReadonlyContent
        content={[
          "- [ ] [MUL-1](mention://issue/id-1) - depends on [MUL-2](mention://issue/id-2)",
          "  - [ ] [MUL-3](mention://issue/id-3)",
        ].join("\n")}
      />,
    );

    const items = Array.from(container.querySelectorAll("li.task-list-item"));
    expect(items).toHaveLength(2);
    expect(items[0]?.getAttribute("data-task-prefix-chip")).toBe("true");
    expect(items[1]?.getAttribute("data-task-prefix-chip")).toBeNull();

    // Mirror the exact prose.css selectors: only the leading chip (MUL-1) is
    // matched; MUL-2 on the same line and MUL-3 in the nested list stay full.
    const collapsed = container.querySelectorAll(
      [
        '.rich-text-editor span[data-task-prefix-chip="true"] [data-testid="issue-mention-card"]',
        '.rich-text-editor li.task-list-item[data-task-prefix-chip="true"] > span:first-of-type [data-testid="issue-mention-card"]',
        '.rich-text-editor li.task-list-item[data-task-prefix-chip="true"] > p:first-child > span:first-of-type [data-testid="issue-mention-card"]',
      ].join(", "),
    );
    expect(collapsed).toHaveLength(1);
    expect(collapsed[0]?.textContent).toBe("MUL-1");
  });
});

describe("checklist alignment styles", () => {
  it("centers editor task checkboxes inside 1lh and styles both tight and loose readonly task items", async () => {
    const fs = await import("node:fs");
    const path = await import("node:path");
    const proseCss = fs.readFileSync(
      path.resolve(__dirname, "./styles/prose.css"),
      "utf8",
    );
    const transcriptCss = fs.readFileSync(
      path.resolve(__dirname, "../common/task-transcript/task-transcript.css"),
      "utf8",
    );

    // Editor checkbox column uses a 1lh flex box with zero margin instead of a
    // fixed top margin over an inline line box.
    expect(proseCss).toMatch(
      /\.rich-text-editor ul\[data-type="taskList"\] > li > label\s*\{[^}]*display:\s*flex;[^}]*align-items:\s*center;[^}]*height:\s*1lh;[^}]*margin:\s*0;/s,
    );

    // Readonly task lists cover both tight (`li > input`) and loose
    // (`li > p:first-child > input`) remark-gfm DOM structures.
    expect(proseCss).toContain(
      '.rich-text-editor li.task-list-item > p:first-child > input[type="checkbox"]',
    );
    expect(proseCss).toContain(
      ".rich-text-editor li.task-list-item:has(> p:first-child > input:checked)",
    );

    // Transcript prose resets padding on task lists and scales checkbox size.
    expect(transcriptCss).toMatch(
      /\.rich-text-editor\.transcript-prose ul\.contains-task-list\s*\{[^}]*padding-inline:\s*0;/s,
    );
  });

  it("renders loose task lists with inputs under p:first-child", () => {
    const { container } = render(
      <ReadonlyContent content={"- [ ] Loose unchecked\n\n- [x] Loose checked"} />,
    );

    const inputs = container.querySelectorAll(
      '.rich-text-editor li.task-list-item > p:first-child > input[type="checkbox"]',
    );
    expect(inputs).toHaveLength(2);
    expect((inputs[0] as HTMLInputElement).checked).toBe(false);
    expect((inputs[1] as HTMLInputElement).checked).toBe(true);
  });
});
