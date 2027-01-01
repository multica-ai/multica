import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import enIssues from "../../locales/en/issues.json";
import enSettings from "../../locales/en/settings.json";
import { IssueNotifyLevelControl } from "./issue-notify-level-control";

const { level, error } = vi.hoisted(() => ({ level: vi.fn(), error: vi.fn() }));
vi.mock("@multica/core/api", () => ({ api: { issueNotifyLevel: level } }));
vi.mock("@multica/core/paths", () => ({ useWorkspacePaths: () => ({ settings: () => "/settings" }) }));
vi.mock("../../navigation", () => ({ useNavigation: () => ({ push: vi.fn() }) }));
vi.mock("sonner", () => ({ toast: { error } }));

afterEach(cleanup);

it("restores the inherited tier without changing subscription, retaining the saved level on error", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let saved = "default";
  level.mockImplementation(async (_id: string, next?: string) => {
    if (next === "mute") throw new Error("offline");
    if (next) saved = next;
    return saved;
  });
  render(
    <QueryClientProvider client={client}>
      <I18nProvider locale="en" resources={{ en: { issues: enIssues, settings: enSettings } }}>
        <IssueNotifyLevelControl workspaceId="workspace" userId="user" issueId="issue" delivery="key_updates" />
      </I18nProvider>
    </QueryClientProvider>,
  );
  const select = async (trigger: RegExp, option: string) => {
    const button = await screen.findByRole("button", { name: trigger });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    fireEvent.click(await screen.findByRole("menuitemradio", { name: option }));
  };
  await select(/Key updates only/, "Get all activity");
  const scope = { workspace: { workspaceId: "workspace" } };
  expect(level).toHaveBeenCalledWith("issue", undefined, { ...scope, signal: expect.any(AbortSignal) });
  await waitFor(() => expect(level).toHaveBeenCalledWith("issue", "all", scope));
  await select(/All activity/, "Mute");
  await waitFor(() => expect(error).toHaveBeenCalled());
  await select(/All activity/, "Use my settings");
  const restored = await screen.findByRole("button", { name: /Key updates only/ });
  await waitFor(() => expect(restored).toBeEnabled());
  expect(level).toHaveBeenCalledWith("issue", "default", scope);
});
