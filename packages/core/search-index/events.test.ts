// @vitest-environment node
import { describe, expect, it } from "vitest";
import { eventLeavesCopyCurrent } from "./events";

describe("eventLeavesCopyCurrent", () => {
  it("marks the copy behind for events that write issues or projects", () => {
    for (const type of [
      "issue:updated",
      "issue_labels:changed",
      "issue_reaction:added",
      "issue_attachments:changed",
      "comment:created",
      "project:deleted",
      "squad:deleted",
      "member:removed",
      "label:deleted",
      "workspace:updated",
      "some_future:event",
    ]) {
      expect(eventLeavesCopyCurrent(type), type).toBe(false);
    }
  });

  it("leaves the copy current for streams that never write issues", () => {
    for (const type of ["task:message", "task:progress", "chat:message", "daemon:heartbeat", "inbox:new", "agent:status"]) {
      expect(eventLeavesCopyCurrent(type), type).toBe(true);
    }
  });
});
