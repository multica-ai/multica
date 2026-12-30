import { useCallback, useState } from "react";
import { Alert, Pressable, TextInput, View } from "react-native";
import { Ionicons } from "@expo/vector-icons";
import { useQuery } from "@tanstack/react-query";
import type {
  AgentQuestion,
  AgentQuestionAnswerItem,
  AgentQuestionItem,
  Attachment,
  TimelineEntry,
} from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { Text } from "@/components/ui/text";
import { Markdown } from "@/lib/markdown";
import { ApiError } from "@/data/api";
import { useAnswerCommentQuestion } from "@/data/mutations/issues";
import { issueTimelineOptions } from "@/data/queries/issues";
import { useActorLookup } from "@/data/use-actor-name";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { continuousCorners } from "@/lib/radius";
import { useT } from "@/lib/i18n";

export const QUESTION_OTHER_ID = "__other__";

export interface QuestionDraft {
  selected: string[];
  other: string;
}

/** The structured question a comment carries, or null for plain/deleted rows. */
export function commentQuestion(entry: TimelineEntry): AgentQuestion | null {
  if (isDeletedComment(entry)) return null;
  return entry.question?.questions?.length ? entry.question : null;
}

/** True when the user has picked at least one valid choice (non-empty "Other"). */
export function isQuestionDraftComplete(draft: QuestionDraft | undefined): boolean {
  if (!draft || draft.selected.length === 0) return false;
  return !draft.selected.includes(QUESTION_OTHER_ID) || draft.other.trim() !== "";
}

/** Convert a question's local selection draft into the API answer payload. */
export function toQuestionAnswerItem(
  question: AgentQuestionItem,
  draft: QuestionDraft,
): AgentQuestionAnswerItem {
  const other = draft.selected.includes(QUESTION_OTHER_ID) ? draft.other.trim() : "";
  return {
    question_id: question.id,
    option_ids: draft.selected.filter((id) => id !== QUESTION_OTHER_ID),
    ...(other ? { other } : {}),
  };
}

/** Omit skipped questions. An unfinished written choice must never be lost. */
export function buildQuestionAnswer(
  questions: AgentQuestionItem[],
  drafts: Record<string, QuestionDraft>,
  note: string,
) {
  const answers: AgentQuestionAnswerItem[] = [];
  for (const question of questions) {
    const draft = drafts[question.id];
    if (!draft?.selected.length) continue;
    if (!isQuestionDraftComplete(draft)) return null;
    answers.push(toQuestionAnswerItem(question, draft));
  }
  const trimmed = note.trim();
  if (!answers.length && !trimmed) return null;
  return { answers, ...(trimmed ? { note: trimmed } : {}) };
}

/** Human-readable chosen labels in option order, followed by any written answer. */
export function questionAnswerLabels(
  question: AgentQuestionItem,
  answer: AgentQuestionAnswerItem | undefined,
): string[] {
  if (!answer) return [];
  const labels = question.options
    .filter((option) => answer.option_ids.includes(option.id))
    .map((option) => option.label);
  if (answer.other) labels.push(answer.other);
  return labels;
}

/** Map API failure status/body to localized user-facing error copy. */
export function resolveQuestionAnswerError(
  err: unknown,
  agentName: string,
  t: (key: string, params?: Record<string, unknown>) => string,
): string {
  if (err instanceof ApiError) {
    if (err.status === 403) return t("question.not_allowed", { name: agentName });
    if (err.status === 409) {
      const answeredFirst =
        typeof err.body === "object" && err.body !== null && "question" in err.body;
      if (answeredFirst && (err.body as { question?: TimelineEntry }).question?.question_dismissed) {
        return t("question.dismissed");
      }
      return answeredFirst
        ? t("question.already_answered")
        : t("question.agent_unavailable", { name: agentName });
    }
  }
  return t("question.submit_failed");
}

