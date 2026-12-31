import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { EditorContent, useEditor, type Editor } from "@tiptap/react";
import { Attachment } from "../attachment";
import { createEditorExtensions } from "./index";

vi.mock("@multica/core/config", () => ({
  useConfigStore: (selector: (state: { cdnDomain: string }) => unknown) =>
    selector({ cdnDomain: "" }),
  configStore: { getState: () => ({ cdnDomain: "" }) },
}));

vi.mock("@multica/core/api", () => ({
  api: {
    getBaseUrl: () => "",
    getAttachmentTextContent: vi.fn(),
  },
  PreviewTooLargeError: class extends Error {},
  PreviewUnsupportedError: class extends Error {},
}));

vi.mock("../../i18n", async () => {
  const editor = (await import("../../locales/en/editor.json")).default;
  return {
    useT: () => ({
      t: (select: (bundle: typeof editor) => string) => select(editor),
    }),
  };
});

function TestImageEditor({
  markdown,
  onReady,
}: {
  markdown: string;
  onReady: (ed: Editor) => void;
}) {
  const editor = useEditor({
    extensions: createEditorExtensions({
      placeholder: "",
      enableSlashCommands: false,
      onUploadFileRef: { current: undefined },
    }),
    content: markdown,
    contentType: "markdown",
    onCreate: ({ editor: created }) => onReady(created),
  });
  return <EditorContent editor={editor} />;
}

afterEach(() => {
  document.body.innerHTML = "";
});

describe("Image inline caption & resize handle guardrails", () => {
  it("keeps paste events inside the caption input from replacing the selected image node", async () => {
    let editor: Editor | null = null;
    const qc = new QueryClient();
    render(
      <QueryClientProvider client={qc}>
        <TestImageEditor
          markdown='![diagram](https://cdn.example.com/chart.png "Initial")'
          onReady={(ed) => {
            editor = ed;
          }}
        />
      </QueryClientProvider>,
    );

    const captionInput = await screen.findByLabelText("Image caption");
    expect(editor).not.toBeNull();

    // Select the image node as happens when a user clicks an image before editing caption.
    editor!.commands.setNodeSelection(0);
    captionInput.focus();

    const pasteEvent = new Event("paste", { bubbles: true, cancelable: true });
    Object.defineProperty(pasteEvent, "clipboardData", {
      value: {
        files: [],
        getData: (type: string) => (type === "text/plain" ? "Pasted caption" : ""),
      },
    });
    captionInput.dispatchEvent(pasteEvent);

    // ProseMirror / markdownPaste must NOT have replaced the image node with text.
    const nodes = editor!.getJSON().content ?? [];
    expect(nodes.some((n) => n.type === "image")).toBe(true);
  });

  it("ignores 0px resize handle clicks and pointercancel, and only commits on real drag release", () => {
    const onResize = vi.fn();
    const qc = new QueryClient();
    const { container } = render(
      <QueryClientProvider client={qc}>
        <Attachment
          attachment={{
            kind: "url",
            url: "https://cdn.example.com/chart.png",
            filename: "chart.png",
            forceKind: "image",
          }}
          editable
          selected
          onResize={onResize}
        />
      </QueryClientProvider>,
    );

    const figure = container.querySelector(".image-figure") as HTMLElement;
    const parent = figure.parentElement as HTMLElement;
    vi.spyOn(figure, "getBoundingClientRect").mockReturnValue({
      width: 400,
      height: 200,
      top: 0,
      left: 0,
      right: 400,
      bottom: 200,
      x: 0,
      y: 0,
      toJSON: () => {},
    });
    vi.spyOn(parent, "getBoundingClientRect").mockReturnValue({
      width: 640,
      height: 200,
      top: 0,
      left: 0,
      right: 640,
      bottom: 200,
      x: 0,
      y: 0,
      toJSON: () => {},
    });

    const rightHandle = screen.getByLabelText("Resize image from right edge");

    // 1. Plain click without dragging (0px) must not emit onResize
    fireEvent.pointerDown(rightHandle, { clientX: 400, pointerId: 1 });
    fireEvent.pointerUp(window, { clientX: 400, pointerId: 1 });
    expect(onResize).not.toHaveBeenCalled();

    // 2. Drag interrupted by pointercancel must not emit onResize
    fireEvent.pointerDown(rightHandle, { clientX: 400, pointerId: 2 });
    fireEvent.pointerMove(window, { clientX: 450, pointerId: 2 });
    fireEvent.pointerCancel(window, { pointerId: 2 });
    expect(onResize).not.toHaveBeenCalled();

    // 3. Real drag released on pointerup commits updated width (400 + 2*40 = 480)
    fireEvent.pointerDown(rightHandle, { clientX: 400, pointerId: 3 });
    fireEvent.pointerMove(window, { clientX: 440, pointerId: 3 });
    fireEvent.pointerUp(window, { clientX: 440, pointerId: 3 });
    expect(onResize).toHaveBeenCalledTimes(1);
    expect(onResize).toHaveBeenCalledWith(480);
  });
});
