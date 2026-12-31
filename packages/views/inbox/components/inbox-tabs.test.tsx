import type { ComponentProps } from "react";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "../../locales";
import { InboxTabs } from "./inbox-tabs";

function renderTabs(props: Partial<ComponentProps<typeof InboxTabs>> = {}) {
  const onSelect = vi.fn();
  render(
    <I18nProvider locale="en" resources={RESOURCES}>
      <InboxTabs tab="inbox" onSelect={onSelect} unread={5} snoozed={2} {...props} />
    </I18nProvider>,
  );
  return { onSelect };
}

/** The tabs as read: each name, folded or not, with the count left beside its icon. */
const tabs = () => screen.getAllByRole("tab").map((tab) => tab.textContent);

describe("InboxTabs", () => {
  it("has no Waiting tab unless the page passes a count", () => {
    renderTabs();
    expect(tabs()).toEqual(["Inbox5", "Snoozed2", "Archived"]);
  });

  it("shows the Waiting count while the tab is closed, and the tab even at 0", () => {
    renderTabs({ waiting: 3 });
    const waiting = screen.getByRole("tab", { name: /Waiting/ });
    expect(waiting).toHaveAttribute("aria-selected", "false");
    // Outside the folded name, unlike Snoozed's.
    expect(waiting.querySelector("[data-tab-label]")).toHaveTextContent(/^Waiting$/);
    expect(waiting).toHaveTextContent("Waiting3");
    expect(screen.getByRole("tab", { name: /Snoozed/ }).querySelector("[data-tab-label]")).toHaveTextContent("Snoozed2");
  });

  it("keeps an empty Waiting tab in place", () => {
    renderTabs({ waiting: 0 });
    expect(tabs()).toEqual(["Inbox5", "Waiting", "Snoozed2", "Archived"]);
  });

  it("describes the check on the active tab without renaming it", () => {
    renderTabs({ inboxLabel: "Needs me", needsMeCaughtUp: true, unread: 0 });
    const tab = screen.getByRole("tab", { name: "Needs me" });
    expect(tab).toHaveAccessibleDescription("Nothing waiting on you");
    expect(tab.querySelector("svg.icon-check")).toBeVisible();
  });

  it("keeps the closed Inbox tab icon-only when caught up", () => {
    renderTabs({ tab: "waiting", waiting: 1, needsMeCaughtUp: true, unread: 0 });
    const tab = screen.getByRole("tab", { name: "Inbox" });
    expect(tab).not.toHaveAttribute("aria-description");
    expect(tab.querySelector("svg.icon-check")).toBeNull();
  });

  it("walks through Waiting with the arrow keys", () => {
    const { onSelect } = renderTabs({ waiting: 3 });
    fireEvent.keyDown(screen.getByRole("tablist"), { key: "ArrowRight" });
    expect(onSelect).toHaveBeenLastCalledWith("waiting");
    fireEvent.keyDown(screen.getByRole("tablist"), { key: "ArrowLeft" });
    expect(onSelect).toHaveBeenLastCalledWith("archived");
  });

  it("folds a phone's closed tabs only when there are four, keeping every count in view", () => {
    renderTabs({ waiting: 3, size: "page" });
    const snoozed = screen.getByRole("tab", { name: /Snoozed/ });
    expect(snoozed.querySelector("[data-tab-label]")).toHaveTextContent(/^Snoozed$/);
    expect(snoozed).toHaveTextContent("Snoozed2");
  });

  it("spells out all three names on a phone without Waiting", () => {
    renderTabs({ size: "page" });
    expect(document.querySelector("[data-tab-label]")).toBeNull();
    expect(screen.getByText("Archived")).toBeVisible();
  });
});
