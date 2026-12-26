"use client";

import { searchChats } from "@multica/core/search-index";
import type { SearchChatsResponse } from "@multica/core/types";
import { useDebouncedSearch } from "./use-debounced-search";

const NO_CHATS: SearchChatsResponse = { chats: [] };

export function useChatSearch(query: string, enabled: boolean) {
  return useDebouncedSearch(query, enabled, searchChats, NO_CHATS);
}
