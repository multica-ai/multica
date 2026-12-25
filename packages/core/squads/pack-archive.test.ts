// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  buildSquadImportIssuePayload,
  parseGitHubSquadUrl,
  prepareSquadArchiveFromDataTransfer,
  prepareSquadArchiveFromEntries,
  wrapExistingSquadArchive,
  type DroppedFileSystemEntry,
} from "./pack-archive";

describe("squad pack-archive", () => {
  const enc = new TextEncoder();

  it("packs a SQUAD.md folder into a .squad archive and derives the squad name", () => {
    const res = prepareSquadArchiveFromEntries([
      {
        relativePath: "jsquad/SQUAD.md",
        data: enc.encode("---\nname: JSquad\nmode: direct\n---\n\nRules here.\n"),
      },
      {
        relativePath: "jsquad/agents/xeon.md",
        data: enc.encode("---\nname: Xeon\n---\n\nLead.\n"),
      },
      {
        relativePath: "jsquad/skills/guardrails/SKILL.md",
        data: enc.encode("---\nname: guardrails\n---\n\nCheck.\n"),
      },
      {
        relativePath: "jsquad/.DS_Store",
        data: enc.encode("ignore"),
      },
    ]);

    expect(res.ok).toBe(true);
    if (!res.ok) return;
    expect(res.preview.squadName).toBe("JSquad");
    expect(res.preview.filename).toBe("jsquad.squad");
    expect(res.preview.fileCount).toBe(3);
    expect(res.file.size).toBeGreaterThan(0);
  });

  it("rejects a folder missing SQUAD.md", () => {
    const res = prepareSquadArchiveFromEntries([
      { relativePath: "foo/README.md", data: enc.encode("hello") },
    ]);
    expect(res).toEqual({ ok: false, error: "missing_squad_md" });
  });

  it("validates archive extensions", () => {
    const good = wrapExistingSquadArchive(new File(["zipdata"], "jsquad.squad"));
    expect(good.ok).toBe(true);
    if (good.ok) expect(good.preview.squadName).toBe("jsquad");

    const bad = wrapExistingSquadArchive(new File(["txt"], "notes.txt"));
    expect(bad).toEqual({ ok: false, error: "invalid_extension" });
  });

  it("parses single-repo and subdirectory GitHub squad URLs and rejects credentials or query tokens", () => {
    expect(parseGitHubSquadUrl("https://github.com/multica-ai/jsquad")).toEqual({
      ok: true,
      normalizedUrl: "https://github.com/multica-ai/jsquad",
      displayName: "jsquad",
    });
    expect(
      parseGitHubSquadUrl("https://github.com/multica-ai/squads/tree/main/squads/frontend"),
    ).toEqual({
      ok: true,
      normalizedUrl: "https://github.com/multica-ai/squads/tree/main/squads/frontend",
      displayName: "frontend",
    });
    expect(parseGitHubSquadUrl("https://example.com/not-github")).toEqual({
      ok: false,
      reason: "invalid",
    });
    expect(
      parseGitHubSquadUrl("https://ghp_1234567890abcdefghijklmnopqrstuvwxyz@github.com/multica-ai/jsquad"),
    ).toEqual({
      ok: false,
      reason: "credentials",
    });
    expect(
      parseGitHubSquadUrl("https://github.com/multica-ai/jsquad?token=secret123"),
    ).toEqual({
      ok: false,
      reason: "credentials",
    });
    expect(
      parseGitHubSquadUrl("https://github.com/multica-ai/jsquad#token=secret123"),
    ).toEqual({
      ok: false,
      reason: "credentials",
    });
  });

  it("refuses to embed credential-bearing GitHub URLs into an import issue payload", () => {
    expect(() =>
      buildSquadImportIssuePayload({
        squadName: "JSquad",
        titlePrefix: "Import squad",
        source: {
          kind: "github",
          url: "https://user:secret@github.com/multica-ai/jsquad?token=tok123",
        },
      }),
    ).toThrow(/credentials/i);
  });

  it("packs a dragged directory via FileSystemDirectoryEntry through the same pipeline", async () => {
    const makeFileEntry = (name: string, text: string): DroppedFileSystemEntry => ({
      isFile: true,
      isDirectory: false,
      name,
      file: (resolve) => resolve(new File([text], name)),
    });
    const makeDirEntry = (
      name: string,
      children: DroppedFileSystemEntry[],
    ): DroppedFileSystemEntry => ({
      isFile: false,
      isDirectory: true,
      name,
      createReader: () => {
        let done = false;
        return {
          readEntries: (resolve) => {
            if (done) {
              resolve([]);
              return;
            }
            done = true;
            resolve(children);
          },
        };
      },
    });

    const folder = makeDirEntry("my-squad", [
      makeFileEntry("SQUAD.md", "---\nname: Dropped Squad\nmode: direct\n---\n\nRules.\n"),
      makeDirEntry("agents", [
        makeFileEntry("lead.md", "---\nname: Lead\n---\n\nLead instructions.\n"),
      ]),
    ]);

    const res = await prepareSquadArchiveFromDataTransfer({
      items: [{ kind: "file", webkitGetAsEntry: () => folder }],
    });
    expect(res).not.toBeNull();
    expect(res?.ok).toBe(true);
    if (res && res.ok) {
      expect(res.preview.squadName).toBe("Dropped Squad");
      expect(res.preview.filename).toBe("dropped-squad.squad");
      expect(res.preview.source).toBe("folder");
      expect(res.preview.fileCount).toBe(2);
    }
  });

  it("builds structured agent import issue payload with customization notes", () => {
    const payload = buildSquadImportIssuePayload({
      squadName: "JSquad",
      titlePrefix: "Import squad: ",
      source: {
        kind: "attachment",
        filename: "jsquad.squad",
        attachmentId: "att-123",
        attachmentUrl: "/api/attachments/att-123/download",
      },
      sourceWorkspaceName: "Multica",
      customization: "Rename to Frontend Squad",
    });
    expect(payload.title).toBe("Import squad: JSquad");
    expect(payload.description).toContain("!file[jsquad.squad](/api/attachments/att-123/download)");
    expect(payload.description).toContain("att-123");
    expect(payload.description).toContain("Rename to Frontend Squad");
    expect(payload.description).toContain("multica-platform");
  });
});
