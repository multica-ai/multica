// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { RuntimeModel } from "@multica/core/types";
import {
  antigravityInheritedThinkingLevel,
  findModelCapabilityEntry,
  modelIdForCapabilityLookup,
} from "./model-capability";

const CLAUDE_MODELS: RuntimeModel[] = [
  { id: "claude-opus-5", label: "Claude Opus 5" },
];

describe("model capability lookup", () => {
  it("inherits a base Claude model for valid context-window tags", () => {
    expect(modelIdForCapabilityLookup("claude", "claude-opus-5[1m]")).toBe(
      "claude-opus-5",
    );
    expect(modelIdForCapabilityLookup("claude", "claude-opus-5[500k]")).toBe(
      "claude-opus-5",
    );
    expect(
      findModelCapabilityEntry(
        CLAUDE_MODELS,
        "claude-opus-5[1m]",
        "claude",
      )?.id,
    ).toBe("claude-opus-5");
  });

  it("keeps malformed Claude tags and other providers exact", () => {
    expect(
      modelIdForCapabilityLookup("claude", "claude-opus-5[weird]"),
    ).toBe("claude-opus-5[weird]");
    expect(modelIdForCapabilityLookup("codex", "gpt-5.6-sol[1m]")).toBe(
      "gpt-5.6-sol[1m]",
    );
    expect(
      findModelCapabilityEntry(
        CLAUDE_MODELS,
        "claude-opus-5[weird]",
        "claude",
      ),
    ).toBeUndefined();
  });

  // MUL-6961: discovery reports what the CLI actually runs, so a catalog id can
  // now carry the tag itself. Both sides need normalizing — matching only the
  // query side would hide the effort picker for the model the user just picked.
  it("matches a tagged catalog entry from either spelling", () => {
    const TAGGED: RuntimeModel[] = [
      { id: "claude-opus-5[1m]", label: "Opus (1M context)", provider: "anthropic" },
      { id: "claude-sonnet-5", label: "Sonnet", provider: "anthropic" },
    ];
    expect(
      findModelCapabilityEntry(TAGGED, "claude-opus-5[1m]", "claude")?.id,
    ).toBe("claude-opus-5[1m]");
    // An agent pinned before discovery landed stores the untagged id, and must
    // still resolve to the tagged entry rather than losing its picker.
    expect(
      findModelCapabilityEntry(TAGGED, "claude-opus-5", "claude")?.id,
    ).toBe("claude-opus-5[1m]");
    // Untagged entries keep matching exactly.
    expect(
      findModelCapabilityEntry(TAGGED, "claude-sonnet-5", "claude")?.id,
    ).toBe("claude-sonnet-5");
  });

  it("matches Antigravity models exact-first and only maps valid advertised effort suffixes", () => {
    const AGY_MODELS: RuntimeModel[] = [
      {
        id: "gemini-4-neon",
        label: "Gemini 4 Neon",
        provider: "antigravity",
        thinking: {
          supported_levels: [
            { value: "low", label: "Low" },
            { value: "high", label: "High" },
            { value: "xhigh", label: "Extra high" },
            { value: "ultra", label: "Ultra" },
          ],
        },
      },
      {
        id: "gemini-3.1-pro",
        label: "Gemini 3.1 Pro",
        provider: "antigravity",
        thinking: {
          supported_levels: [
            { value: "low", label: "Low" },
            { value: "high", label: "High" },
          ],
        },
      },
      {
        id: "claude-opus-4-6-thinking",
        label: "Claude Opus 4.6 (Thinking)",
        provider: "antigravity",
      },
    ];

    const neonHigh = findModelCapabilityEntry(AGY_MODELS, "gemini-4-neon-high", "antigravity");
    expect(neonHigh?.id).toBe("gemini-4-neon");
    expect(antigravityInheritedThinkingLevel(neonHigh, "gemini-4-neon-high", "antigravity")).toEqual({
      value: "high",
      label: "High",
    });

    // Any catalog-advertised level suffix (not just a hardcoded list) resolves.
    const neonUltra = findModelCapabilityEntry(AGY_MODELS, "gemini-4-neon-ultra", "antigravity");
    expect(neonUltra?.id).toBe("gemini-4-neon");
    expect(antigravityInheritedThinkingLevel(neonUltra, "gemini-4-neon-ultra", "antigravity")).toEqual({
      value: "ultra",
      label: "Ultra",
    });

    const neonBase = findModelCapabilityEntry(AGY_MODELS, "gemini-4-neon", "antigravity");
    expect(neonBase?.id).toBe("gemini-4-neon");
    expect(antigravityInheritedThinkingLevel(neonBase, "gemini-4-neon", "antigravity")).toBeUndefined();

    // Unsupported suffix for Pro stays fail-closed (mirrors antigravityModelError).
    expect(
      findModelCapabilityEntry(AGY_MODELS, "gemini-3.1-pro-xhigh", "antigravity"),
    ).toBeUndefined();

    // Legacy ungrouped CLI catalog prefers exact match over suffix stripping.
    const LEGACY_UNGROUPED: RuntimeModel[] = [
      { id: "gemini-3.1-pro-high", label: "Gemini 3.1 Pro (High)", provider: "antigravity" },
      { id: "gemini-3.1-pro-low", label: "Gemini 3.1 Pro (Low)", provider: "antigravity" },
    ];
    const proLow = findModelCapabilityEntry(LEGACY_UNGROUPED, "gemini-3.1-pro-low", "antigravity");
    expect(proLow?.id).toBe("gemini-3.1-pro-low");
    expect(antigravityInheritedThinkingLevel(proLow, "gemini-3.1-pro-low", "antigravity")).toBeUndefined();

    // modelIdForCapabilityLookup keeps non-Claude providers exact.
    expect(
      modelIdForCapabilityLookup("antigravity", "gemini-4-neon-high"),
    ).toBe("gemini-4-neon-high");
    expect(
      modelIdForCapabilityLookup("antigravity", "claude-opus-4-6-thinking"),
    ).toBe("claude-opus-4-6-thinking");
    expect(modelIdForCapabilityLookup("codex", "gpt-5-high")).toBe("gpt-5-high");
  });
});
