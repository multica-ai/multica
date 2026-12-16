import { useState } from "react";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import type { Agent, AgentApp } from "@multica/core/types";
import { getTestResources } from "../../test/i18n";
import { AddAgentAppDialog } from "./add-agent-app-dialog";

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock("sonner", () => ({ toast }));
vi.mock("@multica/core/api", () => ({ api: {
  listAgentApps: vi.fn(), getAppsOverview: vi.fn(), listAppCatalog: vi.fn(), updateAgentApps: vi.fn(),
} }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("../../common/use-team-app-access", () => ({ useTeamAppAccess: () => ({ canAdd: false }) }));

const agent = { id: "agent-1", name: "Ops Assistant" } as Agent;
let saved: Map<string, AgentApp[]>;
let clients: QueryClient[];

beforeEach(() => {
  saved = new Map();
  clients = [];
  vi.mocked(api.listAgentApps).mockImplementation(async (id) => ({ apps: saved.get(id) ?? [] }));
  vi.mocked(api.getAppsOverview).mockResolvedValue({ catalog_mode: "all", can_manage: false, team: [], personal: [], agent_apps: [] });
  vi.mocked(api.listAppCatalog).mockResolvedValue({ catalog_mode: "all", apps: [
    { slug: "slack", name: "Slack", curated: true },
    { slug: "linear", name: "Linear", curated: true },
  ] });
  vi.mocked(api.updateAgentApps).mockImplementation(async (id, body) => {
    const apps = body.apps.map((app) => ({ ...app, agent_id: id }));
    saved.set(id, apps);
    return { apps };
  });
});

afterEach(() => {
  cleanup();
  clients.forEach((client) => client.clear());
  vi.clearAllMocks();
});

function mountPicker() {
  const onOpenChange = vi.fn();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  clients.push(client);
  function Host({ current }: { current: Agent }) {
    const [open, setOpen] = useState(true);
    return <>
      <button onClick={() => setOpen(true)}>Open picker</button>
      <AddAgentAppDialog agent={current} open={open} onOpenChange={(value) => {
        onOpenChange(value);
        setOpen(value);
      }} />
    </>;
  }
  const element = (current: Agent) => <QueryClientProvider client={client}>
    <I18nProvider locale="en" resources={getTestResources()}><Host current={current} /></I18nProvider>
  </QueryClientProvider>;
  const view = render(element(agent));
  return { ...view, onOpenChange, changeAgent: (current: Agent) => view.rerender(element(current)) };
}

function pendingSave() {
  let resolve!: (value: { apps: AgentApp[] }) => void;
  let reject!: (reason: Error) => void;
  const promise = new Promise<{ apps: AgentApp[] }>((done, fail) => { resolve = done; reject = fail; });
  vi.mocked(api.updateAgentApps).mockReturnValueOnce(promise);
  return {
    async succeed() {
      const firstCall = vi.mocked(api.updateAgentApps).mock.calls[0];
      if (!firstCall) throw new Error("The app save has not started");
      const [id, body] = firstCall;
      const apps = body.apps.map((app) => ({ ...app, agent_id: id }));
      saved.set(id, apps);
      await act(async () => { resolve({ apps }); await promise; });
      await waitFor(() => expect(toast.success).toHaveBeenCalledOnce());
    },
    async fail() {
      await act(async () => { reject(new Error("Save failed")); await promise.catch(() => {}); });
      await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Save failed"));
    },
  };
}

async function startSave(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole("button", { name: "Add Slack" }));
  await waitFor(() => expect(api.updateAgentApps).toHaveBeenCalledOnce());
}

describe("agent app picker save completion", () => {
  it("retains a reopened search and uses the saved apps for the next addition", async () => {
    const user = userEvent.setup();
    const pending = pendingSave();
    const view = mountPicker();
    await startSave(user);
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Open picker" }));
    await user.type(screen.getByRole("textbox", { name: "Search apps" }), "Linear");
    expect(screen.getByRole("button", { name: "Add Linear" })).toBeDisabled();
    view.onOpenChange.mockClear();

    await pending.succeed();

    expect(screen.getByRole("dialog")).toBeVisible();
    expect(screen.getByRole("textbox", { name: "Search apps" })).toHaveValue("Linear");
    expect(view.onOpenChange).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.getByRole("button", { name: "Add Linear" })).toBeEnabled());
    await user.click(screen.getByRole("button", { name: "Add Linear" }));
    await waitFor(() => expect(view.onOpenChange).toHaveBeenCalledWith(false));
    const secondCall = vi.mocked(api.updateAgentApps).mock.calls[1];
    expect(secondCall?.[1].apps.map((app) => app.toolkit_slug)).toEqual(["slack", "linear"]);
  });

  it("does not close the host after the picker unmounts", async () => {
    const user = userEvent.setup();
    const pending = pendingSave();
    const view = mountPicker();
    await startSave(user);
    view.unmount();
    await pending.succeed();
    expect(view.onOpenChange).not.toHaveBeenCalled();
  });

  it("does not close a picker that now belongs to another agent", async () => {
    const user = userEvent.setup();
    const pending = pendingSave();
    const view = mountPicker();
    await startSave(user);
    view.changeAgent({ ...agent, id: "agent-2", name: "Research Assistant" });
    await user.type(screen.getByRole("textbox", { name: "Search apps" }), "Linear");
    await pending.succeed();
    expect(screen.getByRole("dialog", { name: "Add an app to Research Assistant" })).toBeVisible();
    expect(screen.getByRole("textbox", { name: "Search apps" })).toHaveValue("Linear");
    expect(view.onOpenChange).not.toHaveBeenCalled();
    await user.clear(screen.getByRole("textbox", { name: "Search apps" }));
    expect(screen.getByRole("button", { name: "Add Slack" })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Add Linear" }));
    await waitFor(() => expect(api.updateAgentApps).toHaveBeenCalledTimes(2));
    const secondCall = vi.mocked(api.updateAgentApps).mock.calls[1];
    expect(secondCall?.[0]).toBe("agent-2");
    expect(secondCall?.[1].apps.map((app) => app.toolkit_slug)).toEqual(["linear"]);
    expect(saved.get("agent-1")?.map((app) => app.toolkit_slug)).toEqual(["slack"]);
    expect(saved.get("agent-2")?.map((app) => app.toolkit_slug)).toEqual(["linear"]);
  });

  it("closes the submitting picker after an ordinary success", async () => {
    const user = userEvent.setup();
    const pending = pendingSave();
    const view = mountPicker();
    await startSave(user);
    await pending.succeed();
    await waitFor(() => expect(view.onOpenChange).toHaveBeenCalledWith(false));
  });

  it("keeps the reopened search and releases the pending state after a failure", async () => {
    const user = userEvent.setup();
    const pending = pendingSave();
    const view = mountPicker();
    await startSave(user);
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Open picker" }));
    await user.type(screen.getByRole("textbox", { name: "Search apps" }), "Linear");
    view.onOpenChange.mockClear();
    await pending.fail();
    expect(screen.getByRole("dialog")).toBeVisible();
    expect(screen.getByRole("textbox", { name: "Search apps" })).toHaveValue("Linear");
    await waitFor(() => expect(screen.getByRole("button", { name: "Add Linear" })).toBeEnabled());
    expect(view.onOpenChange).not.toHaveBeenCalled();
  });
});