function useTimelineEntry(
  issueId: string,
  entryId: string | null | undefined,
): TimelineEntry | undefined {
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { data } = useQuery({
    ...issueTimelineOptions(wsId, issueId),
    enabled: Boolean(wsId && issueId && entryId),
    select: (entries) => (entryId ? entries.find((e) => e.id === entryId) : undefined),
  });
  return data;
}

/**
 * Renders the body of an agent question comment: optional lead-in text, then
 * either the interactive option card (unanswered) or a collapsible answered
 * summary.
 */
export function AgentQuestionBody({
  issueId,
  entry,
  question,
  attachments,
  selectable,
}: {
  issueId: string;
  entry: TimelineEntry;
  question: AgentQuestion;
  attachments?: Attachment[];
  selectable?: boolean;
}) {
  return (
    <View className="gap-2">
      {question.text ? (
        <Markdown
          content={question.text}
          attachments={attachments}
          selectable={selectable}
        />
      ) : null}
      {entry.question_dismissed || entry.question_answered_at ? (
        <AnsweredQuestionSummary key={entry.id} issueId={issueId} entry={entry} question={question} />
      ) : (
        <InteractiveQuestionCard key={entry.id} issueId={issueId} entry={entry} question={question} />
      )}
    </View>
  );
}

function InteractiveQuestionCard({
  issueId,
  entry,
  question,
}: {
  issueId: string;
  entry: TimelineEntry;
  question: AgentQuestion;
}) {
  const { t } = useT("issues");
  const { getName } = useActorLookup();
  const { colorScheme } = useColorScheme();
  const palette = THEME[colorScheme];
  const answer = useAnswerCommentQuestion(issueId);

  const [note, setNote] = useState("");
  const [step, setStep] = useState(0);
  const [drafts, setDrafts] = useState<Record<string, QuestionDraft>>({});

  const agentName =
    entry.actor_name ||
    getName(entry.actor_type as "member" | "agent" | null | undefined, entry.actor_id);

  const questions = question.questions;
  const clampedStep = Math.min(step, questions.length - 1);
  const current = questions[clampedStep]!;
  const draft = drafts[current.id];
  const multi = questions.length > 1;
  const isLast = clampedStep >= questions.length - 1;
  const payload = buildQuestionAnswer(questions, drafts, note);

  const toggleOption = useCallback(
    (optionId: string) => {
      if (answer.isPending) return;
      setDrafts((prev) => {
        const cur = prev[current.id] ?? { selected: [], other: "" };
        const selected =
          current.type === "multiple"
            ? cur.selected.includes(optionId)
              ? cur.selected.filter((x) => x !== optionId)
              : [...cur.selected, optionId]
            : cur.selected.includes(optionId) ? [] : [optionId];
        return { ...prev, [current.id]: { ...cur, selected } };
      });
    },
    [answer.isPending, current.id, current.type],
  );

  const updateOtherText = useCallback(
    (text: string) => {
      setDrafts((prev) => {
        const cur = prev[current.id] ?? { selected: [QUESTION_OTHER_ID], other: "" };
        const selected = cur.selected.includes(QUESTION_OTHER_ID)
          ? cur.selected
          : current.type === "multiple"
            ? [...cur.selected, QUESTION_OTHER_ID]
            : [QUESTION_OTHER_ID];
        return { ...prev, [current.id]: { selected, other: text } };
      });
    },
    [current.id, current.type],
  );

  const submitAnswers = () => {
    if (!payload || answer.isPending) return;
    void answer.mutateAsync({ commentId: entry.id, ...payload }).then(
      (result) => {
        if (result?.agent_started === false) {
          Alert.alert(t("question.answered"), t("question.saved_not_started", { name: agentName }));
        }
      },
      (err: unknown) => {
        Alert.alert(t("question.submit"), resolveQuestionAnswerError(err, agentName, t));
      },
    );
  };

  return (
    <View
      testID="mobile-agent-question-card"
      className="rounded-xl border border-border bg-background overflow-hidden"
      style={continuousCorners}
    >
      {multi ? (
        <View className="flex-row items-center justify-between gap-2 border-b border-border px-3 py-2 bg-surface-1">
          <View className="flex-row items-center gap-1.5 flex-wrap flex-1">
            {questions.map((q, idx) => {
              const done = isQuestionDraftComplete(drafts[q.id]);
              const active = idx === clampedStep;
              return (
                <Pressable
                  key={q.id}
                  disabled={answer.isPending}
                  onPress={() => setStep(idx)}
                  className={cn(
                    "flex-row items-center gap-1 rounded-md px-2 py-1",
                    active ? "bg-background border border-border" : "opacity-70",
                  )}
                  accessibilityRole="button"
                >
                  {done ? (
                    <Ionicons name={entry.question_dismissed ? "close-circle-outline" : "checkmark-circle"} size={13} color={palette.primary} />
                  ) : (
                    <Text className="text-xs text-muted-foreground">{idx + 1}</Text>
                  )}
                  <Text
                    className={cn(
                      "text-xs max-w-[120px]",
                      active ? "font-medium text-foreground" : "text-muted-foreground",
                    )}
                    numberOfLines={1}
                  >
                    {q.title}
                  </Text>
                </Pressable>
              );
            })}
          </View>
          <Text className="text-xs text-muted-foreground">
            {clampedStep + 1} / {questions.length}
          </Text>
        </View>
      ) : null}

      <View className="p-3 gap-2">
        <View className="gap-0.5">
          <Text className="text-sm font-semibold text-foreground">{current.title}</Text>
          {current.description || current.type === "multiple" ? (
            <Text className="text-xs text-muted-foreground">
              {current.description ?? ""}
              {current.type === "multiple"
                ? `${current.description ? " " : ""}${t("question.multiple_hint")}`
                : ""}
            </Text>
          ) : null}
        </View>

        <View className="gap-1.5">
          {current.options.map((option) => {
            const selected = draft?.selected.includes(option.id) ?? false;
            return (
              <OptionButton
                key={option.id}
                kind={current.type}
                label={option.label}
                description={option.description}
                recommended={option.recommended}
                selected={selected}
                disabled={answer.isPending}
                onPress={() => toggleOption(option.id)}
              />
            );
          })}
          {current.allow_other ? (
            <View className="gap-1.5">
              <OptionButton
                kind={current.type}
                label={t("question.other")}
                selected={draft?.selected.includes(QUESTION_OTHER_ID) ?? false}
                disabled={answer.isPending}
                onPress={() => toggleOption(QUESTION_OTHER_ID)}
              />
              {draft?.selected.includes(QUESTION_OTHER_ID) ? (
                <TextInput
                  testID="mobile-question-other-input"
                  value={draft.other}
                  onChangeText={updateOtherText}
                  editable={!answer.isPending}
                  placeholder={t("question.other_placeholder")}
                  placeholderTextColor={palette.mutedForeground}
                  multiline
                  className="ml-6 rounded-lg border border-border bg-surface-1 px-3 py-2 text-sm text-foreground"
                />
              ) : null}
            </View>
          ) : null}
        </View>
      </View>

      <View className="gap-2 border-t border-border px-3 py-2.5 bg-surface-1">
        <TextInput
          testID="mobile-question-note"
          value={note}
          onChangeText={setNote}
          editable={!answer.isPending}
          accessibilityLabel={t("question.note")}
          placeholder={t("question.note")}
          placeholderTextColor={palette.mutedForeground}
          multiline
          className="rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground"
        />
        <Text className="text-xs text-muted-foreground">
          {t("question.continues", { name: agentName })}
        </Text>
        <View className="flex-row flex-wrap items-center gap-2">
          {multi && clampedStep > 0 ? (
            <Pressable
              testID="mobile-question-prev"
              onPress={() => setStep((s) => Math.max(0, s - 1))}
              disabled={answer.isPending}
              className="rounded-lg border border-border bg-background px-3 py-1.5 active:opacity-70"
              accessibilityRole="button"
            >
              <Text className="text-xs font-medium text-foreground">
                {t("question.previous")}
              </Text>
            </Pressable>
          ) : null}
          {!isLast ? (
            <Pressable
              testID="mobile-question-next"
              onPress={() => setStep(clampedStep + 1)}
              disabled={answer.isPending}
              accessibilityRole="button"
              className="rounded-lg border border-border bg-background px-3 py-1.5 active:opacity-70"
            >
              <Text className="text-xs font-medium text-foreground">{t("question.next")}</Text>
            </Pressable>
          ) : null}
          <Pressable
            testID="mobile-question-submit"
            onPress={submitAnswers}
            disabled={answer.isPending || !payload}
            className={cn(
              "rounded-lg px-3.5 py-1.5",
              answer.isPending || !payload
                ? "bg-muted opacity-50"
                : "bg-primary active:opacity-80",
            )}
            accessibilityRole="button"
          >
            <Text
              className={cn(
                "text-xs font-semibold",
                answer.isPending || !payload
                  ? "text-muted-foreground"
                  : "text-primary-foreground",
              )}
            >
              {answer.isPending
                ? t("question.submitting")
                : t("question.submit")}
            </Text>
          </Pressable>
        </View>
      </View>
    </View>
  );
}

