import { z } from "zod";
import { normalizeIssueStatusCategory } from "../issues/config/status";
import type { GetIssueSummariesResponse } from "../types";

export const IssueSummarySchema = z
  .object({
    id: z.string(),
    workspace_id: z.string(),
    number: z.number(),
    identifier: z.string(),
    title: z.string(),
    status: z.string(),
    status_category: z
      .string()
      .transform((value) => normalizeIssueStatusCategory(value) ?? value)
      .optional(),
    status_name: z.string().catch("").optional(),
    priority: z.string(),
    assignee_type: z.string().nullable().default(null),
    assignee_id: z.string().nullable().default(null),
    project_id: z.string().nullable().default(null),
    revision: z.number().optional().catch(undefined),
  })
  .loose();

export const GetIssueSummariesResponseSchema = z
  .object({
    summaries: z.array(IssueSummarySchema),
  })
  .loose();

export const EMPTY_ISSUE_SUMMARIES_RESPONSE: GetIssueSummariesResponse = {
  summaries: [],
};
