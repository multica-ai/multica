import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatMessage } from "@multica/core/types";
import type { ReactElement } from "react";
import enChat from "../../locales/en/chat.json";
import { ChatMessageList } from "./chat-message-list";
import { resetRevealedLists } from "./stick-to-bottom";
import { resetChatViewMemory, saveChatScroll } from "./chat-view-memory";

// A list opens with the newest rows that fill its viewport and takes the rest
// once it has landed. What Virtuoso is handed is the contract here; the pixels
// are checked in a real browser by e2e/perf/chat-switch.spec.ts.

interface ListProps {
  data: unknown[];
  firstItemIndex: number;
  initialTopMostItemIndex: unknown;
  itemContent: (index: number, item: unknown) => ReactElement;
  startReached: () => void;
}
let opened: ListProps | undefined;
let latest: ListProps | undefined;

vi.mock("react-virtuoso", () => ({
  Virtuoso: (props: ListProps) => {
    opened ??= props;
    latest = props;
    return null;
  },
}));

const FIRST_INDEX = 1_000_000;
const messages: ChatMessage[] = Array.from({ length: 50 }, (_, i) => ({
  id: `m${i}`,
  chat_session_id: "s-1",
  role: "user",
  content: `message ${i}`,
  task_id: null,
  created_at: new Date(Date.UTC(2026, 0, 1) + i * 60_000).toISOString(),
}));

function open(viewportHeight: number, onLoadOlderMessages = vi.fn()) {
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(viewportHeight);
  render(
    <I18nProvider locale="en" resources={{ en: { chat: enChat } }}>
      <QueryClientProvider client={new QueryClient()}>
        <ChatMessageList
          active
          revealKey="s-1"
          messages={messages}
          firstItemIndex={FIRST_INDEX}
          pendingTask={null}
          availability={undefined}
          hasOlderMessages
          onLoadOlderMessages={onLoadOlderMessages}
        />
      </QueryClientProvider>
    </I18nProvider>,
  );
  return onLoadOlderMessages;
}

const lands = () => act(() => vi.advanceTimersByTimeAsync(400));

describe("ChatMessageList opening rows", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    opened = undefined;
    latest = undefined;
    resetRevealedLists();
    resetChatViewMemory();
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    resetChatViewMemory();
  });

  it("opens with the newest rows only and adds the older ones once it has landed", async () => {
    open(600);
    const total = 50;
    const first = opened!.data.length;
    expect(first).toBeGreaterThanOrEqual(600 / 44);
    expect(first).toBeLessThan(20);
    expect(opened!.initialTopMostItemIndex).toBe(0);
    // Same row, same index, before and after.
    expect(opened!.firstItemIndex).toBe(FIRST_INDEX + total - first);

    await lands();
    expect(latest!.data).toHaveLength(total);
    expect(latest!.firstItemIndex).toBe(FIRST_INDEX);
    expect(latest!.data.slice(-first)).toEqual(opened!.data);
  });

  it("does not ask for older messages while it still holds rows back", async () => {
    const onLoadOlder = open(600);
    opened!.startReached();
    expect(onLoadOlder).not.toHaveBeenCalled();

    await lands();
    latest!.startReached();
    expect(onLoadOlder).toHaveBeenCalledTimes(1);
  });

  it("opens with every row when returning to a saved reading position", () => {
    saveChatScroll("s-1", { atEnd: false, scrollTop: 400 });
    open(600);
    expect(opened!.data).toHaveLength(50);
    expect(opened!.firstItemIndex).toBe(FIRST_INDEX);
  });

  it("opens with every row at the newest one when the viewport has no height yet", () => {
    open(0);
    expect(opened!.data).toHaveLength(50);
    expect(opened!.initialTopMostItemIndex).toEqual({ index: "LAST", align: "end" });
  });
});
