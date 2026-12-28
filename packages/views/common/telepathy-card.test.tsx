import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen } from "@testing-library/react";
import type { Telepathy, TelepathyDelivery } from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";
import { TelepathyCard, TelepathySensitiveReply, type TelepathyCardProps } from "./telepathy-card";

const base: Telepathy = {
  id: "tp-1",
  task_id: "task-1",
  agent_id: "agent-1",
  source: "tool",
  kind: "ask",
  sensitive_reply: false,
  run_live: true,
  waiting: false,
  status: "open",
};

function answered(delivery: TelepathyDelivery | undefined, sensitive = false): Telepathy {
  return {
    ...base,
    status: "answered",
    reply: { author_id: "user-1", comment_id: "c-2", sensitive, delivery, replied_at: "2026-12-18T10:01:00Z" },
  };
}

function renderCard(overrides: Partial<TelepathyCardProps> = {}) {
  const onSend = overrides.onSend ?? vi.fn().mockResolvedValue(true);
  const props: TelepathyCardProps = {
    telepathy: base,
    agentName: "Lambda",
    liveness: { live: true, waiting: false },
    canReply: true,
    children: <p>Which staging account should I use?</p>,
    ...overrides,
    onSend,
  };
  const view = renderWithI18n(<TelepathyCard {...props} />);
  return { ...view, onSend, props };
}

const state = () => screen.getByTestId("telepathy-state").textContent ?? "";
const input = () => screen.getByTestId("telepathy-reply-input") as HTMLInputElement | HTMLTextAreaElement;

