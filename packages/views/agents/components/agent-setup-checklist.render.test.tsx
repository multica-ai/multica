// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import enAgents from "../../locales/en/agents.json";
import enCommon from "../../locales/en/common.json";
import { AgentSetupChecklist } from "./agent-setup-checklist";

const TEST_RESOURCES = { en: { common: enCommon, agents: enAgents } };

vi.mock("../../navigation", () => ({
  AppLink: ({
    href,
    children,
    ...rest
  }: {
    href: string;
    children: React.ReactNode;
    [k: string]: unknown;
  }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));

afterEach(() => {
  cleanup();
});

function renderChecklist(hasRuntime: boolean) {
  return render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <AgentSetupChecklist hasRuntime={hasRuntime} runtimesHref="/ws/runtimes" />
    </I18nProvider>,
  );
}

describe("AgentSetupChecklist", () => {
  it("shows 0/3 progress and a connect-runtime link before a runtime is connected", () => {
    const { container } = renderChecklist(false);
    const ring = container.querySelector('[data-slot="progress-ring"]');
    expect(ring).not.toBeNull();

    const flow = container.querySelector("number-flow-react");
    expect(flow?.getAttribute("aria-label")).toBe("0/3");

    const link = screen.getByRole("link", { name: enAgents.empty.setup.connect_runtime });
    expect(link.getAttribute("href")).toBe("/ws/runtimes");
  });

  it("updates progress to 1/3 and hides the connect-runtime link once connected", () => {
    const { container } = renderChecklist(true);
    const flow = container.querySelector("number-flow-react");
    expect(flow?.getAttribute("aria-label")).toBe("1/3");

    expect(
      screen.queryByRole("link", { name: enAgents.empty.setup.connect_runtime }),
    ).toBeNull();
  });
});
