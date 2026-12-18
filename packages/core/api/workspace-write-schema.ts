// Response validation for the workspace squad
// handoff limits endpoint.
import { z } from "zod";

/** The fields the UI reads from a workspace write response. */
export const WorkspaceWriteResponseSchema = z
  .object({
    id: z.string(),
    settings: z.record(z.string(), z.unknown()),
    updated_at: z.string(),
  })
  .passthrough();
