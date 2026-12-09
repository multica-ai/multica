import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { EditorContent, useEditor } from "@tiptap/react";
import { createEditorExtensions } from "./index";

vi.mock("../../i18n", async () => {
  const editor = (await import("../../locales/en/editor.json")).default;
  return {
    useT: () => ({
      t: (select: (bundle: typeof editor) => string) => select(editor),
    }),
  };
});

function TestCodeEditor({
  markdown,
  editable = true,
  onMarkdown,
}: {
  markdown: string;
  editable?: boolean;
  onMarkdown?: (md: string) => void;
}) {
  const editor = useEditor({
    editable,
    extensions: createEditorExtensions({
      placeholder: "",
      enableSlashCommands: false,
      onUploadFileRef: { current: undefined },
    }),
    content: markdown,
    contentType: "markdown",
    onUpdate: ({ editor: e }) => onMarkdown?.(e.getMarkdown().trim()),
  });
  return <EditorContent editor={editor} />;
}

afterEach(() => {
  document.body.innerHTML = "";
});

describe("CodeBlockView interactive language picker", () => {
  it("opens searchable picker in editable mode and updates markdown fence language", async () => {
    let latestMd = "";
    render(
      <TestCodeEditor
        markdown={"```ts\nconst x = 1;\n```"}
        onMarkdown={(md) => {
          latestMd = md;
        }}
      />,
    );

    const trigger = await screen.findByRole("button", { name: "Select language" });
    expect(trigger.textContent).toContain("TypeScript");

    fireEvent.click(trigger);
    const search = await screen.findByPlaceholderText("Search language...");
    fireEvent.change(search, { target: { value: "python" } });

    const pythonOption = await screen.findByRole("option", { name: "Python" });
    fireEvent.click(pythonOption);

    expect(latestMd).toBe("```python\nconst x = 1;\n```");
    await vi.waitFor(() => {
      expect(screen.getByRole("button", { name: "Select language" }).textContent).toContain("Python");
    });
  });

  it("keeps a static label with no language picker in readonly mode", async () => {
    render(<TestCodeEditor markdown={"```go\nfmt.Println()\n```"} editable={false} />);
    await screen.findByText("go");
    expect(screen.queryByRole("button", { name: "Select language" })).toBeNull();
  });
});
