import type {
  LocalDirectoryExecutionMode,
  ProjectPriority,
  ProjectStatus,
  ProjectVisibility,
} from "../types";
import { createDraftStore } from "../drafts/create-draft-store";

interface ProjectDraft {
  title: string;
  description: string;
  status: ProjectStatus;
  priority: ProjectPriority;
  /** Absent while nobody chose; null once "no lead" was picked, which a
   *  default must not override. */
  leadType?: "member" | "agent" | null;
  leadId?: string | null;
  leadAgentId?: string | null;
  icon?: string;
  // Calendar days ("YYYY-MM-DD"); empty/undefined means unset.
  startDate?: string;
  dueDate?: string;
  visibility?: ProjectVisibility;
  memberIds?: string[];
  workflowId?: string | null;
  folderId?: string | null;
  selectedRepos?: string[];
  repoRefs?: Record<string, string>;
  repoSharing?: Record<string, { paths: string; ttl: string }>;
  sourceMode?: "repos" | "local";
  selectedLocalPath?: string | null;
  selectedLocalLabel?: string | null;
  localMode?: LocalDirectoryExecutionMode | null;
  localIsGitRepo?: boolean;
}

const EMPTY_DRAFT: ProjectDraft = {
  title: "",
  description: "",
  status: "planned",
  priority: "none",
  leadType: undefined,
  leadId: undefined,
  leadAgentId: null,
  icon: undefined,
  startDate: undefined,
  dueDate: undefined,
  visibility: "workspace",
  memberIds: [],
  workflowId: null,
  folderId: null,
  selectedRepos: [],
  repoRefs: {},
  sourceMode: "repos",
  selectedLocalPath: null,
  selectedLocalLabel: null,
  localMode: null,
  localIsGitRepo: undefined,
};

export const useProjectDraftStore = createDraftStore<ProjectDraft>({
  storageKey: "multica_project_draft",
  emptyData: EMPTY_DRAFT,
  hasMeaningful: (d) => !!(d.title || d.description),
});
