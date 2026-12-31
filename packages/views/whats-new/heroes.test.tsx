import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import en from "../locales/en";
import zhHans from "../locales/zh-Hans";
import { HeroFrame } from "./heroes";
import { WHATS_NEW_RELEASES } from "./releases";

const withHeroes = WHATS_NEW_RELEASES.flatMap((r) => r.highlights).filter((h) => h.hero);

function renderHero(id: string, locale: "en" | "zh-Hans") {
  const hero = withHeroes.find((h) => h.id === id)!.hero!;
  return render(
    <I18nProvider locale={locale} resources={{ [locale]: locale === "en" ? en : zhHans }}>
      <HeroFrame hero={hero} />
    </I18nProvider>,
  );
}

describe("What's new hero art", () => {
  it.each([
    ["community-themes", ["Themes", "Search themes", "Install", "In use"]],
    ["environment-controls", ["Environments", "2 running", "Running", "Switch to window", "View logs"]],
    ["chat-annotations", ["1 annotation", "Add a comment...", "Add"]],
    ["inbox-snooze", ["Inbox", "Snooze until...", "An hour from now", "In 3 hours", "Next week"]],
    ["desktop-voice-input", ["Release to insert", "Leave a comment..."]],
    ["chat-wakeups", ["Will report back: PR #128", "ends in 24 hours", "Back to report · it happened · PR #128"]],
    ["chat-steering", ["Making edits", "Add to current run"]],
    ["weixin-channel", ["Connect messaging channel", "Scan with WeChat and confirm on your phone."]],
    ["project-folders", ["Projects", "Atlas", "Orbit", "API"]],
    ["inbox-tabs", ["Inbox", "3", "Snoozed", "Archived"]],
    ["project-overview", ["Overview", "Issues", "Activity", "Progress", "8 of 12 issues done"]],
    ["inbox-triage", ["Inbox", "Mark as unread", "Archive", "Delete", "J", "K", "U"]],
    ["quick-switch-agents", ["New issue", "Assign to", "Builder", "Scout", "Atlas", "2"]],
    ["issue-relations", ["Relations", "Blocked by", "1/2 ended", "MUL-12", "MUL-15", "Builder starts automatically once these end."]],
    ["workspace-docs", ["Docs", "Runbooks", "Deploy", "Live", "Comment"]],
    ["pinned-comments", ["Activity", "Builder", "Multica", "Pin to top"]],
    ["block-editing", ["Callout", "Toggle"]],
    ["multica-mcp", ["Remote MCP Server URL", "OAuth 2.1 · No key", "Copy URL", "via MCP · Claude Code"]],
    ["workflow-routing", ["What this step does", "In Review", "# Reference a step", "or type #", "Next step", "By instructions"]],
    ["workspace-plans", ["Business", "Recommended", "Everything in Pro", "Private projects and member-level access", "Try Business free", "Start Business trial"]],
    ["agent-questions", ["Recommended", "Other", "Builder continues once you answer", "Submit answer"]],
    ["skill-trigger", ["$co", "Enabled on agent", "$code-review", "Workspace skills (for this run, if both sides have access)", "$copywriting"]],
    ["files-beside-conversation", ["Builder", "report.md", "Details & files"]],
    ["natural-dates", ["Inbox", "fri 3pm", "Snooze until", "Custom..."]],
    ["create-issue-dialog", ["New issue", "Title (auto-generated if empty)", "MUL-128"]],
    ["two-step-verification", ["Two-step verification", "Passkey", "Add passkey", "Authenticator app", "Turn on"]],
    ["wake-on-delivery", ["Sub-issues", "Wakes Builder on delivery", "When to wake", "After all are delivered", "After all are closed", "Don't wake"]],
    ["project-page", ["Web app", "Make the website bilingual in Chinese and English.", "Lead Agent", "Split into 3 issues", "Overview", "Issues", "Translate homepage", "Check layout"]],
    ["project-check-ins", ["Project check-in", "Every 4 hr", "Check-in frequency", "30 min", "Daily"]],
  ])("draws %s from the product's own strings", (id, texts) => {
    const { container } = renderHero(id, "en");
    for (const text of texts) expect(container).toHaveTextContent(text);
  });

  it("follows the locale", () => {
    const { container } = renderHero("environment-controls", "zh-Hans");
    expect(container).not.toHaveTextContent("Environments");
    expect(container).not.toHaveTextContent("environments.");
  });

  it("types the natural date in the locale's own words", () => {
    const { container } = renderHero("natural-dates", "zh-Hans");
    expect(container).toHaveTextContent("周五下午3点");
    expect(container).toHaveTextContent("延后到");
  });

  it("stays out of the accessibility tree", () => {
    const { container } = renderHero("community-themes", "en");
    expect(container.firstElementChild).toHaveAttribute("aria-hidden", "true");
  });
});
