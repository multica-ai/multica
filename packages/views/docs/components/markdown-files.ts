import { api } from "@multica/core/api";
import { writeZip, type ArchiveFile } from "@multica/core/appearance";
import { downloadBlob } from "../../editor/utils/mermaid-export";

const encoder = new TextEncoder();
export const maxDocCharacters = 65_536;
const markdownExtension = /\.(md|markdown)$/i;

export async function readMarkdownFile(file: File, invalidFile: string, tooLong: string) {
  if (!markdownExtension.test(file.name)) throw new Error(invalidFile);
  // Four UTF-8 bytes per character, plus an optional byte order mark.
  if (file.size > 4 * maxDocCharacters + 3) throw new Error(tooLong);
  let content: string;
  try {
    content = new TextDecoder("utf-8", { fatal: true }).decode(await file.arrayBuffer());
  } catch {
    throw new Error(invalidFile);
  }
  if (content.length > maxDocCharacters && [...content].length > maxDocCharacters) throw new Error(tooLong);
  if (content.includes("\0")) throw new Error(invalidFile);
  return { title: file.name.replace(markdownExtension, "").trim(), content };
}

export function fileStem(title: string, fallback: string): string {
  const cleaned = title.normalize("NFC")
    .replace(/[<>:"/\\|?*]|\p{Cc}|[\u202a-\u202e\u2066-\u2069]/gu, "-")
    .trim().replace(/^[. ]+|[. ]+$/g, "");
  // Leave room in a 255-byte filesystem component for the suffix and extension.
  let stem = "";
  let size = 0;
  for (const char of cleaned) {
    size += encoder.encode(char).length;
    if (size > 230) break;
    stem += char;
  }
  stem = stem.replace(/[. ]+$/, "") || fallback;
  return /^(con|prn|aux|nul|com[1-9¹²³]|lpt[1-9¹²³])(?:\.|$)/i.test(stem) ? "_" + stem : stem;
}

function uniqueName(title: string, extension: string, used: Set<string>, fallback: string) {
  const stem = fileStem(title, fallback);
  let name = stem + extension;
  for (let i = 2; used.has(name.toLowerCase()); i++) name = stem + " (" + i + ")" + extension;
  used.add(name.toLowerCase());
  return name;
}

export async function exportMarkdownDoc(id: string, fallback: string) {
  const doc = await api.getDoc(id, { flush: true });
  downloadBlob(new Blob([doc.content], { type: "text/markdown;charset=utf-8" }), fileStem(doc.title, fallback) + ".md");
}

export async function exportMarkdownFolder(folderId: string, fallback: string, unavailable: string, tooLarge: string) {
  const tree = await api.listDocTree();
  const root = tree.folders.find((f) => f.id === folderId);
  if (!root) throw new Error(unavailable);

  const foldersByParent = new Map<string | null, typeof tree.folders>();
  const docsByFolder = new Map<string | null, typeof tree.docs>();
  for (const folder of tree.folders) {
    const siblings = foldersByParent.get(folder.parentId);
    if (siblings) siblings.push(folder);
    else foldersByParent.set(folder.parentId, [folder]);
  }
  for (const doc of tree.docs) {
    const siblings = docsByFolder.get(doc.folderId);
    if (siblings) siblings.push(doc);
    else docsByFolder.set(doc.folderId, [doc]);
  }
  const files: ArchiveFile[] = [];
  let archiveSize = 22;
  const addEntry = (path: string, data: Uint8Array) => {
    const nameBytes = encoder.encode(path).length;
    archiveSize += 76 + 2 * nameBytes + data.length;
    // The writer buffers a standard ZIP in memory, with 16-bit names and entry counts.
    if (files.length >= 0xfffe || nameBytes > 0xffff || archiveSize > 128 * 1024 * 1024) {
      throw new Error(tooLarge);
    }
    files.push({ path, data });
  };
  const visited = new Set([root.id]);
  const pending = [{ id: root.id, prefix: "" }];
  while (pending.length) {
    const { id, prefix } = pending.pop()!;
    const names = new Set<string>();
    for (const folder of foldersByParent.get(id) ?? []) {
      if (visited.has(folder.id)) continue;
      visited.add(folder.id);
      const path = prefix + uniqueName(folder.title, "", names, fallback) + "/";
      addEntry(path, new Uint8Array());
      pending.push({ id: folder.id, prefix: path });
    }
    for (const summary of docsByFolder.get(id) ?? []) {
      const doc = await api.getDoc(summary.id, { flush: true });
      if (doc.folderId !== id || doc.visibility !== root.visibility) throw new Error(unavailable);
      const path = prefix + uniqueName(doc.title, ".md", names, fallback);
      addEntry(path, encoder.encode(doc.content));
    }
  }
  downloadBlob(new Blob([writeZip(files)], { type: "application/zip" }), fileStem(root.title, fallback) + ".zip");
}
