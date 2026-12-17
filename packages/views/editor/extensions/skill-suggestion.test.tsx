import { render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { Editor } from "@tiptap/core";
import StarterKit from "@tiptap/starter-kit";
import { I18nProvider } from "@multica/core/i18n/react";
import enEditor from "../../locales/en/editor.json";
import {
  buildSkillPickerItems,
  createSkillSuggestionExtension,
  isDollarBoundary,
  SkillPickerList,
} from "./skill-suggestion";
import {
  armSuggestionTrigger,
  SuggestionTriggerArmingExtension,
} from "./suggestion-trigger-arming";

beforeAll(() => {
  Element.prototype.scrollIntoView = vi.fn();
});

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={{ en: { editor: enEditor } }}>
      {children}
    </I18nProvider>
  );
}

describe("buildSkillPickerItems", () => {
  const targetSkills = [
    { id: "s1", name: "pr-review", description: "Code review workflow", enabled: true },
    { id: "s2", name: "disabled-skill", description: "Hidden because disabled", enabled: false },
    { id: "s3", name: "restricted-skill", description: "Hidden because restricted", enabled: true, restricted: true },
  ];

  const workspaceSkills = [
    { id: "s1", name: "pr-review", description: "Code review workflow" },
    { id: "s4", name: "ui-design-mocks", description: "Interactive UI prototypes" },
    { id: "s5", name: "发布检查", description: "发版前生产安全核验" },
  ];

  it("groups target-agent enabled skills first and deduplicates workspace ephemeral skills", () => {
    const items = buildSkillPickerItems(targetSkills, workspaceSkills, "");
    expect(items.map((i) => `${i.group}:${i.id}`)).toEqual([
      "agent:s1",
      "workspace:s4",
      "workspace:s5",
    ]);
  });

  it("supports substring, description, and Chinese pinyin matching across both groups", () => {
    expect(buildSkillPickerItems(targetSkills, workspaceSkills, "mock").map((i) => i.id)).toEqual(["s4"]);
    expect(buildSkillPickerItems(targetSkills, workspaceSkills, "fbjc").map((i) => i.id)).toEqual(["s5"]);
    expect(buildSkillPickerItems(targetSkills, workspaceSkills, "prototype").map((i) => i.id)).toEqual(["s4"]);
  });
});

describe("SkillPickerList modes", () => {
  const items = [
    {
      id: "s4",
      label: "ui-design-mocks",
      description: "Interactive UI prototypes",
      group: "workspace" as const,
    },
  ];

  it("labels unbound workspace skills as mounted for this turn in execute mode", () => {
    render(
      <I18nWrapper>
        <SkillPickerList items={items} query="" command={vi.fn()} mode="execute" />
      </I18nWrapper>,
    );
    expect(screen.getByText(enEditor.skill_picker.group_workspace)).toBeInTheDocument();
  });

  it("labels unbound workspace skills as reference only in reference mode", () => {
    render(
      <I18nWrapper>
        <SkillPickerList items={items} query="" command={vi.fn()} mode="reference" />
      </I18nWrapper>,
    );
    expect(screen.getByText(enEditor.skill_picker.group_workspace_reference)).toBeInTheDocument();
  });
});

describe("skill suggestion guards", () => {
  it("never triggers inside a code block or inline code mark", () => {
    const codeBlockEditor = new Editor({
      extensions: [StarterKit],
      content: "<pre><code>$s</code></pre>",
    });
    expect(isDollarBoundary(codeBlockEditor.state.doc, 1)).toBe(false);
    codeBlockEditor.destroy();

    const inlineCodeEditor = new Editor({
      extensions: [StarterKit],
      content: "<p><code>$s</code></p>",
    });
    expect(isDollarBoundary(inlineCodeEditor.state.doc, 1)).toBe(false);
    inlineCodeEditor.destroy();

    const plainEditor = new Editor({
      extensions: [StarterKit],
      content: "<p>run $s</p>",
    });
    expect(isDollarBoundary(plainEditor.state.doc, 5)).toBe(true);
    plainEditor.destroy();
  });

  it("evaluates shouldShow against transaction.doc without throwing at end of document", () => {
    const editor = new Editor({
      extensions: [
        StarterKit,
        SuggestionTriggerArmingExtension,
        createSkillSuggestionExtension({
          getTargetSkills: () => [
            { id: "s1", name: "skill-demo", description: "demo", enabled: true },
          ],
        }),
      ],
      content: "<p>hello</p>",
    });

    // Append a new paragraph with "$" whose start position exceeds the prior doc size.
    const triggerFrom = editor.state.doc.content.size + 1;
    const tr = armSuggestionTrigger(
      editor.state.tr.insert(
        editor.state.doc.content.size,
        editor.state.schema.nodes.paragraph!.create(null, editor.state.schema.text("$")),
      ),
      triggerFrom,
    );
    expect(() => editor.view.dispatch(tr)).not.toThrow();
    editor.destroy();
  });
});