function OptionButton({
  kind,
  label,
  description,
  recommended,
  selected,
  disabled,
  onPress,
}: {
  kind: "single" | "multiple";
  label: string;
  description?: string;
  recommended?: boolean;
  selected: boolean;
  disabled: boolean;
  onPress: () => void;
}) {
  const { t } = useT("issues");
  const { colorScheme } = useColorScheme();
  const palette = THEME[colorScheme];
  const iconName =
    kind === "multiple"
      ? selected
        ? "checkbox"
        : "square-outline"
      : selected
        ? "radio-button-on"
        : "radio-button-off";

  return (
    <Pressable
      onPress={onPress}
      disabled={disabled}
      accessibilityRole={kind === "single" ? "radio" : "checkbox"}
      accessibilityState={{ selected, checked: selected, disabled }}
      className={cn(
        "flex-row items-start gap-2.5 rounded-lg border px-3 py-2.5 active:opacity-80",
        selected ? "border-primary bg-primary/10" : "border-border bg-surface-1",
        disabled && "opacity-60",
      )}
    >
      <Ionicons
        name={iconName}
        size={18}
        color={selected ? palette.primary : palette.mutedForeground}
        style={{ marginTop: 1 }}
      />
      <View className="flex-1 gap-0.5">
        <View className="flex-row items-center gap-1.5 flex-wrap">
          <Text className="text-sm font-medium text-foreground">{label}</Text>
          {recommended ? (
            <View className="rounded-sm bg-primary/15 px-1.5 py-0.5">
              <Text className="text-[11px] font-medium text-primary">
                {t("question.recommended")}
              </Text>
            </View>
          ) : null}
        </View>
        {description ? (
          <Text className="text-xs text-muted-foreground">{description}</Text>
        ) : null}
      </View>
    </Pressable>
  );
}