describe("TelepathyCard", () => {
  it("marks the message as Telepathy from the agent and shows the message", () => {
    renderCard();
    const card = screen.getByTestId("telepathy-card");
    expect(card.getAttribute("data-telepathy-id")).toBe("tp-1");
    expect(card.textContent).toContain("Telepathy");
    expect(card.textContent).toContain("from Lambda");
    expect(screen.getByText("Which staging account should I use?")).toBeTruthy();
  });

  it("says a reply goes into the live run", () => {
    renderCard();
    expect(state()).toContain("Goes into the live run");
    expect(state()).not.toContain("waiting");
    expect(screen.getByTestId("telepathy-card").getAttribute("data-telepathy-live")).toBe("true");
  });

  it("says when the agent is waiting for the reply", () => {
    renderCard({ liveness: { live: true, waiting: true } });
    expect(state()).toContain("Goes into the live run");
    expect(state()).toContain("The agent is waiting for your reply");
  });

  it("says a reply starts a new run once the run has ended, and keeps the reply box", () => {
    renderCard({ liveness: { live: false, waiting: false } });
    expect(state()).toContain("The run has ended. Your reply starts a new run.");
    expect(state()).not.toContain("live run");
    expect(input()).toBeTruthy();
  });

  it("sends on Enter, keeps Shift+Enter for a new line, and clears after the server accepts", async () => {
    const { onSend } = renderCard();
    const box = input();
    expect(box.tagName).toBe("TEXTAREA");
    expect(box.getAttribute("enterkeyhint")).toBe("send");
    expect(box.getAttribute("inputmode")).toBe("text");
    fireEvent.change(box, { target: { value: "  use staging-2  " } });
    fireEvent.keyDown(box, { key: "Enter", shiftKey: true });
    expect(onSend).not.toHaveBeenCalled();
    await act(async () => {
      fireEvent.keyDown(box, { key: "Enter" });
    });
    expect(onSend).toHaveBeenCalledWith("use staging-2", false);
    expect(input().value).toBe("");
  });

  it("keeps the text when the send fails", async () => {
    const { onSend } = renderCard({ onSend: vi.fn().mockResolvedValue(false) });
    fireEvent.change(input(), { target: { value: "retry me" } });
    await act(async () => {
      fireEvent.click(screen.getByTestId("telepathy-send"));
    });
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(input().value).toBe("retry me");
  });

  it("does not send an empty reply", () => {
    const { onSend } = renderCard();
    expect((screen.getByTestId("telepathy-send") as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(input(), { target: { value: "   " } });
    fireEvent.keyDown(input(), { key: "Enter" });
    expect(onSend).not.toHaveBeenCalled();
  });

  it("preselects Sensitive when the agent asked for it and sends a masked value as typed", async () => {
    const { onSend } = renderCard({ telepathy: { ...base, sensitive_reply: true } });
    const toggle = screen.getByTestId("telepathy-sensitive-toggle");
    expect(toggle.getAttribute("aria-pressed")).toBe("true");
    const box = input();
    expect(box.tagName).toBe("INPUT");
    expect(box.getAttribute("type")).toBe("password");
    expect(box.getAttribute("autocomplete")).toBe("off");
    expect(box.getAttribute("enterkeyhint")).toBe("send");
    fireEvent.change(box, { target: { value: "481 516" } });
    await act(async () => {
      fireEvent.keyDown(box, { key: "Enter" });
    });
    expect(onSend).toHaveBeenCalledWith("481 516", true);
  });

  it("switches between plain and masked input with the toggle", () => {
    renderCard();
    const toggle = screen.getByTestId("telepathy-sensitive-toggle");
    expect(toggle.getAttribute("aria-pressed")).toBe("false");
    fireEvent.change(input(), { target: { value: "1234" } });
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-pressed")).toBe("true");
    expect(input().getAttribute("type")).toBe("password");
    expect(input().value).toBe("1234");
  });

  it.each([
    ["wait", "Received while the agent waited"],
    ["run", "Delivered to the live run"],
    ["follow_up", "Started a new run"],
  ] as const)("shows who answered and where a %s reply went", (delivery, label) => {
    renderCard({ telepathy: answered(delivery), answeredByName: "Sam", liveness: { live: false, waiting: false } });
    expect(state()).toContain("Answered by Sam");
    expect(state()).toContain(label);
    expect(screen.getByTestId("telepathy-card").getAttribute("data-telepathy-status")).toBe("answered");
  });

  it("leaves the delivery unsaid when this client does not know it", () => {
    renderCard({ telepathy: answered(undefined), answeredByName: "Sam" });
    expect(state()).toContain("Answered by Sam");
    expect(state()).not.toContain("·");
  });

  it("collapses the reply box once answered and opens it again with Reply", () => {
    renderCard({ telepathy: answered("run"), answeredByName: "Sam", liveness: { live: true, waiting: false } });
    expect(screen.queryByTestId("telepathy-reply-input")).toBeNull();
    expect(state()).not.toContain("Goes into the live run");
    fireEvent.click(screen.getByRole("button", { name: "Reply" }));
    expect(input()).toBeTruthy();
    // A later reply follows the same routing, so the hint comes back.
    expect(state()).toContain("Goes into the live run");
  });

  it("marks an ask as a Question and a share as FYI", () => {
    const { unmount } = renderCard();
    expect(screen.getByTestId("telepathy-kind").textContent).toBe("Question");
    expect(screen.getByTestId("telepathy-card").getAttribute("data-telepathy-kind")).toBe("ask");
    unmount();
    renderCard({ telepathy: { ...base, kind: "share" } });
    expect(screen.getByTestId("telepathy-kind").textContent).toBe("FYI");
    expect(screen.getByTestId("telepathy-card").getAttribute("data-telepathy-kind")).toBe("share");
  });

  it("treats a payload without a kind as an ask", () => {
    const { kind: _kind, ...legacy } = base;
    renderCard({ telepathy: legacy as Telepathy });
    expect(screen.getByTestId("telepathy-card").getAttribute("data-telepathy-kind")).toBe("ask");
    expect(screen.getByTestId("telepathy-kind").textContent).toBe("Question");
    expect(input()).toBeTruthy();
    expect(screen.getByTestId("telepathy-sensitive-toggle")).toBeTruthy();
  });

  it("gives an open ask the warning accent and leaves an answered ask calm", () => {
    const { unmount } = renderCard();
    expect(screen.getByTestId("telepathy-card").className).toContain("border-warning/40");
    expect(screen.getByTestId("telepathy-kind").className).toContain("bg-warning/15");
    unmount();
    renderCard({ telepathy: answered("run"), answeredByName: "Sam" });
    expect(screen.getByTestId("telepathy-card").className).not.toContain("warning");
    expect(screen.getByTestId("telepathy-kind").className).not.toContain("warning");
  });

  it("makes an ask the agent is waiting on the strongest state", () => {
    renderCard({ liveness: { live: true, waiting: true } });
    const card = screen.getByTestId("telepathy-card");
    expect(card.className).toContain("border-warning/60");
    expect(card.className).toContain("bg-warning/5");
    const waiting = screen.getByTestId("telepathy-waiting");
    expect(waiting.textContent).toBe("The agent is waiting for your reply");
    // Warning on the icon, foreground text: amber text on a light tint fails contrast.
    expect(waiting.querySelector("svg")?.getAttribute("class")).toContain("text-warning");
    expect(waiting.className).toContain("text-foreground");
    expect(waiting.className).toContain("font-semibold");
  });

  it("heads the card with Telepathy's accent and whether the run is live", () => {
    const { unmount } = renderCard();
    const header = screen.getByTestId("telepathy-card-header");
    expect(header.textContent).toContain("Telepathy · live run");
    expect(header.className).toContain("bg-pr-merged/8");
    expect(header.querySelector("svg")?.getAttribute("class")).toContain("text-pr-merged");
    unmount();
    renderCard({ liveness: { live: false, waiting: false } });
    expect(screen.getByTestId("telepathy-card-header").textContent).toContain("Telepathy · run ended");
    expect(screen.getByTestId("telepathy-card-header").textContent).not.toContain("live run");
  });

  it("takes Telepathy's accent on the border once nothing is asked of the person", () => {
    renderCard({ telepathy: answered("run") });
    expect(screen.getByTestId("telepathy-card").className).toContain("border-pr-merged/30");
    expect(screen.getByTestId("telepathy-kind").className).toContain("bg-pr-merged/10");
  });

  it("is a labelled group that announces its state politely", () => {
    const { unmount } = renderCard();
    expect(screen.getByRole("group", { name: "Telepathy question from Lambda, live run" })).toBe(
      screen.getByTestId("telepathy-card"),
    );
    expect(screen.getByTestId("telepathy-state").getAttribute("aria-live")).toBe("polite");
    unmount();
    renderCard({ telepathy: { ...base, kind: "share" }, liveness: { live: false, waiting: false } });
    expect(screen.getByRole("group", { name: "Telepathy FYI from Lambda, run ended" })).toBeTruthy();
  });

  it("keeps every control keyboard reachable with a visible focus ring", () => {
    renderCard();
    const toggle = screen.getByTestId("telepathy-sensitive-toggle");
    const box = input();
    const send = screen.getByTestId("telepathy-send");
    for (const control of [toggle, box, send]) {
      expect(control.getAttribute("tabindex")).not.toBe("-1");
      expect(control.className).toMatch(/focus-visible:(ring|border|outline)/);
    }
    toggle.focus();
    expect(document.activeElement).toBe(toggle);
  });

  it("keeps a share calm, with the reply box behind Reply and no Sensitive toggle", async () => {
    const { onSend } = renderCard({
      telepathy: { ...base, kind: "share", sensitive_reply: true, waiting: true },
      liveness: { live: true, waiting: true },
    });
    const card = screen.getByTestId("telepathy-card");
    expect(card.className).not.toContain("warning");
    expect(screen.getByTestId("telepathy-kind").className).not.toContain("warning");
    expect(screen.queryByTestId("telepathy-reply-input")).toBeNull();
    expect(screen.queryByTestId("telepathy-send")).toBeNull();
    expect(state()).toContain("Goes into the live run");
    fireEvent.click(screen.getByTestId("telepathy-reply-open"));
    expect(screen.queryByTestId("telepathy-reply-open")).toBeNull();
    expect(screen.queryByTestId("telepathy-sensitive-toggle")).toBeNull();
    expect(input().tagName).toBe("TEXTAREA");
    expect(screen.getByTestId("telepathy-send")).toBeTruthy();
    fireEvent.change(input(), { target: { value: "thanks, noted" } });
    await act(async () => {
      fireEvent.click(screen.getByTestId("telepathy-send"));
    });
    expect(onSend).toHaveBeenCalledWith("thanks, noted", false);
    expect(screen.queryByTestId("telepathy-reply-input")).toBeNull();
  });

  it("says a reply to a share starts a new run once the run has ended", () => {
    renderCard({ telepathy: { ...base, kind: "share" }, liveness: { live: false, waiting: false } });
    expect(state()).toContain("The run has ended. Your reply starts a new run.");
    expect(screen.getByTestId("telepathy-reply-open")).toBeTruthy();
  });

  it("offers no Reply on a share to readers who cannot reply", () => {
    renderCard({ telepathy: { ...base, kind: "share" }, canReply: false });
    expect(screen.queryByTestId("telepathy-reply-open")).toBeNull();
    expect(screen.queryByTestId("telepathy-reply-input")).toBeNull();
  });

  it("hides the reply box from readers who cannot reply", () => {
    renderCard({ canReply: false });
    expect(screen.queryByTestId("telepathy-reply-input")).toBeNull();
    expect(screen.queryByTestId("telepathy-send")).toBeNull();
  });
});

describe("TelepathySensitiveReply", () => {
  it("names a sensitive reply instead of showing its text", () => {
    renderWithI18n(<TelepathySensitiveReply />);
    expect(screen.getByTestId("telepathy-sensitive-reply").textContent).toBe("Sensitive reply sent to the run");
  });
});
