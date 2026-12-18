"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useFeatureEnabled } from "@multica/core/config";
import { CHAT_TOPICS_FLAG } from "@multica/core/feature-flags";
import {
  chatTopicMergesOptions,
  chatTopicsOptions,
  GENERAL_TOPIC,
  type ChatTopicMerges,
} from "@multica/core/chat/topics";
import type { ChatSession, ChatTopic } from "@multica/core/types";

const EMPTY: ChatTopic[] = [];

/**
 * Whether this chat offers topics: the flag is on and the chat is neither
 * bound to an external channel nor a project's main chat (the server refuses
 * topic routes for those).
 */
export function useChatTopicsEnabled(session: ChatSession | null | undefined): boolean {
  const flag = useFeatureEnabled(CHAT_TOPICS_FLAG, false);
  return flag && !!session?.id && !session.channel_source && !session.is_project_main;
}

/** A chat's topics in rail order, split into open and closed. */
export function useChatTopics(sessionId: string | null | undefined, enabled: boolean) {
  const { data, isLoading } = useQuery(chatTopicsOptions(sessionId ?? "", enabled));
  const topics = enabled && sessionId ? data ?? EMPTY : EMPTY;
  const split = useMemo(
    () => ({
      open: topics.filter((t) => t.status === "open"),
      closed: topics.filter((t) => t.status === "closed"),
    }),
    [topics],
  );
  return { topics, ...split, isLoading: enabled && isLoading };
}

/**
 * The filters the rail lists before its Closed group, in its order: All
 * messages (null), General, then the open topics. Previous / Next topic step
 * through these.
 */
export function topicRailFilters(open: readonly ChatTopic[]): ChatTopicFilter[] {
  return [null, GENERAL_TOPIC, ...open.map((topic) => topic.id)];
}

const NO_MERGES: ChatTopicMerges = {};

/**
 * Where merged topics of this chat went (source id to target id), from this
 * client's merges and the server's topic events.
 */
export function useChatTopicMerges(sessionId: string | null | undefined, enabled: boolean): ChatTopicMerges {
  const { data } = useQuery({ ...chatTopicMergesOptions(sessionId ?? ""), enabled: enabled && !!sessionId });
  return enabled && sessionId ? data ?? NO_MERGES : NO_MERGES;
}

/**
 * The message filter in the URL (`&topic=`): a topic id, "general", or null
 * for the whole chat.
 */
export type ChatTopicFilter = string | null;

/** Where the composer files the next message. */
export type ChatTopicTarget = "auto" | typeof GENERAL_TOPIC | (string & {});

export function topicTargetForFilter(filter: ChatTopicFilter): ChatTopicTarget {
  return filter ?? "auto";
}

/** The send parameter for a composer target; undefined lets the server file it. */
export function sendTopicIdForTarget(target: ChatTopicTarget): string | undefined {
  return target === "auto" ? undefined : target;
}
