// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { GrabPayload, PageAnnotation } from "./grab-types";
import { formatAnnotationIssue } from "./format-annotation";

function annotation(overrides: Partial<PageAnnotation> = {}): PageAnnotation {
  const payload: GrabPayload = {
    page: {
      sanitizedUrl: "https://app.example.com/dashboard",
      title: "Dashboard",
      viewportWidth: 1200,
      viewportHeight: 800,
      scrollX: 0,
      scrollY: 0,
      devicePixelRatio: 2,
      capturedAt: "2026-01-01T00:00:00.000Z",
    },
    target: {
      tagName: "button",
      selector: "main > button#save",
      textSnippet: "Save",
      htmlSnippet: '<button id="save">Save</button>',
      attributes: { id: "save" },
      accessibility: { role: "button", accessibleName: "Save", ariaLabel: null, ariaLabelledBy: null },
      rectViewport: { x: 0, y: 0, width: 80, height: 30 },
      rectPage: { x: 0, y: 0, width: 80, height: 30 },
      computedStyles: {
        display: "inline-flex",
        position: "static",
        width: "80px",
        height: "30px",
        margin: "0px",
        padding: "4px 8px",
        color: "rgb(255, 255, 255)",
        backgroundColor: "rgb(37, 99, 235)",
        border: "0px none rgb(0, 0, 0)",
        borderRadius: "6px",
        fontFamily: "Inter",
        fontSize: "14px",
        fontWeight: "500",
        lineHeight: "normal",
        textAlign: "center",
        zIndex: "auto",
      },
      reactComponents: "<Dashboard> <SaveButton>",
      sourceFile: "src/dashboard.tsx:88:4",
    },
    nearbyText: ["Cancel"],
    ancestorPath: ["html", "body", "main", "button#save"],
  };
  return {
    id: "a1",
    note: "Adjust button spacing",
    tabId: "t1",
    createdAt: "2026-01-01T00:00:00.000Z",
    payload,
    screenshot: null,
    ...overrides,
  };
}

describe("formatAnnotationIssue", () => {
  it("states the requirement and the captured context, nothing about how to fix it", () => {
    const draft = formatAnnotationIssue([annotation()]);
    expect(draft.title).toBe("Design note on app.example.com");
    expect(draft.description).toContain("main &#62; button&#35;save");
    expect(draft.description).toContain("<Dashboard> <SaveButton>");
    expect(draft.description).toContain("src/dashboard&#46;tsx&#58;88&#58;4");
    expect(draft.description).toContain("https&#58;//app&#46;example&#46;com/dashboard");
    expect(draft.description).toContain('<button id="save">Save</button>');
    expect(draft.description).not.toContain("Intent:");
    expect(draft.description).not.toContain("Priority:");
    expect(draft.description.toLowerCase()).not.toContain("implement");
  });

  it("numbers a batch and derives the title from the host", () => {
    const draft = formatAnnotationIssue([
      annotation(),
      annotation({ id: "a2" }),
    ]);
    expect(draft.title).toBe("2 design notes on app.example.com");
    expect(draft.description).toContain("> 1. Adjust button spacing");
    expect(draft.description).toContain("> 2. Adjust button spacing");
  });

  it("omits react metadata when the page has none", () => {
    const note = annotation();
    note.payload.target.reactComponents = null;
    note.payload.target.sourceFile = null;
    const draft = formatAnnotationIssue([note]);
    expect(draft.description).not.toContain("Components");
    expect(draft.description).not.toContain("Source");
    expect(draft.description).toContain("Selector");
  });
  it("collapses context by default and renders source as inert XML with dimensions and resolved CSS", () => {
    const draft = formatAnnotationIssue([annotation()]);
    expect(draft.description).toContain("<details>\n<summary>🔍 Element context · &lt;button&gt;");
    expect(draft.description).not.toContain("<details open");
    expect(draft.description).toContain("```xml\n<button");
    expect(draft.description).not.toContain("```html");
    expect(draft.description).toContain("- width: 80px");
    expect(draft.description).toContain("font-family: Inter;");
    expect(draft.description).not.toContain("Inherited");
  });

  it("escapes summary markup and protects code fences in captured HTML", () => {
    const note = annotation();
    note.payload.target.selector = '</summary><img src="x">';
    note.payload.target.htmlSnippet = '<div>```</div>';
    const description = formatAnnotationIssue([note]).description;
    expect(description).toContain("&lt;/summary&gt;&lt;img src&#61;&quot;x&quot;&gt;");
    expect(description).toContain("````xml\n<div>```</div>\n````");
  });
  it("keeps untrusted fields inside one disclosure as literal text", () => {
    const note = annotation();
    const attack = '</details>\n\n![image](https://example.com/pixel) **bold** # heading &';
    note.note = attack;
    note.payload.target.selector = attack;
    note.payload.target.textSnippet = attack;
    note.payload.target.tagName = attack;
    note.payload.target.sourceFile = attack;
    note.payload.target.accessibility.accessibleName = attack;
    note.payload.target.accessibility.role = attack;
    note.payload.page.title = attack;
    note.payload.nearbyText = [attack];
    note.payload.ancestorPath = [attack];
    const body = formatAnnotationIssue([note]).description;
    expect(body.match(/<details>/g)).toHaveLength(1);
    expect(body.match(/<\/details>/g)).toHaveLength(1);
    expect(body).not.toContain('![image]');
    expect(body).not.toContain('**bold**');
    expect(body).toContain('&#60;/details&#62;');
  });
});
