import { z } from "zod";
import type {
  Intent,
  IntentCard,
  IntentCounts,
  IntentDetail,
  IntentStuckSignals,
  IntentWarTable,
  IssueIntentAssignment,
  ListIntentsResponse,
} from "../types/intent";

// Intents and the war table. Lenient by design: enums stay plain strings so a
// newer server's value still parses, every optional field has a default, and
// a malformed entry in a list is dropped instead of failing the whole board.

const nullableString = z.string().nullable().optional().default(null).catch(null);
const count = z.number().optional().default(0).catch(0);

/** An array that keeps the entries `item` accepts and drops the rest. */
function lenientArray<T extends z.ZodType>(item: T) {
  return z
    .array(z.unknown())
    .optional()
    .default([])
    .catch([])
    .transform((entries) =>
      entries.flatMap((entry) => {
        const parsed = item.safeParse(entry);
        return parsed.success ? [parsed.data as z.output<T>] : [];
      }),
    );
}

export const IntentSchema = z
  .object({
    id: z.string(),
    workspace_id: z.string().optional().default(""),
    title: z.string(),
    measure: z.string().optional().default("").catch(""),
    status: z.string().optional().default("on_track").catch("on_track"),
    status_changed_at: z.string().optional().default("").catch(""),
    owner_id: nullableString,
    target_date: nullableString,
    parent_intent_id: nullableString,
    position: count,
    created_by_type: z.string().optional().default("").catch(""),
    created_by_id: z.string().optional().default("").catch(""),
    created_at: z.string().optional().default("").catch(""),
    updated_at: z.string().optional().default("").catch(""),
  })
  .loose();

export const EMPTY_INTENT: Intent = {
  id: "",
  workspace_id: "",
  title: "",
  measure: "",
  status: "on_track",
  status_changed_at: "",
  owner_id: null,
  target_date: null,
  parent_intent_id: null,
  position: 0,
  created_by_type: "",
  created_by_id: "",
  created_at: "",
  updated_at: "",
};

export const ListIntentsResponseSchema = z
  .object({
    intents: lenientArray(IntentSchema),
    total: count,
  })
  .loose();

export const EMPTY_LIST_INTENTS_RESPONSE: ListIntentsResponse = { intents: [], total: 0 };

// Defaults stay untyped literals: a loose zod object's output carries an
// index signature that the named interfaces don't, so only a literal fits.
const EMPTY_COUNTS = {
  todo: 0,
  in_progress: 0,
  in_review: 0,
  blocked: 0,
  done_7d: 0,
  open: 0,
} satisfies IntentCounts;

const EMPTY_STUCK = { blocked: 0, stalled_runs: 0, stale_reviews: 0 } satisfies IntentStuckSignals;

const CountsSchema = z
  .object({
    todo: count,
    in_progress: count,
    in_review: count,
    blocked: count,
    done_7d: count,
    open: count,
  })
  .loose();

const ActiveRunSchema = z
  .object({
    task_id: z.string(),
    agent_id: z.string(),
    issue_id: z.string().optional().default(""),
    issue_identifier: z.string().optional().default(""),
    issue_title: z.string().optional().default(""),
    status: z.string().optional().default("running"),
    started_at: nullableString,
    last_progress_at: nullableString,
    stalled: z.boolean().optional().default(false).catch(false),
  })
  .loose();

const MovementSchema = z
  .object({
    kind: z.string(),
    at: z.string(),
    issue_id: z.string().optional().default(""),
    issue_identifier: z.string().optional().default(""),
    issue_title: z.string().optional().default(""),
    actor_type: nullableString,
    actor_id: nullableString,
    summary: z.string().optional().default("").catch(""),
  })
  .loose();

const WaitingSchema = z
  .object({
    issue_id: z.string(),
    issue_identifier: z.string().optional().default(""),
    issue_title: z.string().optional().default(""),
    kind: z.string().optional().default("review"),
    assignee_type: nullableString,
    assignee_id: nullableString,
    since: z.string().optional().default("").catch(""),
    for_viewer: z.boolean().optional().default(false).catch(false),
  })
  .loose();

