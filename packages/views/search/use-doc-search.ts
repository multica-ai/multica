"use client";

import { searchDocs } from "@multica/core/search-index";
import type { SearchDocsResponse } from "@multica/core/types";
import { useDebouncedSearch } from "./use-debounced-search";

const NO_DOCS: SearchDocsResponse = { docs: [] };

export function useDocSearch(query: string, enabled: boolean) {
  return useDebouncedSearch(query, enabled, searchDocs, NO_DOCS);
}
