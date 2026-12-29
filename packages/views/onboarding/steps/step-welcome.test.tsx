import { afterEach, describe, expect, it, vi } from "vitest";
import { configStore, DEFAULT_PUBLIC_LINKS } from "@multica/core/config";
import { screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { StepWelcome } from "./step-welcome";

// The welcome illustration's mock cards carry issue statuses, and the status
// label used to come from `STATUS_CONFIG.label` — the server's English seed —
// while every other string on the screen went through `useT` (MUL-6850). A
// non-English member met the product on a line that read half in each
// language. These assert against the REAL locale bundles, so a regression that
// re-introduces the English seed fails here rather than in a screenshot.
describe("StepWelcome status labels", () => {
  it("renders the built-in status labels in English", () => {
    renderWithI18n(<StepWelcome onNext={vi.fn()} />);

    expect(screen.getByText("In Progress")).toBeInTheDocument();
    expect(screen.getByText("In Review")).toBeInTheDocument();
    expect(screen.getAllByText("Done")).toHaveLength(2);
  });

  it("localizes them rather than rendering the English seed", () => {
    renderWithI18n(<StepWelcome onNext={vi.fn()} />, { locale: "zh-Hans" });

    expect(screen.getByText("进行中")).toBeInTheDocument();
    expect(screen.getByText("审核中")).toBeInTheDocument();
    expect(screen.getAllByText("已完成")).toHaveLength(2);
    expect(screen.queryByText("In Progress")).not.toBeInTheDocument();
  });
});

describe("StepWelcome desktop download", () => {
  afterEach(() => {
    configStore.getState().setPublicLinks(DEFAULT_PUBLIC_LINKS);
  });

  it("offers the desktop download on web by default", () => {
    renderWithI18n(<StepWelcome onNext={vi.fn()} isWeb />);
    expect(screen.getByRole("link", { name: /Download Desktop/ })).toHaveAttribute("href", "/download");
  });

  it("hides it when the deployment hides official links", () => {
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, officialLinksHidden: true });
    renderWithI18n(<StepWelcome onNext={vi.fn()} isWeb />);
    expect(screen.queryByRole("link", { name: /Download Desktop/ })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Continue on web/ })).toBeInTheDocument();
  });
});
