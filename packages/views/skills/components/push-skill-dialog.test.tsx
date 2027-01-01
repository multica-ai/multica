// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { SkillSummary } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSkills from "../../locales/en/skills.json";
import type { OriginInfo } from "../lib/origin";

vi.mock("@multica/core/api", () => ({ api: { pushSkill: vi.fn() } }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { api } from "@multica/core/api";
import { toast } from "sonner";
import { PushSkillDialog } from "./push-skill-dialog";

const pushSkill = vi.mocked(api.pushSkill);
const PR_URL = "https://github.com/acme/skills/pull/1";

const skill: SkillSummary = {
  id: "skill-1",
  workspace_id: "ws-1",
  name: "review-helper",
  description: "",
  config: {},
  created_by: "user-1",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

function renderDialog(origin: OriginInfo) {
  const onOpenChange = vi.fn();
  render(
    <I18nProvider locale="en" resources={{ en: { common: enCommon, skills: enSkills } }}>
      <QueryClientProvider client={new QueryClient()}>
        <PushSkillDialog
          skill={skill}
          origin={origin}
          wsId="ws-1"
          open
          onOpenChange={onOpenChange}
        />
      </QueryClientProvider>
    </I18nProvider>,
  );
  return onOpenChange;
}

const confirmButton = () => screen.findByRole("button", { name: "Open pull request" });

beforeEach(() => vi.clearAllMocks());

describe("PushSkillDialog", () => {
  it("pushes a GitHub skill to its source without asking for a URL", async () => {
    pushSkill.mockResolvedValue({ status: "created", source_url: "", pull_request_url: PR_URL });
    const onOpenChange = renderDialog({
      type: "github",
      source_url: "https://github.com/acme/skills",
    });
    expect(screen.queryByRole("textbox")).toBeNull();
    await userEvent.click(await confirmButton());
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
    expect(pushSkill).toHaveBeenCalledWith("skill-1", undefined);
    expect(toast.success).toHaveBeenCalledWith(
      "Pull request opened",
      expect.objectContaining({ action: expect.anything() }),
    );
  });

  it("asks an unlinked skill for the repository and keeps the dialog on failure", async () => {
    pushSkill.mockRejectedValue(new Error("not covered"));
    const onOpenChange = renderDialog({ type: "manual" });
    expect((await confirmButton()).hasAttribute("disabled")).toBe(true);
    await userEvent.type(screen.getByRole("textbox"), " https://github.com/acme/skills ");
    await userEvent.click(await confirmButton());
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("not covered"));
    expect(pushSkill).toHaveBeenCalledWith("skill-1", "https://github.com/acme/skills");
    expect(onOpenChange).not.toHaveBeenCalled();
  });
});
