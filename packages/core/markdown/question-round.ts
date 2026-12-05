import { z } from "zod";

export const QUESTION_FENCE = "multica-question";
export const ASK_USER_QUESTION_FENCE = "AskUserQuestion";

export type QuestionFenceLanguage = typeof QUESTION_FENCE | typeof ASK_USER_QUESTION_FENCE;

export function questionFenceLanguage(language: string | null | undefined): QuestionFenceLanguage | undefined {
  if (language === QUESTION_FENCE) return QUESTION_FENCE;
  if (language?.toLowerCase() === ASK_USER_QUESTION_FENCE.toLowerCase()) return ASK_USER_QUESTION_FENCE;
  return undefined;
}
export const OTHER_ANSWER = "other";
export const MAX_OTHER_ANSWER_LENGTH = 500;

const id = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/);
const text = z.string().trim().min(1).max(500);
const option = z.object({ id, label: text });
const question = z.object({
  id,
  prompt: text,
  priority: z.enum(["high", "critical"]),
  mode: z.enum(["single", "multiple"]),
  options: z.array(option).max(12),
  recommendation: text.optional(),
});
const decidedQuestion = z.object({
  id,
  prompt: text,
  priority: z.enum(["medium", "low"]),
  answer: text,
});

const unique = (ids: string[]) => new Set(ids).size === ids.length;
const roundSchema = z.object({
  version: z.literal(1),
  id,
  questions: z.array(question).max(24),
  decided: z.array(decidedQuestion).max(24).default([]),
}).refine(({ questions, decided }) => {
  const ids = [...questions, ...decided].map((item) => item.id);
  return ids.length > 0 && unique(ids) && questions.every(({ options }) => {
    const ids = options.map((item) => item.id);
    return unique(ids) && !ids.includes(OTHER_ANSWER);
  });
});

export type QuestionRound = z.infer<typeof roundSchema>;
export type QuestionDraft = ReadonlyMap<string, { selected: string[]; other: string }>;

export function validateQuestionRound(data: unknown): QuestionRound | undefined {
  const parsed = roundSchema.safeParse(data);
  return parsed.success ? parsed.data : undefined;
}

const askUserQuestionSchema = z.object({
  questions: z.array(z.object({
    question: text,
    options: z.array(z.object({
      label: text,
      description: z.string().trim().max(500).optional(),
    })).min(1).max(12),
    multiSelect: z.boolean().default(false),
  })).min(1).max(24),
});

const recommendedSuffix = /\s*\((?:recommended|recomendad[oa])\)$/i;

function parseAskUserQuestion(data: unknown): QuestionRound | undefined {
  const parsed = askUserQuestionSchema.safeParse(data);
  if (!parsed.success) return undefined;

  return validateQuestionRound({
    version: 1,
    id: "ask-user-question",
    questions: parsed.data.questions.map(({ question, options, multiSelect }, index) => {
      const recommended = options.find(({ label }) => recommendedSuffix.test(label));
      return {
        id: `q${index + 1}`,
        prompt: question,
        priority: "high",
        mode: multiSelect ? "multiple" : "single",
        recommendation: recommended?.label.replace(recommendedSuffix, ""),
        options: options.map(({ label, description }, index) => {
          const choice = label.replace(recommendedSuffix, "");
          return {
            id: `option-${index + 1}`,
            label: description ? `${choice} — ${description}` : choice,
          };
        }),
      };
    }),
  });
}

export function parseQuestionRound(
  body: string,
  language: QuestionFenceLanguage = QUESTION_FENCE,
): QuestionRound | undefined {
  try {
    const data: unknown = JSON.parse(body);
    return language === ASK_USER_QUESTION_FENCE ? parseAskUserQuestion(data) : validateQuestionRound(data);
  } catch {
    return undefined;
  }
}

export function questionAnswerHeader(roundId: string, sourceId: string): string {
  return `Multica question answers · round \`${roundId}\` · source \`${sourceId}\``;
}

export function formatQuestionAnswers(round: QuestionRound, sourceId: string, draft: QuestionDraft) {
  const incomplete: string[] = [];
  const lines = round.questions.flatMap((question, index) => {
    const entry = draft.get(question.id);
    const selected = new Set(entry?.selected);
    const choices = question.options.filter((option) => selected.has(option.id));
    const hasOther = selected.has(OTHER_ANSWER);
    const other = entry?.other.trim() ?? "";
    if (
      selected.size === 0 ||
      (question.mode === "single" && selected.size !== 1) ||
      selected.size !== choices.length + Number(hasOther) ||
      (hasOther && (!other || other.length > MAX_OTHER_ANSWER_LENGTH))
    ) {
      incomplete.push(question.id);
      return [];
    }

    return [
      `${index + 1}. [${question.id}] ${question.prompt}`,
      ...choices.map(({ id, label }) => `   - [${id}] ${label}`),
      ...(hasOther ? [`   - [${OTHER_ANSWER}] ${other}`] : []),
    ];
  });

  // Indented Markdown keeps answers readable and prevents quoted mention markup
  // from routing an issue reply to a different agent.
  const answers = lines.join("\n").split(/\r\n?|\n/).map((line) => `    ${line}`).join("\n");
  const content = `${questionAnswerHeader(round.id, sourceId)}\n\n${answers}`;
  return { content, incomplete, tooLong: new TextEncoder().encode(content).length > 64 * 1024 };
}
