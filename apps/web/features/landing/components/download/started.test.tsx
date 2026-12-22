import { act, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { configStore, DEFAULT_PUBLIC_LINKS } from "@multica/core/config";
import { createEnDict } from "../../i18n/en";
import { DownloadStarted } from "./started";

vi.mock("../../i18n", () => ({ useLocale: () => ({ t: { download: createEnDict().download } }) }));

const community = createEnDict().download.started.community;

function renderStarted() {
  return render(
    <DownloadStarted downloadKey="macArm64Dmg" href="https://downloads.test/mac.dmg" onBack={vi.fn()} />,
  );
}

afterEach(() => {
  configStore.getState().setPublicLinks(DEFAULT_PUBLIC_LINKS);
  configStore.getState().setConfigStatus("idle");
  vi.restoreAllMocks();
});

describe("DownloadStarted community section", () => {
  it("keeps the star card without a count when GitHub cannot be reached", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockRejectedValue(new Error("offline"));
    configStore.getState().setConfigStatus("ready");
    renderStarted();
    await act(async () => {});

    expect(fetchSpy).toHaveBeenCalled();
    expect(screen.getByTestId("download-github-card")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: community.star })).toBeInTheDocument();
    expect(screen.queryByText(community.stars.replace("{count}", "1"), { exact: false })).toBeNull();
    expect(screen.getByText(community.discordTitle)).toBeInTheDocument();
  });

  it("hides the whole star card and never asks GitHub when star prompts are off", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    configStore.getState().setConfigStatus("ready");
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, githubStarsDisabled: true });
    renderStarted();
    await act(async () => {});

    expect(screen.queryByTestId("download-github-card")).toBeNull();
    expect(screen.queryByRole("link", { name: community.star })).toBeNull();
    expect(fetchSpy).not.toHaveBeenCalled();
    // The rest of the community section stays.
    expect(screen.getByText(community.xTitle)).toBeInTheDocument();
  });

  it("hides the Discord row when official links are hidden", () => {
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, officialLinksHidden: true });
    renderStarted();

    expect(screen.queryByText(community.discordTitle)).toBeNull();
    expect(screen.getByTestId("download-github-card")).toBeInTheDocument();
  });
});
