// @vitest-environment jsdom

import { fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Toaster } from "sonner";
import { expect, it, vi } from "vitest";
import { useUpdateIssueViewPreference } from "@multica/core/issue-views";
import { renderWithI18n } from "../test/i18n";
import { PreferenceSaveFailureToast } from "./preference-save-failure-toast";

const put = vi.hoisted(() => vi.fn(() => Promise.reject(new Error("refused"))));
vi.mock("@multica/core/api", () => ({ api: { putIssueViewPreference: put } }));

const SCOPE = { scope_type: "v1_sidebar" } as const;

function HideDocs() {
  const save = useUpdateIssueViewPreference("ws-1", SCOPE);
  return <button onClick={() => save({ showDocs: false })}>Hide Docs</button>;
}

it("says once that a refused sidebar change was not saved", async () => {
  const qc = new QueryClient();
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <PreferenceSaveFailureToast />
      <HideDocs />
      <Toaster />
    </QueryClientProvider>,
  );

  fireEvent.click(screen.getByRole("button", { name: "Hide Docs" }));
  await waitFor(() => expect(screen.getByText("Couldn't save the layout change")).toBeTruthy());
  fireEvent.click(screen.getByRole("button", { name: "Hide Docs" }));
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(qc.isMutating()).toBe(0));
  expect(screen.getAllByText("Couldn't save the layout change")).toHaveLength(1);
});

it("stays quiet for runtime_quota failures which surface their own toast", async () => {
  put.mockClear();
  const qc = new QueryClient();
  function HideRuntimeQuota() {
    const save = useUpdateIssueViewPreference("ws-1", {
      scope_type: "runtime_quota",
    });
    return (
      <button onClick={() => save({ hidden_runtime_ids: ["rt-1"] })}>
        Hide Quota
      </button>
    );
  }
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <PreferenceSaveFailureToast />
      <HideRuntimeQuota />
      <Toaster />
    </QueryClientProvider>,
  );

  fireEvent.click(screen.getByRole("button", { name: "Hide Quota" }));
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
  await waitFor(() => expect(qc.isMutating()).toBe(0));
  expect(
    screen.queryByText("Couldn't save the layout change"),
  ).not.toBeInTheDocument();
});
