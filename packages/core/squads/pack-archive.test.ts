// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  buildSquadImportIssuePayload,
  parseGitHubSquadUrl,
  prepareSquadArchiveFromEntries,
  wrapExistingSquadArchive,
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

  it("parses single-repo and subdirectory GitHub squad URLs", () => {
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
    expect(parseGitHubSquadUrl("https://example.com/not-github")).toEqual({ ok: false });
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
