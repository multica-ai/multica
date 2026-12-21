// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { SquadMember } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enAgents from "../../locales/en/agents.json";
import enSquads from "../../locales/en/squads.json";

const getSquadMemberEnv = vi.hoisted(() => vi.fn());
const updateSquadMemberEnv = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());
const toastSuccess = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", () => ({
  api: { getSquadMemberEnv, updateSquadMemberEnv },
}));

vi.mock("sonner", () => ({
  toast: { error: toastError, success: toastSuccess },
}));

import { SquadMemberEnvDialog } from "./squad-member-env-dialog";

const TEST_RESOURCES = { en: { common: enCommon, agents: enAgents, squads: enSquads } };

const member: SquadMember = {
  id: "row-1",
  squad_id: "squad-1",
  member_type: "agent",
  member_id: "agent-1",
  role: "reviewer",
  created_at: "2026-08-08T00:00:00Z",
  has_custom_env: true,
  custom_env_key_count: 2,
};

function renderDialog(overrides: Partial<Parameters<typeof SquadMemberEnvDialog>[0]> = {}) {
  const onClose = vi.fn();
  const onSaved = vi.fn();
  const props = { squadId: "squad-1", member, memberName: "Reviewer", onClose, onSaved, ...overrides };
  render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <SquadMemberEnvDialog {...props} />
    </I18nProvider>,
  );
  return { onClose: props.onClose, onSaved: props.onSaved };
}

async function reveal(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole("button", { name: /edit variables/i }));
  await screen.findByPlaceholderText("KEY");
}

