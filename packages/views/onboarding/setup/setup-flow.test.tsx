import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, focusManager } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { SETUP_DIALOG, useSessionPromptStore } from "@multica/core/session-prompt";
import type { Project, Workspace } from "@multica/core/types";
import enCommon from "../../locales/en/common.json";
import enOnboarding from "../../locales/en/onboarding.json";

const h = vi.hoisted(() => ({ guided: null as unknown, trials: [] as unknown[], complete: vi.fn() }));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    listRuntimes: async () => [
      { id: "rt-1", provider: "claude", status: "online", name: "claude (lin-mac)", runtime_mode: "local" },
      { id: "rt-2", provider: "codex", status: "online", name: "codex (lin-mac)", runtime_mode: "local" },
    ],
    listRuntimeTrials: async () => h.trials,
    listAgents: async () => [],
    getGuidedProject: async () => h.guided,
  },
}));
vi.mock("@multica/core/onboarding", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/onboarding")>()),
  completeOnboarding: h.complete,
}));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "u1", name: "Lin", onboarded_at: null } };
  return { useAuthStore: Object.assign((select: (s: typeof state) => unknown) => select(state), { getState: () => state }) };
});
vi.mock("@multica/core/realtime", () => ({ useWSEvent: () => {} }));
vi.mock("../../auth", () => ({ useLogout: () => () => {} }));
vi.mock("../../navigation", () => {
  const navigation = { pathname: "/onboarding", replace: vi.fn(), push: vi.fn() };
  return { useNavigation: () => navigation, useOptionalNavigation: () => navigation };
});

import { SetupFlow } from "./setup-flow";

const workspace = { id: "ws-1", slug: "lin", name: "Lin" } as Workspace;
const project = { id: "p-1" } as Project;

function open(mode: "first_run" | "new_workspace" = "new_workspace") {
  const onComplete = vi.fn();
  const view = render(
    <I18nProvider locale="en" resources={{ en: { common: enCommon, onboarding: enOnboarding } }}>
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false, refetchOnWindowFocus: false } } })}>
        <SetupFlow mode={mode} resume={workspace} onComplete={onComplete} />
      </QueryClientProvider>
    </I18nProvider>,
  );
  return { onComplete, ...view };
}

describe("SetupFlow", () => {
  beforeEach(() => {
    h.guided = null;
    h.trials = [];
    h.complete.mockReset().mockResolvedValue(undefined);
  });
  afterEach(() => focusManager.setFocused(undefined));

  it("enters the project that was made on another device in the meantime", async () => {
    const { onComplete } = open();
    await screen.findByRole("button", { name: /Connect Claude Code/ });
    h.guided = project;
    act(() => {
      focusManager.setFocused(false);
      focusManager.setFocused(true);
    });
    await waitFor(() => expect(onComplete).toHaveBeenCalledWith(workspace, project));
    expect(h.complete).toHaveBeenCalledWith("full", "ws-1");
  });

  it("gives the teammate the tool that was just connected", async () => {
    h.trials = ["rt-1", "rt-2"].map((runtime_id) => ({ runtime_id, task_id: "t", status: "passed" }));
    open();
    fireEvent.click(await screen.findByRole("button", { name: "Back" }));
    fireEvent.click(await screen.findByRole("button", { name: "Use this" }));
    fireEvent.click(await screen.findByRole("button", { name: /Connect Codex/ }));
    await screen.findByRole("button", { name: "Create Mika" });
    expect(screen.getByRole("combobox").textContent).toContain("Codex");
  });

  it("holds back the app's own prompts while it is open", async () => {
    const held = () => useSessionPromptStore.getState().activeDialogs.includes(SETUP_DIALOG);
    const { unmount } = open();
    await screen.findByRole("button", { name: /Connect Claude Code/ });
    expect(held()).toBe(true);
    unmount();
    expect(held()).toBe(false);
  });
});
