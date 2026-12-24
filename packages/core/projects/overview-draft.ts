import { createStore } from "zustand/vanilla";
import { api, ApiError } from "../api";
import { projectKeys } from "./queries";
import type { Project } from "../types";
import type { QueryClient } from "@tanstack/react-query";

type Draft = {
  text: string | null;
  acknowledged?: number;
  status: "idle" | "saving" | "conflict" | "error";
};

/**
 * Owned by the workbench, not the tab. A flush when leaving Overview and a
 * second edit on return share the same writer. Only unsaved text lives here.
 */
export function createOverviewDraft(qc: QueryClient, wsId: string, id: string) {
  const key = projectKeys.detail(wsId, id);
  const draft = createStore<Draft>(() => ({ text: null, status: "idle" }));
  let revision = 0;
  let saving = false;
  let previousBase: string | undefined;
  /** Text of a save that got no answer, so the server may have it. */
  let unanswered: string | undefined;

  function accept(updated: Project) {
    // A newer realtime revision may already be visible when a PUT resolves.
    qc.setQueryData<Project>(key, (current) => {
      if (!current) return updated;
      if ((current.description_revision ?? 0) > (updated.description_revision ?? 0)) return current;
      return {
        ...current,
        description: updated.description,
        description_revision: updated.description_revision,
      };
    });
    void qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
  }

  async function save() {
    if (saving) return;
    saving = true;
    draft.setState({ status: "saving" });
    try {
      // Coalesce later keystrokes, never race two writes against one revision.
      while (true) {
        const { text } = draft.getState();
        if (text === null) break;
        let saved = text;
        let updated: Project;
        try {
          updated = await api.updateProject(id, {
            description: text || null,
            expected_description_revision: revision,
          });
        } catch (err) {
          // Having that save makes the server refuse the next one, too.
          if (err instanceof TypeError) unanswered = text;
          if (unanswered === undefined) throw err;
          const latest = await api.getProject(id).catch(() => null);
          if (!latest || (latest.description ?? "").trim() !== unanswered.trim()) throw err;
          saved = unanswered;
          updated = latest;
        }
        unanswered = undefined;
        revision = updated.description_revision ?? revision;
        accept(updated);
        if (draft.getState().text === saved) {
          // Query observers are batched. Pin the acknowledged text until
          // the parent's props catch up, or the old text clamps the caret.
          draft.setState({ text: saved, status: "idle", acknowledged: revision });
          break;
        }
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        const latest = await api.getProject(id).catch(() => null);
        if (latest) {
          accept(latest);
          draft.setState({ status: "conflict" });
          return;
        }
      }
      // Never fall back to an unconditional write, even after a network error.
      draft.setState({ status: "error" });
    } finally {
      saving = false;
    }
  }

  function edit(text: string, base: string, project: Project) {
    const { status } = draft.getState();
    const current = qc.getQueryData<Project>(key) ?? project;
    draft.setState({ text });
    if (status === "conflict" || status === "error") return;
    if (saving) {
      previousBase = base;
      return;
    }
    // The editor can skip a remote update while typing. Its actual base,
    // rather than the last props rendered during the debounce, authorizes a save.
    const latest = (current.description ?? "").trim();
    if (text === latest) {
      draft.setState({ text: null, status: "idle" });
      return;
    }
    if (base !== latest && !(base === previousBase && revision === current.description_revision)) {
      draft.setState({ status: "conflict" });
      return;
    }
    previousBase = base;
    revision = current.description_revision ?? 0;
    void save();
  }

  return {
    draft,
    edit,
    discard: () => {
      previousBase = undefined;
      draft.setState({ text: null, status: "idle" });
    },
    retry(text: string, comparedRevision?: number) {
      if (comparedRevision !== undefined) revision = comparedRevision;
      // The editor can still be typing against the comparison draft when
      // Save flushes newer text. Only our acknowledged revision may reuse it.
      previousBase = draft.getState().text ?? undefined;
      draft.setState({ text });
      return save();
    },
  };
}