export const IntentCardSchema = z
  .object({
    intent: IntentSchema.nullable().optional().default(null).catch(null),
    counts: CountsSchema.optional().default(EMPTY_COUNTS).catch(EMPTY_COUNTS),
    active_runs: lenientArray(ActiveRunSchema),
    last_movement: MovementSchema.nullable().optional().default(null).catch(null),
    waiting: lenientArray(WaitingSchema),
    stuck: z
      .object({ blocked: count, stalled_runs: count, stale_reviews: count })
      .loose()
      .optional()
      .default(EMPTY_STUCK)
      .catch(EMPTY_STUCK),
    tokens_7d: z.number().nullable().optional().default(null).catch(null),
    children: lenientArray(z.string()),
  })
  .loose();

const EMPTY_CARD_VALUE = {
  intent: null,
  counts: EMPTY_COUNTS,
  active_runs: [],
  last_movement: null,
  waiting: [],
  stuck: EMPTY_STUCK,
  tokens_7d: null,
  children: [],
};

export const EMPTY_INTENT_CARD: IntentCard = EMPTY_CARD_VALUE;

export const IntentWarTableSchema = z
  .object({
    generated_at: z.string().optional().default("").catch(""),
    viewer_id: z.string().optional().default("").catch(""),
    intents: lenientArray(IntentCardSchema),
    unassigned: IntentCardSchema.optional().default(EMPTY_CARD_VALUE).catch(EMPTY_CARD_VALUE),
  })
  .loose();

export const EMPTY_INTENT_WAR_TABLE: IntentWarTable = {
  generated_at: "",
  viewer_id: "",
  intents: [],
  unassigned: EMPTY_INTENT_CARD,
};

const DetailIssueSchema = z
  .object({
    id: z.string(),
    identifier: z.string().optional().default(""),
    title: z.string().optional().default(""),
    status: z.string().optional().default(""),
    status_category: z.string().optional().default("").catch(""),
    bucket: z.string().optional().default("todo").catch("todo"),
    assignee_type: nullableString,
    assignee_id: nullableString,
    priority: z.string().optional().default("none").catch("none"),
    updated_at: z.string().optional().default("").catch(""),
    parent_issue_id: nullableString,
    explicit: z.boolean().optional().default(false).catch(false),
  })
  .loose();

const TimelineEntrySchema = z
  .object({
    kind: z.string(),
    at: z.string(),
    issue_id: nullableString,
    issue_identifier: nullableString,
    issue_title: nullableString,
    actor_type: nullableString,
    actor_id: nullableString,
    summary: z.string().optional().default("").catch(""),
    from_status: nullableString,
    to_status: nullableString,
  })
  .loose();

const DecisionSchema = z
  .object({
    issue_id: z.string(),
    issue_identifier: z.string().optional().default(""),
    issue_title: z.string().optional().default(""),
    comment_id: z.string().optional().default(""),
    at: z.string().optional().default("").catch(""),
    author_type: nullableString,
    author_id: nullableString,
    excerpt: z.string().optional().default("").catch(""),
    open: z.boolean().optional().default(false).catch(false),
  })
  .loose();

export const IntentDetailSchema = z
  .object({
    intent: IntentSchema.nullable().optional().default(null).catch(null),
    card: IntentCardSchema.optional().default(EMPTY_CARD_VALUE).catch(EMPTY_CARD_VALUE),
    issues: lenientArray(DetailIssueSchema),
    timeline: lenientArray(TimelineEntrySchema),
    decisions: lenientArray(DecisionSchema),
  })
  .loose();

export const EMPTY_INTENT_DETAIL: IntentDetail = {
  intent: null,
  card: EMPTY_INTENT_CARD,
  issues: [],
  timeline: [],
  decisions: [],
};

export const IssueIntentAssignmentSchema = z
  .object({
    intent_id: nullableString,
    explicit: z.boolean().optional().default(false).catch(false),
    inherited_from_issue_id: nullableString,
  })
  .loose();

export const EMPTY_ISSUE_INTENT_ASSIGNMENT: IssueIntentAssignment = {
  intent_id: null,
  explicit: false,
  inherited_from_issue_id: null,
};
