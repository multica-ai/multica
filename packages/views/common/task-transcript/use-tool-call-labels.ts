"use client";

import { useMemo } from "react";
import { useT } from "../../i18n";
import type { ToolCallLabels } from "./tool-call-semantics";

export function useToolCallLabels(): ToolCallLabels {
  const { t } = useT("agents");
  return useMemo(() => ({
    skill: (name: string) => t(($) => $.transcript.kind_skill, { name }),
    mcp: (server: string, tool: string) => t(($) => $.transcript.kind_mcp, { server, tool }),
  }), [t]);
}
