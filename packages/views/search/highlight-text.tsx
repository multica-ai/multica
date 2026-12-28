"use client";

import { useMemo } from "react";
import { foldText, foldWithOffsets } from "@multica/core/search/fold";
import { fuzzyMatchIndices } from "./matching";

interface TextPart {
  text: string;
  highlight: boolean;
}

function partsFromIndices(text: string, indices: number[]): TextPart[] {
  const parts: TextPart[] = [];
  let cursor = 0;
  let i = 0;
  while (i < indices.length) {
    const start = indices[i]!;
    let end = start;
    while (i + 1 < indices.length && indices[i + 1]! === end + 1) {
      i++;
      end = indices[i]!;
    }
    if (start > cursor) {
      parts.push({ text: text.slice(cursor, start), highlight: false });
    }
    parts.push({ text: text.slice(start, end + 1), highlight: true });
    cursor = end + 1;
    i++;
  }
  if (cursor < text.length) {
    parts.push({ text: text.slice(cursor), highlight: false });
  }
  return parts;
}

export function HighlightText({ text, query }: { text: string; query: string }) {
  const parts = useMemo<TextPart[]>(() => {
    const trimmed = query.trim();
    if (!trimmed) return [{ text, highlight: false }];
    // Match ignoring diacritics, then mark the same letters in the original.
    const { folded, starts, ends } = foldWithOffsets(text);
    const lowerText = folded.toLowerCase();
    const phrase = foldText(trimmed);
    const terms = phrase.split(/\s+/).filter(Boolean);
    const hasExactPhrase = lowerText.includes(phrase.toLowerCase());
    const allTermsMatchContiguously =
      terms.length > 1 && terms.every((term) => lowerText.includes(term.toLowerCase()));

    // Prefer fuzzy character highlighting when the match came from a subsequence
    // (e.g. "chg st" -> "Change status", "criss" -> "Create issue").
    if (!hasExactPhrase && !allTermsMatchContiguously) {
      const fuzzy = fuzzyMatchIndices(text, trimmed);
      if (fuzzy && fuzzy.length > 0) {
        return partsFromIndices(text, fuzzy);
      }
    }

    // A query of bare combining marks folds away and would match everywhere.
    if (!phrase) return [{ text, highlight: false }];
    const escaped = phrase.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const patterns: string[] = [escaped];
    if (terms.length > 1) {
      for (const term of terms) {
        const e = term.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
        if (e && !patterns.includes(e)) patterns.push(e);
      }
    }
    const regex = new RegExp(`(${patterns.join("|")})`, "gi");
    const result: TextPart[] = [];
    let lastIndex = 0;
    let match: RegExpExecArray | null;
    while ((match = regex.exec(folded)) !== null) {
      const start = Math.max(starts[match.index]!, lastIndex);
      const end = ends[regex.lastIndex - 1]!;
      if (start > lastIndex) {
        result.push({ text: text.slice(lastIndex, start), highlight: false });
      }
      result.push({ text: text.slice(start, end), highlight: true });
      lastIndex = end;
    }
    if (lastIndex < text.length) {
      result.push({ text: text.slice(lastIndex), highlight: false });
    }
    return result.length > 0 ? result : [{ text, highlight: false }];
  }, [text, query]);

  return (
    <>
      {parts.map((part, i) =>
        part.highlight ? (
          <mark
            key={i}
            className="rounded-sm bg-[var(--find-match)] text-[var(--find-match-foreground)]"
          >
            {part.text}
          </mark>
        ) : (
          part.text
        ),
      )}
    </>
  );
}
