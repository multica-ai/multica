"use client";

import { useCallback, useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { chatMessagesPageOptions } from "@multica/core/chat/queries";
import type { ChatMessagesPage } from "@multica/core/types";
import type { ChatAnnotationPagesFetchResult } from "./use-chat-annotations";

const NOT_FETCHED: Promise<ChatAnnotationPagesFetchResult> = Promise.resolve({});
const EMPTY_PAGES: readonly ChatMessagesPage[] = [];

/**
 * A chat's message pages for one topic filter (null: all messages, a topic
 * id, or "general").
 *
 * Switching the filter keeps the previous filter's pages on screen as a
 * placeholder until the new filter's first page arrives, so the conversation
 * never empties between filters. `stale` says the pages are that placeholder
 * and `shownFilter` names the filter they belong to. Placeholders never cross
 * chats: another chat's messages are not a stand-in for this one's.
 */
export function useChatMessagePages(
  sessionId: string | null,
  topicFilter: string | null,
  enabled: boolean,
) {
  const query = useInfiniteQuery({
    ...chatMessagesPageOptions(sessionId ?? "", 50, topicFilter),
    enabled: !!sessionId && enabled,
    placeholderData: (previous, previousQuery) =>
      sessionId && previousQuery?.queryKey[2] === sessionId ? previous : undefined,
  });
  const stale = !!query.isPlaceholderData;

  const [shownFilter, setShownFilter] = useState(topicFilter);
  if (!stale && shownFilter !== topicFilter) setShownFilter(topicFilter);

  const { fetchNextPage } = query;
  // An older page of a placeholder would be fetched with the new filter but
  // the previous filter's cursor; loading older messages waits for the real
  // page instead.
  const fetchOlder = useCallback(
    (options?: { cancelRefetch?: boolean }): Promise<ChatAnnotationPagesFetchResult> =>
      stale ? NOT_FETCHED : fetchNextPage(options),
    [stale, fetchNextPage],
  );

  return {
    pages: sessionId ? query.data?.pages ?? EMPTY_PAGES : EMPTY_PAGES,
    isLoading: query.isLoading,
    stale,
    shownFilter: stale ? shownFilter : topicFilter,
    hasOlder: !!query.hasNextPage,
    isFetchingOlder: query.isFetchingNextPage,
    fetchOlder,
  };
}