function AnsweredQuestionSummary({
  issueId,
  entry,
  question,
}: {
  issueId: string;
  entry: TimelineEntry;
  question: AgentQuestion;
}) {
  const { t } = useT("issues");
  const { getName } = useActorLookup();
  const { colorScheme } = useColorScheme();
  const palette = THEME[colorScheme];
  const [open, setOpen] = useState(false);

  const answerEntry = useTimelineEntry(issueId, entry.question_answer_comment_id);
  const saved = answerEntry && !isDeletedComment(answerEntry) ? answerEntry.question_answer : null;
  const answers = saved?.answers;
  const answeredBy = answerEntry
    ? answerEntry.actor_name ||
      getName(
        answerEntry.actor_type as "member" | "agent" | null | undefined,
        answerEntry.actor_id,
      )
    : null;

  return (
    <View
      testID="mobile-agent-question-answered"
      className="rounded-xl border border-border bg-background overflow-hidden"
      style={continuousCorners}
    >
      <Pressable
        onPress={() => setOpen((prev) => !prev)}
        className="flex-row items-center gap-2 px-3 py-2.5 active:opacity-70"
        accessibilityRole="button"
        accessibilityState={{ expanded: open }}
      >
        <Ionicons name={entry.question_dismissed ? "close-circle-outline" : "checkmark-circle"} size={16} color={palette.primary} />
        <Text className="flex-1 text-xs text-muted-foreground" numberOfLines={1}>
          {entry.question_dismissed ? t("question.dismissed") : answeredBy
            ? t("question.answered_by", { name: answeredBy })
            : t("question.answered")}
          {" · "}
          {question.questions.map((q) => q.title).join(" · ")}
        </Text>
        <Ionicons
          name={open ? "chevron-down" : "chevron-forward"}
          size={14}
          color={palette.mutedForeground}
        />
      </Pressable>
      {open ? (
        <View className="border-t border-border px-3 py-2 gap-1.5">
          {question.questions.map((q) => {
            const labels = questionAnswerLabels(
              q,
              answers?.find((a) => a.question_id === q.id),
            );
            return (
              <View key={q.id} className="gap-0.5">
                <Text className="text-xs text-muted-foreground">{q.title}</Text>
                <Text className="text-xs font-medium text-foreground">
                  {entry.question_dismissed
                    ? q.options.map((o) => o.label).join(t("question.list_separator"))
                    : labels.join(t("question.list_separator")) || "—"}
                </Text>
              </View>
            );
          })}
          {saved?.note ? <Text className="text-sm">{saved.note}</Text> : null}
        </View>
      ) : null}
    </View>
  );
}

