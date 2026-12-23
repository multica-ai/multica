/**
 * Markdown copy extension — make the clipboard's text/plain channel carry
 * Markdown source instead of plain textContent.
 *
 * Symmetric to markdown-paste.ts:
 *   paste:  text/plain  →  editor.markdown.parse  →  doc
 *   copy:   slice       →  editor.markdown.serialize  →  text/plain
 *           (a selection inside one code block is copied as the raw code)
 *
 * Why: ProseMirror's default clipboardTextSerializer calls Slice.textBetween,
 * which flattens every node to its inner text. Headings, lists, code blocks,
 * mentions, file cards — all lose their Markdown markers. Pasting into VS
 * Code, terminals, or messaging apps then sees only naked text.
 *
 * The text/html channel is left at ProseMirror's default so pasting back
 * into another ProseMirror editor still preserves exact node structure via
 * data-pm-slice.
 */
import { Extension } from "@tiptap/core";
import { Plugin, PluginKey } from "@tiptap/pm/state";
import type { Slice } from "@tiptap/pm/model";

// Blob URLs (blob:http://…) are process-local; never let them leave the page.
const BLOB_IMAGE_RE = /!\[[^\]]*\]\(blob:[^)]*\)\n?/g;

/**
 * The selected code when both ends of the selection sit in the same code
 * block, otherwise null. A slice always carries the ancestors of what was
 * selected; the ones it is open through were not selected themselves.
 */
function codeInsideBlock(slice: Slice): string | null {
  let content = slice.content;
  for (let open = Math.min(slice.openStart, slice.openEnd); open > 0; open--) {
    const node = content.childCount === 1 ? content.firstChild : null;
    if (!node) return null;
    if (node.type.spec.code) return node.textContent;
    content = node.content;
  }
  return null;
}

export function createMarkdownCopyExtension() {
  return Extension.create({
    name: "markdownCopy",
    addProseMirrorPlugins() {
      const { editor } = this;

      const fallback = (slice: Slice) =>
        slice.content.textBetween(0, slice.content.size, "\n\n");

      return [
        new Plugin({
          key: new PluginKey("markdownCopy"),
          props: {
            clipboardTextSerializer(slice: Slice) {
              // Code picked from inside a block is already its own source:
              // the fences were not selected, so they are not copied.
              const code = codeInsideBlock(slice);
              if (code !== null) return code;
              if (!editor.markdown) return fallback(slice);
              try {
                // Wrap slice content in a temp doc so the serializer walks
                // it like a real document. Inline-only slices auto-wrap
                // into doc → paragraph; block slices pass through.
                const doc = editor.schema.topNodeType.create(
                  null,
                  slice.content,
                );
                const md = editor.markdown.serialize(doc.toJSON());
                return md.replace(BLOB_IMAGE_RE, "").replace(/\n+$/, "");
              } catch {
                // Special selections (e.g. table cellSelection) may fail
                // schema validation when wrapped in a doc node. Fall back
                // so copy never breaks.
                return fallback(slice);
              }
            },
          },
        }),
      ];
    },
  });
}
