"use client";

import {
  Bot,
  Brain,
  CircleAlert,
  FilePen,
  FileText,
  Search,
  Terminal,
  Wrench,
} from "@multica/ui/icons";
import { isCallStep, type TraceStep } from "./build-steps";
import { readCommandInput } from "./trace-event-presenter";

export type SemanticStepCategory =
  | "command"
  | "edit"
  | "write"
  | "search"
  | "read"
  | "tool"
  | "thinking"
  | "text"
  | "error";

/**
 * Classifies a step by input shape rather than provider-specific tool names,
 * so Claude Code, Codex, Gemini, and OpenClaw render consistent semantics.
 */
export function semanticStepCategory(step: TraceStep): SemanticStepCategory {
  if (!isCallStep(step)) {
    return step.kind;
  }

  const input = step.call?.input;
  if (input) {
    // Use readCommandInput so file-editor tools like `str_replace_editor`
    // (`{ command: "view", path: "..." }`) stay classified as edit/read.
    if (readCommandInput(input)) return "command";
    if (
      typeof input.old_string === "string" ||
      typeof input.old_str === "string" ||
      Array.isArray(input.edits) ||
      Boolean(input.changes) ||
      typeof input.patch === "string"
    ) {
      return "edit";
    }
    if (
      typeof input.content === "string" &&
      (typeof input.file_path === "string" || typeof input.path === "string")
    ) {
      return "write";
    }
    if (typeof input.query === "string" || typeof input.pattern === "string") return "search";
    if (typeof input.file_path === "string" || typeof input.path === "string") return "read";
  }

  const lowered = step.tool.toLowerCase();
  if (lowered.includes("bash") || lowered.includes("shell") || lowered.includes("command") || lowered.includes("terminal")) {
    return "command";
  }
  if (lowered.includes("edit") || lowered.includes("patch") || lowered.includes("replace")) {
    return "edit";
  }
  if (lowered.includes("write") || lowered.includes("create_file")) {
    return "write";
  }
  if (lowered.includes("search") || lowered.includes("grep") || lowered.includes("glob") || lowered.includes("find")) {
    return "search";
  }
  if (lowered.includes("read") || lowered.includes("view_file") || lowered.includes("cat")) {
    return "read";
  }

  return "tool";
}

export function StepIcon({ step, className }: { step: TraceStep; className?: string }) {
  switch (semanticStepCategory(step)) {
    case "thinking":
      return <Brain aria-hidden className={className} />;
    case "error":
      return <CircleAlert aria-hidden className={className} />;
    case "text":
      return <Bot aria-hidden className={className} />;
    case "command":
      return <Terminal aria-hidden className={className} />;
    case "edit":
    case "write":
      return <FilePen aria-hidden className={className} />;
    case "search":
      return <Search aria-hidden className={className} />;
    case "read":
      return <FileText aria-hidden className={className} />;
    default:
      return <Wrench aria-hidden className={className} />;
  }
}
