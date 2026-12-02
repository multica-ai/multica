/**
 * Side-effect module that imports every module-level draft store so their
 * `registerDraftCleanup` calls have run before any cleanup path executes.
 *
 * Self-registration (see cleanup-registry) only knows about stores that have
 * been imported. A cleanup caller that imports only its own module would
 * otherwise see an empty registry and skip persisted draft keys whose store
 * happened not to be loaded yet — a narrower version of the very leak this
 * system exists to fix. Importing this module from `storage-cleanup` guarantees
 * the registry is complete wherever cleanup runs.
 *
 * Chat is intentionally absent: its keys are registered inside `createChatStore`
 * (the store is instance-scoped, created by the chat provider), so its keys
 * only exist once that instance does, and registration is tied to the same
 * lifecycle. There is nothing to import here that would register them earlier.
 */
import "../issues/stores/draft-store";
import "../issues/stores/quick-create-store";
import "../issues/stores/comment-draft-store";
import "../projects/draft-store";
import "../feedback/draft-store";
import "../agents/manual-draft-store";
import { registerDraftCleanup } from "./cleanup-registry";

// Old knowledge-base drafts remain private and must still be cleared on logout.
registerDraftCleanup({
  storageKey: "doc-drafts",
  workspaceScoped: true,
  resetInMemory: () => {},
});

// Retired: drafts for a running turn now live in the thread's reply draft.
// Keep clearing the old persisted key so text written before the move never
// outlives logout or workspace removal.
registerDraftCleanup({
  storageKey: "multica_task_supplement_drafts",
  workspaceScoped: true,
  resetInMemory: () => {},
});
