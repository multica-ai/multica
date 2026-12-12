// @vitest-environment jsdom

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { configStore } from "@multica/core/config";
import { afterEach, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { GoogleDrivePublications } from "./google-drive-publications";

const driveApi = vi.hoisted(() => ({
  listIssueGoogleDrivePublications: vi.fn(),
  rerunIssue: vi.fn(),
  retryGoogleDrivePublication: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({ api: driveApi }));

afterEach(() => {
  cleanup();
  configStore.setState({ googleDriveAvailable: false });
  vi.resetAllMocks();
});

it("distinguishes runs with the same ID prefix and opens, continues, or retries the selected version", async () => {
  configStore.setState({ googleDriveAvailable: true });
  const producerRun = "01a25538-1d02-7180-8360-1f26a4410ddf";
  const readerRun = "01a25538-2d02-7180-8360-1f26a4410ddf";
  driveApi.listIssueGoogleDrivePublications.mockResolvedValue({
    attached: true,
    publications: [
      { run_id: producerRun, run_number: 1, issue_folder_id: "issue-folder", run_folder_id: "producer-folder", state: "published", files: [
        { path: "report.csv", drive_id: "report-v1" },
      ] },
      { run_id: readerRun, run_number: 2, issue_folder_id: "issue-folder", run_folder_id: "reader-folder", state: "published", files: [] },
      { run_id: "failed-run", run_number: 3, issue_folder_id: "issue-folder", run_folder_id: "partial-folder", state: "failed", files: [] },
    ],
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <GoogleDrivePublications issueId="seo-issue" canRun active preparing />
    </QueryClientProvider>,
  );
  expect((await screen.findByRole("link", { name: "Open in Drive" })).getAttribute("href"))
    .toBe("https://drive.google.com/drive/folders/issue-folder");
  expect(screen.getByRole("link", { name: "Run - 1" }).getAttribute("href"))
    .toBe("https://drive.google.com/drive/folders/producer-folder");
  expect(screen.getByRole("link", { name: "Run - 2" }).getAttribute("href"))
    .toBe("https://drive.google.com/drive/folders/reader-folder");
  expect(screen.getByText(producerRun)).toBeTruthy();
  expect(screen.getByText(readerRun)).toBeTruthy();
  expect(screen.getByText("Run - 3")).toBeTruthy();
  expect(screen.queryByRole("link", { name: "Run - 3" })).toBeNull();
  expect(screen.getByRole("link", { name: "report.csv" }).getAttribute("href"))
    .toBe("https://drive.google.com/open?id=report-v1");
  expect(screen.getByText("Publication failed")).toBeTruthy();
  expect(screen.getByRole("status").textContent).toBe("Preparing Google Drive inputs...");
  const readerPublication = screen.getByRole("link", { name: "Run - 2" }).closest("li");
  if (!readerPublication) throw new Error("Missing reader publication row");
  fireEvent.click(within(readerPublication).getByRole("button", { name: "Continue from this run" }));
  await waitFor(() => expect(driveApi.rerunIssue).toHaveBeenCalledExactlyOnceWith("seo-issue", readerRun));
  fireEvent.click(screen.getByRole("button", { name: "Retry publication" }));
  await waitFor(() => expect(driveApi.retryGoogleDrivePublication).toHaveBeenCalledExactlyOnceWith("seo-issue", "failed-run"));
  expect(driveApi.rerunIssue).toHaveBeenCalledTimes(1);
});
