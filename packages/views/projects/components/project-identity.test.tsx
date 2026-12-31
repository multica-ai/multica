import { createRef } from "react";
import { act, fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { ProjectIdentity, type ProjectIdentityHandle } from "./project-identity";

vi.mock("@multica/ui/components/common/emoji-picker", () => ({
  EmojiPicker: ({ onSelect }: { onSelect: (emoji: string) => void }) => (
    <button type="button" onClick={() => onSelect("🌱")}>🌱</button>
  ),
}));

function setup(compact: boolean) {
  const onUpdate = vi.fn();
  const ref = createRef<ProjectIdentityHandle>();
  renderWithI18n(
    <ProjectIdentity
      ref={ref}
      project={{ title: "Launch", icon: null }}
      compact={compact}
      onUpdate={onUpdate}
    />,
  );
  return { user: userEvent.setup(), field: screen.getByRole("textbox"), onUpdate, ref };
}

for (const compact of [false, true]) {
  it(`commits one trimmed title from the ${compact ? "header" : "overview"}`, async () => {
    const { user, field, onUpdate } = setup(compact);
    await user.clear(field);
    await user.type(field, "  New name  {Enter}");
    expect(onUpdate.mock.calls).toEqual([[{ title: "New name" }]]);
  });

  it(`restores canceled and blank titles (compact=${compact})`, async () => {
    const { user, field, onUpdate } = setup(compact);
    await user.type(field, "draft{Escape}");
    expect(field).toHaveValue("Launch");
    await user.clear(field);
    await user.tab();
    expect(field).toHaveValue("Launch");
    expect(onUpdate).not.toHaveBeenCalled();
  });
}

it("waits for IME confirmation, including blur before compositionend", async () => {
  const { user, field, onUpdate } = setup(false);
  await user.click(field);
  fireEvent.compositionStart(field);
  fireEvent.change(field, { target: { value: "chun" } });
  fireEvent.keyDown(field, { key: "Enter", isComposing: true });
  await user.tab();
  expect(onUpdate).not.toHaveBeenCalled();
  fireEvent.change(field, { target: { value: "春" } });
  fireEvent.compositionEnd(field);
  expect(onUpdate.mock.calls).toEqual([[{ title: "春" }]]);
});

it("commits only the selected icon without a dialog or extra save", async () => {
  const { user, onUpdate } = setup(true);
  await user.click(screen.getByRole("button", { name: "Change icon" }));
  await user.click(await screen.findByText("🌱"));
  expect(onUpdate.mock.calls).toEqual([[{ icon: "🌱" }]]);
});

it("selects the shared header title when invoked from the menu", () => {
  const { ref, field } = setup(true);
  act(() => ref.current?.rename());
  expect(field).toHaveFocus();
  expect((field as HTMLInputElement).selectionStart).toBe(0);
  expect((field as HTMLInputElement).selectionEnd).toBe(6);
});
