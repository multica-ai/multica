// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { readZip } from "@multica/core/appearance";
import { exportMarkdownDoc, exportMarkdownFolder, fileStem, readMarkdownFile } from "./markdown-files";

const { getDoc, listDocTree, download } = vi.hoisted(() => ({
  getDoc: vi.fn(), listDocTree: vi.fn(), download: vi.fn(),
}));
vi.mock("@multica/core/api", () => ({ api: { getDoc, listDocTree } }));
vi.mock("../../editor/utils/mermaid-export", () => ({ downloadBlob: download }));
afterEach(() => vi.resetAllMocks());

it("imports the filename and Markdown body, including whitespace and Unicode", async () => {
  const content = "# 苗圃\r\n\r\n- [ ] 🌱\r\n";
  const file = new File(["\ufeff" + content], "Field notes.MARKDOWN");
  await expect(readMarkdownFile(file, "invalid", "too long")).resolves.toEqual({ title: "Field notes", content });
});

it("rejects unsupported extensions, malformed UTF-8, NULs and oversized bodies", async () => {
  for (const file of [new File(["a"], "note.txt"), new File([new Uint8Array([0xff])], "note.md"), new File(["x\0y"], "note.md")]) {
    await expect(readMarkdownFile(file, "invalid", "too long")).rejects.toThrow("invalid");
  }
  await expect(readMarkdownFile(new File(["🌱".repeat(65_536)], "unicode.md"), "invalid", "too long")).resolves.toHaveProperty("title", "unicode");
  await expect(readMarkdownFile(new File(["x".repeat(65_537)], "long.md"), "invalid", "too long")).rejects.toThrow("too long");
});

it("fetches a saved document before downloading Markdown under a portable name", async () => {
  getDoc.mockResolvedValue({ title: "../Field/notes", content: "**Ready**\n" });
  await exportMarkdownDoc("field", "Untitled");
  expect(getDoc).toHaveBeenCalledWith("field", { flush: true });
  const [blob, name] = download.mock.calls[0]!;
  expect(name).toBe("-Field-notes.md");
  expect(await blob.text()).toBe("**Ready**\n");
  expect(fileStem("con.txt", "Untitled")).toBe("_con.txt");
  expect(fileStem("..", "Untitled")).toBe("Untitled");
  expect(new TextEncoder().encode(fileStem("🌱".repeat(300), "Untitled")).length).toBeLessThan(240);
});

it("archives only descendants with distinct, safe names across files and directories", async () => {
  listDocTree.mockResolvedValue({
    folders: [
      { id: "root", title: "Field notes", parentId: null, visibility: "private" },
      { id: "sub", title: "Plan.md", parentId: "root" },
      { id: "other", title: "Other", parentId: null },
    ],
    docs: [
      { id: "a", folderId: "root" }, { id: "b", folderId: "root" },
      { id: "c", folderId: "sub" }, { id: "unrelated", folderId: "other" },
    ],
  });
  getDoc.mockImplementation(async (id: string) => ({
    folderId: id === "c" ? "sub" : "root", title: id === "c" ? "../Seed" : "plan", content: id, visibility: "private",
  }));
  await exportMarkdownFolder("root", "Untitled", "unavailable", "too large");
  expect(getDoc.mock.calls.map(([id]) => id)).toEqual(["a", "b", "c"]);
  const [archive, name] = download.mock.calls[0]!;
  expect(name).toBe("Field notes.zip");
  const result = await readZip(new Uint8Array(await archive.arrayBuffer()), 2048);
  expect(result.ok && result.files.map((f) => [f.path, new TextDecoder().decode(f.data)])).toEqual([
    ["plan (2).md", "a"], ["plan (3).md", "b"], ["Plan.md/-Seed.md", "c"],
  ]);
});

it("aborts the entire download when a descendant becomes inaccessible or moves", async () => {
  listDocTree.mockResolvedValue({
    folders: [{ id: "root", title: "Notes", parentId: null, visibility: "workspace" }],
    docs: [{ id: "a", folderId: "root" }, { id: "b", folderId: "root" }],
  });
  const first = { folderId: "root", title: "a", content: "# Note", visibility: "workspace" };
  getDoc.mockResolvedValueOnce(first).mockRejectedValueOnce(new Error("permission denied"));
  await expect(exportMarkdownFolder("root", "Untitled", "unavailable", "too large")).rejects.toThrow("permission denied");
  getDoc.mockResolvedValueOnce(first).mockResolvedValueOnce({ ...first, folderId: "elsewhere" });
  await expect(exportMarkdownFolder("root", "Untitled", "unavailable", "too large")).rejects.toThrow("unavailable");
  expect(download).not.toHaveBeenCalled();
});

it("declines paths that the ZIP writer cannot represent", async () => {
  const folders = Array.from({ length: 300 }, (_, i) => ({
    id: String(i), parentId: i ? String(i - 1) : null, title: "a".repeat(230),
  }));
  listDocTree.mockResolvedValue({ folders, docs: [] });
  await expect(exportMarkdownFolder("0", "Untitled", "unavailable", "too large")).rejects.toThrow("too large");
  expect(download).not.toHaveBeenCalled();
});
