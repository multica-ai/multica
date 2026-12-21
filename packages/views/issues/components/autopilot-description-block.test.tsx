import { fireEvent, render, screen } from "@testing-library/react";
import type { ComponentProps } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import type { IssueAutopilotOrigin } from "@multica/core/types";
import enIssues from "../../locales/en/issues.json";
import zhHansIssues from "../../locales/zh-Hans/issues.json";

const reducedMotionMock = vi.hoisted(() => ({ value: false }));

vi.mock("@multica/core/appearance", () => ({
  useReducedMotion: () => reducedMotionMock.value,
}));

vi.mock("../../navigation", () => ({
  AppLink: ({ href, ...props }: ComponentProps<"a">) => <a href={href} {...props} />,
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    autopilotDetail: (id: string) => `/acme/autopilots/${id}`,
  }),
}));

import {
  AutopilotDescriptionBlock,
  estimateAutopilotDescriptionLength,
  formatAutopilotTriggeredAt,
  roundApproxLength,
} from "./autopilot-description-block";

function renderBlock(
  props: Partial<ComponentProps<typeof AutopilotDescriptionBlock>> & {
    locale?: "en" | "zh-Hans";
  } = {},
) {
  const { locale = "en", ...rest } = props;
  const origin: IssueAutopilotOrigin = rest.origin ?? {
    autopilot_id: "ap-1",
    autopilot_title: "PR risk patrol",
    trigger_source: "webhook",
    triggered_at: "2026-12-09T09:00:00Z",
    webhook_event: "pull_request.opened",
  };
  const onExpandedChange = rest.onExpandedChange ?? vi.fn();

  const resources = {
    en: { issues: enIssues },
    "zh-Hans": { issues: zhHansIssues },
  };

  const view = render(
    <I18nProvider locale={locale} resources={resources}>
      <AutopilotDescriptionBlock
        origin={origin}
        description={rest.description ?? "Inspect this pull request for merge conflicts and security risks."}
        expanded={rest.expanded ?? false}
        onExpandedChange={onExpandedChange}
        collapseRevealId={rest.collapseRevealId ?? "description:issue-1"}
        showAutopilotLink={rest.showAutopilotLink}
        instantReveal={rest.instantReveal}
      >
        <div>Editable prompt body</div>
      </AutopilotDescriptionBlock>
    </I18nProvider>,
  );

  return { ...view, onExpandedChange };
}

