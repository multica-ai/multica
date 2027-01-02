// @vitest-environment jsdom

import { expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useAppearanceStore } from "@multica/core/appearance";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { renderWithI18n } from "../../test/i18n";
import { ProjectSkillsSection } from "./project-skills-section";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace" }));

function setup(canManage: boolean) {
  const rules = { id: "rules", name: "Testing", description: "Run unit tests" };
  const docs = { id: "docs", name: "Docs", description: "Check links" };
  let skills = [rules];
  const api = {
    listProjectSkills: vi.fn(async () => ({ skills, can_manage: canManage })),
    listSkills: vi.fn(async () => [rules, docs]),
    setProjectSkill: vi.fn(async (_project: string, id: string, attach: boolean) => {
      skills = attach ? [...skills, docs] : skills.filter((skill) => skill.id !== id);
    }),
  };
  setApiInstance(api as unknown as ApiClient);
  renderWithI18n(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <ProjectSkillsSection projectId="p1" archived={false} />
    </QueryClientProvider>,
  );
  return api;
}

it("limits the picker to unattached skills and refetches after add and remove", async () => {
  const api = setup(true);
  fireEvent.click(await screen.findByRole("button", { name: "Add skill" }));
  fireEvent.click(await screen.findByText("Docs"));
  await screen.findByText("Check links");
  expect(api.setProjectSkill).toHaveBeenCalledWith("p1", "docs", true);
  const remove = await screen.findByRole("button", { name: "Remove Docs from project" });
  await waitFor(() => expect(remove.hasAttribute("disabled")).toBe(false));
  fireEvent.click(remove);
  await waitFor(() => expect(screen.queryByText("Check links")).toBeNull());
  expect(api.setProjectSkill).toHaveBeenCalledWith("p1", "docs", false);
  expect(api.listProjectSkills).toHaveBeenCalledTimes(3);
});

it("does not expose management controls or fetch the catalog to viewers", async () => {
  const api = setup(false);
  await screen.findByText("Testing");
  expect(screen.queryByRole("button", { name: "Add skill" })).toBeNull();
  expect(screen.queryByRole("button", { name: /Remove/ })).toBeNull();
  expect(api.listSkills).not.toHaveBeenCalled();
});

it("mounts new rows at their natural height under reduced motion", async () => {
  const previous = useAppearanceStore.getState().reduceMotion;
  useAppearanceStore.setState({ reduceMotion: true });
  try {
    setup(true);
    fireEvent.click(await screen.findByRole("button", { name: "Add skill" }));
    fireEvent.click(await screen.findByText("Docs"));
    const description = await screen.findByText("Check links");
    expect(description.closest("[style*='height: 0']")).toBeNull();
    expect(description.closest("[style*='opacity: 0']")).toBeNull();
  } finally {
    useAppearanceStore.setState({ reduceMotion: previous });
  }
});
