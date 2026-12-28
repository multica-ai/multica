// @vitest-environment node
import { describe, expect, it } from "vitest";
import { gzipSync, strToU8, zipSync } from "fflate";
import {
  buildArchiveTree,
  gunzipBounded,
  normalizeArchivePath,
  parseArchive,
  parsePaxHeader,
} from "./parse-archive";
import { PreviewBudgetExceededError } from "./zip-budget";

function buildMinimalTar(files: Array<{ name: string; content: string }>): Uint8Array {
  const blocks: Uint8Array[] = [];
  for (const file of files) {
    const data = strToU8(file.content);
    const header = new Uint8Array(512);
    header.set(strToU8(file.name).subarray(0, 100), 0);
    header.set(strToU8("0000644\0"), 100);
    header.set(strToU8("0000000\0"), 108);
    header.set(strToU8("0000000\0"), 116);
    header.set(strToU8(data.length.toString(8).padStart(11, "0") + "\0"), 124);
    header.set(strToU8("00000000000\0"), 136);
    header[156] = "0".charCodeAt(0);
    header.set(strToU8("ustar\0"), 257);
    header.set(strToU8("00"), 263);
    blocks.push(header);
    const paddedSize = Math.ceil(data.length / 512) * 512;
    const body = new Uint8Array(paddedSize);
    body.set(data, 0);
    blocks.push(body);
  }
  blocks.push(new Uint8Array(1024));
  const total = blocks.reduce((sum, b) => sum + b.length, 0);
  const out = new Uint8Array(total);
  let offset = 0;
  for (const block of blocks) {
    out.set(block, offset);
    offset += block.length;
  }
  return out;
}

function toArrayBuffer(u8: Uint8Array): ArrayBuffer {
  const copy = new Uint8Array(u8.byteLength);
  copy.set(u8);
  return copy.buffer;
}

describe("normalizeArchivePath", () => {
  it("strips traversal segments, leading slashes, and macOS clutter", () => {
    expect(normalizeArchivePath("/../../etc/passwd")).toBe("etc/passwd");
    expect(normalizeArchivePath("dir\\sub\\file.txt")).toBe("dir/sub/file.txt");
    expect(normalizeArchivePath("__MACOSX/._README.md")).toBeNull();
    expect(normalizeArchivePath("folder/.DS_Store")).toBeNull();
    expect(normalizeArchivePath("/")).toBeNull();
  });
});

describe("parseArchive", () => {
  it("indexes ZIP entries without upfront extraction and reads entries on demand", async () => {
    const zipped = zipSync({
      "README.md": strToU8("# Hello ZIP"),
      "src/index.ts": strToU8("export const x = 1;"),
      "__MACOSX/._README.md": strToU8("junk"),
    });

    const parsed = await parseArchive(toArrayBuffer(zipped), "zip");
    expect(parsed.truncated).toBe(false);
    expect(parsed.entries.map((e) => e.path)).toEqual(["README.md", "src/index.ts"]);

    const readmeBytes = await parsed.entries[0]!.readBytes();
    expect(new TextDecoder().decode(readmeBytes)).toBe("# Hello ZIP");

    const tree = buildArchiveTree(parsed.entries);
    // Folders sort before files.
    expect(tree.map((n) => `${n.kind}:${n.name}`)).toEqual(["dir:src", "file:README.md"]);
  });

  it("parses .tar and .tar.gz archives", async () => {
    const tar = buildMinimalTar([
      { name: "docs/guide.md", content: "# Guide" },
      { name: "data.json", content: '{"ok":true}' },
    ]);

    const parsedTar = await parseArchive(toArrayBuffer(tar), "tar");
    expect(parsedTar.entries.map((e) => e.path)).toEqual(["docs/guide.md", "data.json"]);
    expect(new TextDecoder().decode(await parsedTar.entries[1]!.readBytes())).toBe('{"ok":true}');

    const tgz = gzipSync(tar);
    const parsedTgz = await parseArchive(toArrayBuffer(tgz), "targz");
    expect(parsedTgz.entries.map((e) => e.path)).toEqual(["docs/guide.md", "data.json"]);
    expect(new TextDecoder().decode(await parsedTgz.entries[0]!.readBytes())).toBe("# Guide");
  });

  it("slices POSIX PAX headers by UTF-8 byte length so CJK paths never bleed", () => {
    const encoder = new TextEncoder();
    const makePaxRecord = (key: string, value: string): Uint8Array => {
      const body = encoder.encode(` ${key}=${value}\n`);
      let len = body.length + String(body.length).length;
      if (String(len).length !== String(body.length).length) {
        len = body.length + String(len).length;
      }
      return encoder.encode(`${len} ${key}=${value}\n`);
    };
    const r1 = makePaxRecord("path", "文档/指南.md");
    const r2 = makePaxRecord("mtime", "1700000000");
    const combined = new Uint8Array(r1.length + r2.length);
    combined.set(r1, 0);
    combined.set(r2, r1.length);

    const pax = parsePaxHeader(combined);
    expect(pax.path).toBe("文档/指南.md");
    expect(pax.mtime).toBe("1700000000");
  });

  it("aborts chunked gunzip early when inflated output exceeds budget", async () => {
    // 256 KiB of zeros compresses to a tiny gzip payload.
    const big = new Uint8Array(256 * 1024);
    const gz = gzipSync(big);
    await expect(gunzipBounded(gz, 64 * 1024)).rejects.toBeInstanceOf(
      PreviewBudgetExceededError,
    );
  });
});