describe("AutopilotDescriptionBlock", () => {
  beforeEach(() => {
    reducedMotionMock.value = false;
  });

  it("renders collapsed by default with origin summary, autopilot link, and reveal marker", () => {
    const { container, onExpandedChange } = renderBlock({ expanded: false });

    const block = container.querySelector('[data-slot="autopilot-description-block"]');
    expect(block).toHaveAttribute("data-open", "false");

    const body = container.querySelector('[data-slot="autopilot-description-body"]');
    expect(body).toHaveAttribute("data-comment-body-collapsed", "description:issue-1");
    expect(body).toHaveAttribute("aria-hidden", "true");

    expect(screen.getByText("PR risk patrol")).toBeInTheDocument();
    expect(screen.getByText("Webhook")).toBeInTheDocument();
    expect(screen.getByText(/includes webhook payload/i)).toBeInTheDocument();

    const link = screen.getByRole("link", { name: "Automation" });
    expect(link).toHaveAttribute("href", "/acme/autopilots/ap-1");

    fireEvent.click(screen.getByRole("button", { name: "Expand" }));
    expect(onExpandedChange).toHaveBeenCalledWith(true);
  });

  it("renders expanded state without collapse marker and toggles back", () => {
    const { container, onExpandedChange } = renderBlock({ expanded: true });

    const block = container.querySelector('[data-slot="autopilot-description-block"]');
    expect(block).toHaveAttribute("data-open", "true");

    const body = container.querySelector('[data-slot="autopilot-description-body"]');
    expect(body).not.toHaveAttribute("data-comment-body-collapsed");
    expect(body).toHaveAttribute("aria-hidden", "false");
    expect(screen.getByText("Editable prompt body")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Collapse" }));
    expect(onExpandedChange).toHaveBeenCalledWith(false);
  });

  it("falls back cleanly when autopilot metadata is hidden or link is disabled", () => {
    renderBlock({
      locale: "zh-Hans",
      origin: { trigger_source: "schedule" },
      showAutopilotLink: false,
    });

    expect(screen.getByText("由自动化触发")).toBeInTheDocument();
    expect(screen.getByText("定时")).toBeInTheDocument();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("renders zh-Hans grammar with autopilot name inline", () => {
    renderBlock({
      locale: "zh-Hans",
      origin: {
        autopilot_id: "ap-2",
        autopilot_title: "每日巡检",
        trigger_source: "schedule",
      },
      description: "检查所有待合并的 PR 并汇总高风险变更。",
    });

    expect(screen.getByText("由自动化")).toBeInTheDocument();
    expect(screen.getByText("每日巡检")).toBeInTheDocument();
    expect(screen.getByText("触发")).toBeInTheDocument();
    expect(screen.getByText("约 20 字")).toBeInTheDocument();
  });

  it("switches to overflow-visible immediately on expand when reduced motion is enabled", () => {
    reducedMotionMock.value = true;
    const resources = {
      en: { issues: enIssues },
      "zh-Hans": { issues: zhHansIssues },
    };
    const origin: IssueAutopilotOrigin = {
      autopilot_id: "ap-1",
      autopilot_title: "PR risk patrol",
      trigger_source: "schedule",
    };

    const { container, rerender } = render(
      <I18nProvider locale="en" resources={resources}>
        <AutopilotDescriptionBlock
          origin={origin}
          description="Check PRs"
          expanded={false}
          onExpandedChange={vi.fn()}
          collapseRevealId="description:issue-1"
        >
          <div>Body</div>
        </AutopilotDescriptionBlock>
      </I18nProvider>,
    );

    const inner = container.querySelector('[data-slot="autopilot-description-body-inner"]');
    expect(inner).toHaveClass("overflow-hidden");

    // Expand without firing transitionend (transitions are disabled under reduced motion).
    rerender(
      <I18nProvider locale="en" resources={resources}>
        <AutopilotDescriptionBlock
          origin={origin}
          description="Check PRs"
          expanded={true}
          onExpandedChange={vi.fn()}
          collapseRevealId="description:issue-1"
        >
          <div>Body</div>
        </AutopilotDescriptionBlock>
      </I18nProvider>,
    );

    const body = container.querySelector('[data-slot="autopilot-description-body"]');
    expect(body).toHaveClass("grid", "grid-cols-1");
    expect(inner).toHaveClass("min-w-0", "min-h-0", "overflow-visible");
    expect(inner).not.toHaveClass("overflow-hidden");
  });
});

describe("autopilot description formatting helpers", () => {
  it("rounds approximate counts cleanly to multiples of 10 or 50", () => {
    expect(roundApproxLength(0)).toBeNull();
    expect(roundApproxLength(3)).toBe(10);
    expect(roundApproxLength(46)).toBe(50);
    expect(roundApproxLength(128)).toBe(150);
    expect(roundApproxLength(512)).toBe(500);
  });

  it("estimates length using chars for CJK and words for Latin locales", () => {
    expect(estimateAutopilotDescriptionLength("", "en")).toBeNull();
    expect(estimateAutopilotDescriptionLength("one two three four five six seven eight nine ten eleven twelve", "en")).toBe(10);
    expect(estimateAutopilotDescriptionLength("一二三四五六七八九十十一十二十三十四十五", "zh-Hans")).toBe(20);
  });

  it("formats trigger timestamps safely and rejects invalid values", () => {
    expect(formatAutopilotTriggeredAt(undefined, "en")).toBeNull();
    expect(formatAutopilotTriggeredAt("not-a-date", "en")).toBeNull();
    const now = new Date("2026-12-09T12:00:00Z");
    expect(formatAutopilotTriggeredAt("2026-12-09T09:00:00Z", "en", now)).toBeTruthy();
    expect(formatAutopilotTriggeredAt("2025-11-01T09:00:00Z", "en", now)).toContain("2025");
  });
});
