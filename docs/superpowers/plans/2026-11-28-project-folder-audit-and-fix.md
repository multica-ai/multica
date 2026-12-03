# Project Folder Audit and Fix Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make project creation, local-directory binding, project-folder filing, and project reordering behave consistently and verify each path in the real web and desktop surfaces.

**Architecture:** Keep cloud project folders (`packages/ee/project-folders`) separate from desktop-only local-directory resources (`packages/views/platform` and `apps/desktop` IPC). Persist project/folder ordering through the existing sidebar preference document, and make drag/drop use one explicit data contract per surface.

**Tech Stack:** React, TanStack Query, dnd-kit, Electron IPC, Vitest, Playwright/ego-browser, GHCR self-host deployment.

## Global Constraints

- Do not modify PostgreSQL data, attachment storage, or the bridge stack.
- Do not use `docker compose down -v`.
- Do not change Attachment ID, draft restore, or file-storage behavior.
- Production uses paired versioned GHCR backend/web images from `/opt/multica`.
- Verify active tasks are zero immediately before backend/frontend recreation.

### Task 1: Audit current behavior and contracts

**Files:**
- Inspect `packages/views/modals/create-project.tsx`
- Inspect `packages/views/chat/components/chat-thread-list.tsx`
- Inspect `packages/ee/project-folders/components.tsx`
- Inspect `packages/views/layout/panels/work-tree.tsx`
- Inspect `apps/desktop/src/main/local-directory.ts`

- [x] Reproduce each requested action in the browser/desktop-capable path and classify it as implemented, partially implemented, or missing.
- [x] Confirm whether project ordering is server-persisted and whether chat and Work sidebar use the same order.
- [x] Confirm whether local-directory creation has a safe parent-directory and name flow; if not, add it in Task 2.

### Task 2: Implement missing local-directory creation

**Files:**
- Modify `apps/desktop/src/main/local-directory.ts`
- Modify `apps/desktop/src/preload/index.ts`
- Modify `apps/desktop/src/preload/index.d.ts`
- Modify `packages/views/platform/local-directory.ts`
- Modify `packages/views/modals/create-project.tsx`
- Test the IPC and modal payload.

- [x] Add a desktop-only create-directory operation that validates the selected parent and creates exactly one child directory using the project title.
- [x] Keep web behavior explicit: web cannot create a local path because it has no local filesystem authority.
- [x] Create/validate the directory before submitting the project resource, and surface a failure without creating a cloud project when local creation fails.

### Task 3: Fix folder and project drag/drop

**Files:**
- Modify `packages/ee/project-folders/components.tsx` or its data/state modules if filing is the failing layer.
- Modify `packages/views/layout/panels/work-tree.tsx` for folder/project cross-container drops.
- Modify `packages/views/chat/components/chat-thread-list.tsx` for chat filing and project order.
- Add focused regression tests beside each affected component.

- [x] Make project-to-folder and folder-to-project drops visibly targetable and persist the filing mutation.
- [x] Make project reorder use a stable explicit drag handle/target and save the complete order after the drop.
- [x] Ensure chat project groups consume the same persisted project order and do not silently no-op while preferences are loading.
- [x] Ensure dragging a chat into/out of a project remains separate from project reordering.

### Task 4: Verify and publish

- [x] Run focused views/EE tests and typecheck.
- [ ] Run the release workflow and wait for paired backend/web images.
- [ ] Run production read-only preflight, verify active tasks are zero, pull only backend/frontend, and recreate only those services.
- [ ] Verify `/health`, `/healthz`, image revision, PostgreSQL health, protected volumes, and the real UI actions.
