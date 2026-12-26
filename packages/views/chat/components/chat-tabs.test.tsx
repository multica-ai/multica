// @vitest-environment jsdom

import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import type { ChatTab } from "@multica/core/chat/filters";
import { renderWithI18n } from "../../test/i18n";
import { ChatTabs } from "./chat-tabs";

function ControlledChatTabs({ initial = "chats" }: { initial?: ChatTab }) {
  const [tab, setTab] = useState<ChatTab>(initial);
  return <ChatTabs tab={tab} onTabChange={setTab} />;
}

beforeEach(() => {
  useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
});

afterEach(() => {
  cleanup();
  useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
});

describe("ChatTabs", () => {
  it("shows label only on active tab and icon only on inactive tab", () => {
    renderWithI18n(<ControlledChatTabs />);
    const tablist = screen.getByRole("tablist", { name: "Chat views" });

    const labelOf = (name: string) =>
      within(tablist).getByText(name).closest("[data-tab-label]");
    const iconOf = (tabEl: HTMLElement) =>
      tabEl.querySelector("[data-tab-icon]");

    const chatsTab = screen.getByRole("tab", { name: "Chats" });
    const archivedTab = screen.getByRole("tab", { name: "Archived" });

    expect(chatsTab).toHaveAttribute("aria-selected", "true");
    expect(archivedTab).toHaveAttribute("aria-selected", "false");
    expect(labelOf("Chats")).not.toHaveClass("opacity-0");
    expect(iconOf(chatsTab)).toHaveClass("w-0", "opacity-0");
    expect(labelOf("Archived")).toHaveClass("w-0", "opacity-0");
    expect(iconOf(archivedTab)).not.toHaveClass("opacity-0");

    fireEvent.click(archivedTab);

    expect(archivedTab).toHaveAttribute("aria-selected", "true");
    expect(chatsTab).toHaveAttribute("aria-selected", "false");
    expect(labelOf("Archived")).not.toHaveClass("opacity-0");
    expect(iconOf(archivedTab)).toHaveClass("w-0", "opacity-0");
    expect(labelOf("Chats")).toHaveClass("w-0", "opacity-0");
    expect(iconOf(chatsTab)).not.toHaveClass("opacity-0");
  });

  it("moves selection and focus with ArrowRight and ArrowLeft", () => {
    renderWithI18n(<ControlledChatTabs />);
    const chatsTab = screen.getByRole("tab", { name: "Chats" });
    const archivedTab = screen.getByRole("tab", { name: "Archived" });

    chatsTab.focus();
    fireEvent.keyDown(chatsTab, { key: "ArrowRight" });
    expect(archivedTab).toHaveAttribute("aria-selected", "true");
    expect(archivedTab).toHaveFocus();

    fireEvent.keyDown(archivedTab, { key: "ArrowLeft" });
    expect(chatsTab).toHaveAttribute("aria-selected", "true");
    expect(chatsTab).toHaveFocus();
  });

  it("switches immediately without inline animation styles under reduced motion", () => {
    useAppearanceStore.setState({ reduceMotion: true });
    renderWithI18n(<ControlledChatTabs />);

    const tablist = screen.getByRole("tablist", { name: "Chat views" });
    const archivedTab = screen.getByRole("tab", { name: "Archived" });
    fireEvent.click(archivedTab);

    expect(archivedTab).toHaveAttribute("aria-selected", "true");
    expect(within(tablist).getByText("Archived").closest("[data-tab-label]")).not.toHaveClass(
      "opacity-0",
    );
    for (const part of tablist.querySelectorAll<HTMLElement>("[data-tab-icon], [data-tab-label]")) {
      expect(part.style.width).toBe("");
      expect(part.style.opacity).toBe("");
    }
  });
});
