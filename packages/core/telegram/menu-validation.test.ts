// @vitest-environment node
import { expect, test } from "vitest";
import { telegramMenuErrors } from "./menu-validation";
import type { TelegramMenuConfig } from "../types/telegram";
function menu(): TelegramMenuConfig {
  return {
    audience: { mode: "all_bound" },
    root_text: "Choose",
    back_text: "Back",
    pages: [
      {
        command: "tasks",
        title: "Tasks",
        actions: [{ id: "status", label: "Status", request: "Show tasks" }],
      },
    ],
  };
}
test("validates byte-limited text and Unicode page titles", () => {
  const draft = menu();
  draft.pages[0]!.title = "界".repeat(128);
  expect(telegramMenuErrors(draft)).toEqual({});
  draft.root_text = "é".repeat(257);
  draft.pages[0]!.actions[0]!.label = "界".repeat(22);
  expect(telegramMenuErrors(draft)).toEqual({
    root_text: "limit",
    "pages.0.actions.0.label": "limit",
  });
});
test("duplicate commands are invalid even when their actions differ", () => {
  const draft = menu();
  draft.pages.push({
    command: "tasks",
    title: "Other",
    actions: [{ id: "other", label: "Other", request: "Other request" }],
  });
  expect(telegramMenuErrors(draft)).toEqual({ "pages.1.command": "duplicate" });
});

test.each([0, 33])("page counts of %i have a distinct count error", (count) => {
  const draft = menu();
  draft.pages = Array.from({ length: count }, (_, i) => ({ ...menu().pages[0]!, command: `page_${i}` }));
  expect(telegramMenuErrors(draft)).toEqual({ pages: "count" });
});

test.each([0, 33])("button counts of %i have a distinct count error", (count) => {
  const draft = menu();
  draft.pages[0]!.actions = Array.from({ length: count }, (_, i) => ({ id: `button_${i}`, label: "Status", request: "Show tasks" }));
  expect(telegramMenuErrors(draft)).toEqual({ "pages.0.actions": "count" });
});
