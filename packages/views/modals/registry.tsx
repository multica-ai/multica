"use client";

import { useState, type ReactNode } from "react";
import { useModalStore } from "@multica/core/modals";
import { CreateIssueDialog } from "./create-issue-dialog";
import { CreateProjectModal } from "./create-project";
import { CreateSquadModal } from "./create-squad";
import { ExportSquadModal } from "./export-squad";
import { ImportSquadModal } from "./import-squad";
import { FeedbackModal } from "./feedback";
import { KeyboardShortcutsModal } from "./keyboard-shortcuts";
import { SetParentIssueModal } from "./set-parent-issue";
import { MarkDuplicateIssueModal } from "./mark-duplicate-issue";
import { AddChildIssueModal } from "./add-child-issue";
import { AddBlockerIssueModal } from "./add-blocker-issue";
import { AddProjectIssueModal } from "./add-project-issue";
import { RenameIssueModal } from "./rename-issue";
import { RenameProjectModal } from "./rename-project";
import { getProjectFoldersExtension, getSecretScanningExtension } from "../extensions";
import { DeleteIssueConfirmModal } from "./delete-issue-confirm";
import { RunConfirmModal } from "./run-confirm";
import { InboxSnoozeDialog } from "../inbox/components/inbox-snooze-dialog";
import { WorkflowHandoffModal } from "./workflow-handoff";
import { HeldRunsModal, SecondFactorPromptHost } from "../run-verification";
import { ThemeStoreModal } from "../settings/components/themes-dialog";

type ActiveModalName = NonNullable<ReturnType<typeof useModalStore.getState>["modal"]>;

type RetainedModal = {
  modal: ActiveModalName;
  data: Record<string, unknown> | null;
  sessionKey: number;
  closing: boolean;
};

export function ModalRegistry() {
  const modal = useModalStore((s) => s.modal);
  const data = useModalStore((s) => s.data);
  const close = useModalStore((s) => s.close);
  const [retained, setRetained] = useState<RetainedModal | null>(null);

  if (modal !== null) {
    if (
      retained === null ||
      retained.closing ||
      retained.modal !== modal ||
      retained.data !== data
    ) {
      setRetained({
        modal,
        data,
        sessionKey: (retained?.sessionKey ?? 0) + 1,
        closing: false,
      });
    }
  } else if (retained !== null && !retained.closing) {
    setRetained({ ...retained, closing: true });
  }

  const snapshot: RetainedModal | null =
    modal !== null
      ? retained !== null &&
        !retained.closing &&
        retained.modal === modal &&
        retained.data === data
        ? retained
        : {
            modal,
            data,
            sessionKey: (retained?.sessionKey ?? 0) + 1,
            closing: false,
          }
      : retained;

  const isOpen = modal !== null;

  let activeModal: ReactNode = null;
  if (snapshot !== null) {
    const { modal: currentModal, data: currentData, sessionKey } = snapshot;
    const handleOpenChangeComplete = (nextOpen: boolean) => {
      if (!nextOpen) {
        setRetained((prev) =>
          prev !== null && prev.sessionKey === sessionKey && prev.closing
            ? null
            : prev,
        );
      }
    };

    switch (currentModal) {
      // Both modal names route to the unified CreateIssueDialog (the legacy
      // `quick-create-issue` alias stays supported so older callers/recovery
      // payloads normalize seamlessly without losing seed fields).
      case "create-issue":
      case "quick-create-issue":
        activeModal = (
          <CreateIssueDialog
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "create-project":
        activeModal = (
          <CreateProjectModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "create-squad":
        activeModal = (
          <CreateSquadModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
          />
        );
        break;
      case "export-squad":
        activeModal = (
          <ExportSquadModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "import-squad":
        activeModal = (
          <ImportSquadModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "feedback":
        activeModal = (
          <FeedbackModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "keyboard-shortcuts":
        activeModal = (
          <KeyboardShortcutsModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
          />
        );
        break;
      case "held-runs":
        activeModal = (
          <HeldRunsModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "theme-store":
        activeModal = (
          <ThemeStoreModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
          />
        );
        break;
      case "issue-set-parent":
        activeModal = (
          <SetParentIssueModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "issue-mark-duplicate":
        activeModal = (
          <MarkDuplicateIssueModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "issue-add-child":
        activeModal = (
          <AddChildIssueModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "issue-add-blocker":
      case "issue-add-blocking":
        activeModal = (
          <AddBlockerIssueModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
            direction={currentModal === "issue-add-blocking" ? "blocking" : "blocked_by"}
          />
        );
        break;
      case "project-add-issue":
        activeModal = (
          <AddProjectIssueModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "project-rename":
        activeModal = (
          <RenameProjectModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "issue-rename":
        activeModal = (
          <RenameIssueModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "issue-delete-confirm":
        activeModal = (
          <DeleteIssueConfirmModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "issue-run-confirm":
        activeModal = (
          <RunConfirmModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
      case "inbox-snooze":
        activeModal = (
          <InboxSnoozeDialog
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            onSnooze={currentData?.onSnooze as (until: Date) => void}
          />
        );
        break;
      case "issue-workflow-handoff":
        activeModal = (
          <WorkflowHandoffModal
            key={sessionKey}
            open={isOpen}
            onClose={close}
            onOpenChangeComplete={handleOpenChangeComplete}
            data={currentData}
          />
        );
        break;
    }
  }

  const FoldersHost = getProjectFoldersExtension()?.Host;
  const SecretScanningHost = getSecretScanningExtension()?.Host;

  return (
    <>
      {activeModal}
      <SecondFactorPromptHost />
      {FoldersHost && <FoldersHost />}
      {SecretScanningHost && <SecretScanningHost />}
    </>
  );
}