/**
 * Renders the member's answer comment in structured form when its parent
 * question exists in the timeline cache, falling back to Markdown otherwise.
 */
export function AgentQuestionAnswerBody({
  issueId,
  entry,
  attachments,
  selectable,
}: {
  issueId: string;
  entry: TimelineEntry;
  attachments?: Attachment[];
  selectable?: boolean;
}) {
  const { t } = useT("issues");
  const { getName } = useActorLookup();
  const { colorScheme } = useColorScheme();
  const palette = THEME[colorScheme];
  const questionEntry = useTimelineEntry(issueId, entry.question_answer?.question_comment_id);
  const question = questionEntry ? commentQuestion(questionEntry) : null;

  if (!questionEntry || !question || !entry.question_answer || entry.question_answer.annotations?.length) {
    return entry.content ? (
      <Markdown
        content={entry.content}
        attachments={attachments}
        selectable={selectable}
      />
    ) : null;
  }

  const asker =
    questionEntry.actor_name ||
    getName(
      questionEntry.actor_type as "member" | "agent" | null | undefined,
      questionEntry.actor_id,
    );
  const answers = entry.question_answer.answers;

  return (
    <View testID="mobile-agent-question-answer" className="gap-1">
      <View className="flex-row items-center gap-1.5">
        <Ionicons name="return-up-back" size={13} color={palette.mutedForeground} />
        <Text className="text-xs text-muted-foreground">
          {t("question.answered_question_of", { name: asker })}
        </Text>
      </View>
      <View className="gap-1">
        {question.questions.map((q) => {
          const labels = questionAnswerLabels(
            q,
            answers.find((a) => a.question_id === q.id),
          );
          return (
            <Text key={q.id} className="text-sm text-foreground">
              {question.questions.length > 1 ? (
                <Text className="text-muted-foreground">{q.title} · </Text>
              ) : null}
              {labels.join(t("question.list_separator")) || "—"}
            </Text>
          );
        })}
        {entry.question_answer.note ? <Text className="text-sm">{entry.question_answer.note}</Text> : null}
      </View>
    </View>
  );
}
