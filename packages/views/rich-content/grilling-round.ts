import { fromMarkdown } from "mdast-util-from-markdown";
import type { List, PhrasingContent, Root, RootContent } from "mdast";
import { validateQuestionRound } from "@multica/core/markdown/question-round";

const grillingMarker = /(?:^|\n) {0,3}❓\uFE0F?[ \t]+\*\*Q\d+\*\*/;
const priorityMarker = /(?:^|\n)#{2,3}[ \t]+\d+\..+\?[ \t]+·[ \t]+(?:alta|cr[ií]tica|high|critical)[ \t]*(?:\r?\n|$)/i;
const freeAnswerMarker = /^(?:resposta livre|free answer)\b/i;

type QuestionStart = {
  kind: "grilling" | "priority";
  id: string;
  prompt: string;
  priority: "critical" | "high";
};

function readInline(parts: PhrasingContent[]): string | undefined {
  const text: string[] = [];
  for (const part of parts) {
    if (part.type === "text" || part.type === "inlineCode") {
      text.push(part.value);
    } else if (part.type === "break") {
      text.push("\n");
    } else if (part.type === "strong" || part.type === "emphasis" || part.type === "link") {
      const inner = readInline(part.children);
      if (inner === undefined) return undefined;
      text.push(part.type === "link" && inner !== part.url ? `${inner} (${part.url})` : inner);
    } else {
      // ponytail: Preserve unsupported markup until the card can render it.
      return undefined;
    }
  }
  return text.join("");
}

function readStart(node: RootContent): QuestionStart | undefined {
  if (node.type === "paragraph") {
    const [marker, number] = node.children;
    if (marker?.type !== "text" || !/^❓\uFE0F?\s*$/.test(marker.value) || number?.type !== "strong") return undefined;
    const id = /^Q([1-9]\d*)$/.exec(readInline(number.children) ?? "")?.[1];
    const prompt = /^❓\uFE0F?\s+Q\d+\s*[-–—]\s*([^:\n]+):\s*([\s\S]*)$/.exec(readInline(node.children)?.trim() ?? "");
    if (!id || !prompt) return undefined;
    return { kind: "grilling", id: `q${id}`, prompt: prompt[2] || prompt[1]!, priority: "high" };
  }
  if (node.type !== "heading" || (node.depth !== 2 && node.depth !== 3)) return undefined;
  const ranked = /^([1-9]\d*)\.\s+(.+\?)\s+·\s+(alta|cr[ií]tica|high|critical)$/i.exec(readInline(node.children) ?? "");
  if (!ranked) return undefined;
  return {
    kind: "priority",
    id: `q${ranked[1]}`,
    prompt: ranked[2]!,
    priority: /^(?:cr[ií]tica|critical)$/i.test(ranked[3]!) ? "critical" : "high",
  };
}

function readRecommendation(node: RootContent, kind: QuestionStart["kind"]): string | undefined {
  if (node.type !== "paragraph") return undefined;
  const text = readInline(node.children);
  if (!text) return undefined;
  const marker = kind === "grilling"
    ? /^➡\uFE0F?\s+/
    : /^(?:recomenda[cç][aã]o|recommendation)(?:\s*:\s*|\s+(?=[A-Z](?:[.)]|\s+[–—-])))/i;
  if (!marker.test(text)) return undefined;
  const recommendation = text.replace(marker, "");
  const lines = recommendation.split("\n");
  const instruction = kind === "priority" ? lines.findIndex((line) => freeAnswerMarker.test(line.trim())) : -1;
  return (instruction === -1 ? recommendation : lines.slice(0, instruction).join("\n")).trim() || undefined;
}

function isFreeAnswerInstruction(node: RootContent | undefined): boolean {
  if (node?.type !== "paragraph") return false;
  const label = node.children[0];
  return label?.type === "strong" && freeAnswerMarker.test(readInline(label.children) ?? "");
}

function readChoices(list: List, kind: QuestionStart["kind"]) {
  const labels = list.children.map(({ children }) => {
    const first = children[0];
    return children.length === 1 && first?.type === "paragraph" ? readInline(first.children)?.trim() : undefined;
  });
  if (!labels.every((label): label is string => !!label)) return undefined;

  const checkbox = /^\[[ xX]\]\s+/;
  const multiple = labels.every((label) => checkbox.test(label));
  if (!multiple && labels.some((label) => checkbox.test(label))) return undefined;
  if (kind === "priority" && !multiple && !labels.every((label) => /^[A-Z](?:[.)]|\s*[:–—-])\s+/.test(label))) {
    return undefined;
  }
  return {
    mode: multiple ? "multiple" : "single",
    options: labels.map((label, index) => ({
      id: `option-${index + 1}`,
      label: multiple ? label.replace(checkbox, "") : label,
    })),
  } as const;
}

export function readGrillingRound(content: string) {
  if (!grillingMarker.test(content) && !priorityMarker.test(content)) return undefined;

  let tree: Root;
  try {
    tree = fromMarkdown(content);
  } catch {
    return undefined;
  }
  const { children } = tree;
  const starts = [];
  for (const [index, node] of children.entries()) {
    if (node.type !== "paragraph" && node.type !== "heading") continue;
    const question = readStart(node);
    if (question) {
      starts.push({ ...question, index });
      continue;
    }
    const raw = content.slice(node.position?.start.offset, node.position?.end.offset);
    if ((node.type === "paragraph" ? grillingMarker : priorityMarker).test(raw.split("\n", 1)[0] ?? "")) return undefined;
  }
  const first = starts[0];
  if (!first || starts.length > 24 || starts.some((question) => question.kind !== first.kind)) return undefined;

  const questions = [];
  let endOffset: number | undefined;
  for (const [index, start] of starts.entries()) {
    const next = starts[index + 1];
    const blocks = children.slice(start.index + 1, next?.index);
    const recommendationIndex = blocks.findIndex((node) => !!readRecommendation(node, start.kind));
    const recommendationBlock = blocks[recommendationIndex];
    const recommendation = recommendationBlock && readRecommendation(recommendationBlock, start.kind);
    if (!recommendation || !recommendationBlock) return undefined;
    const afterRecommendation = recommendationIndex + 1;
    const possibleInstruction = blocks[afterRecommendation];
    const instruction = start.kind === "priority" && isFreeAnswerInstruction(possibleInstruction) ? possibleInstruction : undefined;
    if (next && blocks.slice(afterRecommendation + Number(!!instruction)).some((node) => node.type !== "thematicBreak")) return undefined;

    const prompt = [start.prompt];
    let choices: ReturnType<typeof readChoices>;
    for (const node of blocks.slice(0, recommendationIndex)) {
      if (node.type === "paragraph") {
        const context = readInline(node.children)?.trim();
        if (!context) return undefined;
        prompt.push(context);
      } else if (node.type === "list" && !choices) {
        choices = readChoices(node, start.kind);
        if (!choices) return undefined;
      } else {
        return undefined;
      }
    }

    if (!choices && start.kind === "priority") return undefined;
    questions.push({
      id: start.id,
      prompt: prompt.join("\n\n"),
      priority: start.priority,
      recommendation,
      mode: choices?.mode ?? "single",
      options: choices?.options ?? [{ id: "recommendation", label: recommendation }],
    });
    endOffset = (instruction ?? recommendationBlock).position?.end.offset;
  }

  const startOffset = children[first.index]?.position?.start.offset;
  const round = validateQuestionRound({ version: 1, id: "grilling", questions });
  if (!round || startOffset === undefined || endOffset === undefined) return undefined;
  return { round, startOffset, endOffset };
}