describe("SquadMemberEnvDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    getSquadMemberEnv.mockResolvedValue({
      squad_id: "squad-1",
      member_id: "agent-1",
      custom_env: { API_KEY: "****" },
    });
    updateSquadMemberEnv.mockImplementation(async (_squadId: string, _memberId: string, data: {
      custom_env: Record<string, string>;
    }) => ({ squad_id: "squad-1", member_id: "agent-1", custom_env: data.custom_env }));
  });

  it("shows the key count and reads the variable names only when opened", async () => {
    const user = userEvent.setup();
    renderDialog();

    expect(screen.getByText("2 variables configured")).toBeInTheDocument();
    expect(getSquadMemberEnv).not.toHaveBeenCalled();

    await reveal(user);
    expect(getSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1");
    expect(screen.getByPlaceholderText("KEY")).toHaveValue("API_KEY");
    // The mask is a placeholder, not text in the field, so nothing of it can be
    // typed into or extended.
    const maskedInput = screen.getByPlaceholderText("****");
    expect(maskedInput).toHaveValue("");
    expect(maskedInput).toHaveAttribute("type", "password");
  });

  it("saves through the member env endpoint and tells the owner to refresh", async () => {
    const user = userEvent.setup();
    const { onSaved } = renderDialog();
    await reveal(user);

    await user.click(screen.getByRole("button", { name: /^add$/i }));
    await user.type(screen.getAllByPlaceholderText("KEY")[1]!, "BASE_URL");
    await user.type(screen.getByPlaceholderText("value"), "https://example.com");
    await user.click(screen.getByRole("button", { name: /^save$/i }));

    await waitFor(() => expect(updateSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1", {
      custom_env: { API_KEY: "****", BASE_URL: "https://example.com" },
    }));
    expect(onSaved).toHaveBeenCalledTimes(1);
  });

  it("closes without asking when nothing changed", async () => {
    const user = userEvent.setup();
    const { onClose } = renderDialog();
    await reveal(user);

    await user.click(screen.getByRole("button", { name: /^done$/i }));

    expect(onClose).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("Discard unsaved changes?")).not.toBeInTheDocument();
  });

  it("asks before discarding unsaved variables, and keeps them on request", async () => {
    const user = userEvent.setup();
    const { onClose } = renderDialog();
    await reveal(user);
    await user.type(screen.getByPlaceholderText("****"), "-rotated");

    await user.click(screen.getByRole("button", { name: /^done$/i }));

    expect(onClose).not.toHaveBeenCalled();
    await user.click(await screen.findByRole("button", { name: "Keep editing" }));
    expect(screen.getByPlaceholderText("value")).toHaveValue("-rotated");

    await user.click(screen.getByRole("button", { name: /^done$/i }));
    await user.click(await screen.findByRole("button", { name: /^discard$/i }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("keeps the edits on screen when the save fails", async () => {
    const user = userEvent.setup();
    updateSquadMemberEnv.mockRejectedValue(new Error("only the agent owner or a workspace owner/admin can manage this agent's env"));
    const { onSaved, onClose } = renderDialog();
    await reveal(user);
    await user.type(screen.getByPlaceholderText("****"), "-rotated");

    await user.click(screen.getByRole("button", { name: /^save$/i }));

    await waitFor(() => expect(toastError).toHaveBeenCalledWith(
      "only the agent owner or a workspace owner/admin can manage this agent's env",
    ));
    expect(screen.getByPlaceholderText("value")).toHaveValue("-rotated");
    expect(onSaved).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("submits only what was typed when a masked value is edited", async () => {
    const user = userEvent.setup();
    renderDialog();
    await reveal(user);

    await user.type(screen.getByPlaceholderText("****"), "-rotated");
    expect(screen.getByPlaceholderText("value")).toHaveValue("-rotated");

    await user.click(screen.getByRole("button", { name: /^save$/i }));
    await waitFor(() => expect(updateSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1", {
      custom_env: { API_KEY: "-rotated" },
    }));
  });

  it("submits only what was pasted when a masked value is replaced", async () => {
    const user = userEvent.setup();
    renderDialog();
    await reveal(user);

    const valueInput = screen.getByPlaceholderText("****");
    await user.click(valueInput);
    await user.paste("pasted-secret");
    expect(valueInput).toHaveValue("pasted-secret");

    await user.click(screen.getByRole("button", { name: /^save$/i }));
    await waitFor(() => expect(updateSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1", {
      custom_env: { API_KEY: "pasted-secret" },
    }));
  });

  it("submits a bulk line that extends the mask exactly as written", async () => {
    const user = userEvent.setup();
    renderDialog();
    await reveal(user);

    await user.click(screen.getByRole("button", { name: /bulk edit/i }));
    const textarea = screen.getByRole("textbox", { name: /bulk edit/i });
    await user.clear(textarea);
    await user.type(textarea, "API_KEY=****-rotated");

    await user.click(screen.getByRole("button", { name: /^save$/i }));
    await waitFor(() => expect(updateSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1", {
      custom_env: { API_KEY: "****-rotated" },
    }));
  });

  it("keeps every asterisk when the cursor sits inside a value that contains them", async () => {
    const user = userEvent.setup();
    renderDialog();
    await reveal(user);

    await user.click(screen.getByRole("button", { name: /^add$/i }));
    await user.type(screen.getAllByPlaceholderText("KEY")[1]!, "TOKEN");
    const valueInput = screen.getByPlaceholderText("value");
    await user.type(valueInput, "A****B");
    // The row holds no mask, so typing between the asterisks must not strip
    // any of them.
    await user.type(valueInput, "X", {
      initialSelectionStart: 3,
      initialSelectionEnd: 3,
    });
    expect(valueInput).toHaveValue("A**X**B");

    await user.click(screen.getByRole("button", { name: /^save$/i }));
    await waitFor(() => expect(updateSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1", {
      custom_env: { API_KEY: "****", TOKEN: "A**X**B" },
    }));
  });

  it("keeps the unselected asterisks when part of a value is replaced", async () => {
    const user = userEvent.setup();
    renderDialog();
    await reveal(user);

    await user.click(screen.getByRole("button", { name: /^add$/i }));
    await user.type(screen.getAllByPlaceholderText("KEY")[1]!, "TOKEN");
    const valueInput = screen.getByPlaceholderText("value");
    await user.type(valueInput, "A****B");
    // Replace only the middle two asterisks.
    await user.type(valueInput, "X", {
      initialSelectionStart: 2,
      initialSelectionEnd: 4,
    });
    expect(valueInput).toHaveValue("A*X*B");

    await user.click(screen.getByRole("button", { name: /^save$/i }));
    await waitFor(() => expect(updateSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1", {
      custom_env: { API_KEY: "****", TOKEN: "A*X*B" },
    }));
  });

  it("submits a value pasted over a masked row verbatim, asterisks included", async () => {
    const user = userEvent.setup();
    renderDialog();
    await reveal(user);

    const maskedInput = screen.getByPlaceholderText(
      "****",
    ) as HTMLInputElement;
    await user.click(maskedInput);
    maskedInput.setSelectionRange(0, maskedInput.value.length);
    await user.paste("A****B");
    expect(maskedInput).toHaveValue("A****B");

    await user.click(screen.getByRole("button", { name: /^save$/i }));
    await waitFor(() => expect(updateSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1", {
      custom_env: { API_KEY: "A****B" },
    }));
  });

  it("keeps an untouched mask and submits other bulk values verbatim", async () => {
    const user = userEvent.setup();
    renderDialog();
    await reveal(user);

    await user.click(screen.getByRole("button", { name: /bulk edit/i }));
    const textarea = screen.getByRole("textbox", { name: /bulk edit/i });
    await user.clear(textarea);
    await user.type(textarea, "API_KEY=****\nTOKEN=A****B");

    await user.click(screen.getByRole("button", { name: /^save$/i }));
    await waitFor(() => expect(updateSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1", {
      custom_env: { API_KEY: "****", TOKEN: "A****B" },
    }));
  });

  it("states the scope once for the member it edits", async () => {
    const user = userEvent.setup();
    renderDialog({ memberName: "Reviewer" });

    expect(screen.getByText("Injected into Reviewer when it runs as a member of this squad.")).toBeInTheDocument();
    await reveal(user);
    expect(
      screen.getByText("Same-named variables override the agent's own. Runs outside this squad are not affected."),
    ).toBeInTheDocument();
    // The agent tab's generic wording would restate what the dialog already
    // says about this squad.
    expect(screen.queryByText(/Injected into the agent process at launch/)).not.toBeInTheDocument();
  });

  it("requires a real value when a masked variable is renamed", async () => {
    const user = userEvent.setup();
    renderDialog();
    await reveal(user);

    const keyInput = screen.getByPlaceholderText("KEY");
    await user.clear(keyInput);
    await user.type(keyInput, "RENAMED");

    expect(
      screen.getByText("A renamed variable needs a new value — stored values are never shown."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^save$/i })).toBeDisabled();

    const valueInput = screen.getByPlaceholderText("****");
    await user.type(valueInput, "fresh");
    expect(screen.getByRole("button", { name: /^save$/i })).toBeEnabled();
  });

  it("says stored values are never shown", () => {
    renderDialog();
    expect(
      screen.getByText("Stored values are never shown. Leave **** to keep one, or type a new value to replace it."),
    ).toBeInTheDocument();
  });

  it("saves to the squad and member it was opened for, even when the props change", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const onSaved = vi.fn();
    const other: SquadMember = { ...member, id: "row-2", squad_id: "squad-2", member_id: "agent-2" };
    const { rerender } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <SquadMemberEnvDialog squadId="squad-1" member={member} memberName="Reviewer" onClose={onClose} onSaved={onSaved} />
      </I18nProvider>,
    );
    // The same desktop tab navigates to another squad while the dialog stays
    // mounted: the submit target must not follow it.
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <SquadMemberEnvDialog squadId="squad-2" member={other} memberName="Other" onClose={onClose} onSaved={onSaved} />
      </I18nProvider>,
    );

    await reveal(user);
    expect(getSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1");
    await user.click(screen.getByRole("button", { name: /^add$/i }));
    await user.type(screen.getAllByPlaceholderText("KEY")[1]!, "BASE_URL");
    await user.type(screen.getByPlaceholderText("value"), "https://example.com");
    await user.click(screen.getByRole("button", { name: /^save$/i }));

    await waitFor(() => expect(updateSquadMemberEnv).toHaveBeenCalledWith("squad-1", "agent-1", {
      custom_env: { API_KEY: "****", BASE_URL: "https://example.com" },
    }));
  });
});
