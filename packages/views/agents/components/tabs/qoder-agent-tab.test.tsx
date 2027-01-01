import { vi, it, expect, afterEach } from "vitest";
import { render, screen, fireEvent, cleanup, waitFor } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import type { Agent } from "@multica/core/types";
import enRuntimes from "../../../locales/en/runtimes.json";
import { AgentsApiAgentTab } from "./agents-api-agent-tab";
import { QoderAgentTab } from "./qoder-agent-tab";

vi.mock("../qoder-agent-select", () => ({
  QoderAgentSelect: ({
    value,
    onChange,
  }: {
    value: string;
    onChange: (value: string) => void;
  }) => (
    <button type="button" onClick={() => onChange("agent_b")}>
      {value}
    </button>
  ),
}));
vi.mock("../agents-api-agent-select", () => ({
  AgentsApiAgentSelect: ({
    value,
    onChange,
  }: {
    value: string;
    onChange: (value: string) => void;
  }) => (
    <button type="button" onClick={() => onChange("agent_b")}>
      {value}
    </button>
  ),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

afterEach(cleanup);

function mount(
  runtimeConfig: Record<string, unknown>,
  provider: "qoder_cloud" | "agents_api" = "qoder_cloud",
) {
  const onSave = vi.fn().mockResolvedValue(undefined);
  const Editor = provider === "agents_api" ? AgentsApiAgentTab : QoderAgentTab;
  render(
    <I18nProvider locale="en" resources={{ en: { runtimes: enRuntimes } }}>
      <Editor
        agent={{ runtime_config: runtimeConfig } as unknown as Agent}
        onSave={onSave}
      />
    </I18nProvider>,
  );
  return onSave;
}

it("saves a default repository alongside the QCA Agent binding", async () => {
  const onSave = mount({ qoder_agent_id: "agent_a", keep: true });
  const save = screen.getByRole("button", { name: "Save association" });
  expect(save).toBeDisabled();
  fireEvent.change(screen.getByLabelText("GitHub URL"), {
    target: { value: " https://github.com/acme/app " },
  });
  fireEvent.change(screen.getByLabelText("Branch"), {
    target: { value: "main" },
  });
  fireEvent.click(save);
  await waitFor(() =>
    expect(onSave).toHaveBeenCalledWith({
      runtime_config: {
        keep: true,
        qoder_agent_id: "agent_a",
        repository: { url: "https://github.com/acme/app", ref: "main" },
      },
    }),
  );
});

it("removes the default repository when the URL is cleared", async () => {
  const onSave = mount({
    qoder_agent_id: "agent_a",
    repository: { url: "https://github.com/acme/app", ref: "" },
  });
  fireEvent.change(screen.getByLabelText("GitHub URL"), {
    target: { value: "" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save association" }));
  await waitFor(() =>
    expect(onSave).toHaveBeenCalledWith({
      runtime_config: { qoder_agent_id: "agent_a" },
    }),
  );
});

it("hides repository settings and removes legacy repository data for Agents API", async () => {
  const onSave = mount(
    {
      agent_id: "agent_a", environment_id: "env_a",
      repository: { url: "https://github.com/acme/app", ref: "main" },
      keep: true,
    },
    "agents_api",
  );
  expect(screen.queryByLabelText("GitHub URL")).not.toBeInTheDocument();
  expect(screen.queryByLabelText("Branch")).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "agent_a" }));
  fireEvent.click(screen.getByRole("button", { name: "Save association" }));
  await waitFor(() =>
    expect(onSave).toHaveBeenCalledWith({
      runtime_config: { agent_id: "agent_b", environment_id: "env_a", keep: true },
    }),
  );
});

it("leaves the Agents API selector empty for a Qoder-only binding", () => {
  mount({ qoder_agent_id: "agent_qoder" }, "agents_api");
  expect(screen.getByRole("button", { name: "" })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Save association" })).toBeDisabled();
});
