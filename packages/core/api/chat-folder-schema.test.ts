import { expect, it } from "vitest";
import { ChatFolderListSchema, ChatFolderSchema, ChatSessionSchema, EMPTY_CHAT_SESSION } from "./schemas";

it("preserves valid folders when a list includes malformed entries", () => {
  const folder = { id: "folder-1", name: "Research" };
  expect(ChatFolderListSchema.parse([folder, { name: "Missing ID" }, null])).toEqual([folder]);
  expect(ChatFolderSchema.safeParse({ id: "folder-2", name: 42 }).success).toBe(false);
});

it("keeps sessions readable when older or malformed responses lack a usable folder ID", () => {
  expect(ChatSessionSchema.parse(EMPTY_CHAT_SESSION).folder_id).toBeUndefined();
  expect(ChatSessionSchema.parse({ ...EMPTY_CHAT_SESSION, folder_id: 42 }).folder_id).toBeUndefined();
  expect(ChatSessionSchema.parse({ ...EMPTY_CHAT_SESSION, folder_id: "folder-1" }).folder_id).toBe("folder-1");
});
