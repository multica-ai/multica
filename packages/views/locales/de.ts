import type { LocaleResources } from "@multica/core/i18n";
import deDocs from "./de/docs.json";
import deCommon from "./de/common.json";
import deAuth from "./de/auth.json";
import deSettings from "./de/settings.json";
import deIssues from "./de/issues.json";
import deAgents from "./de/agents.json";
import deEditor from "./de/editor.json";
import deOnboarding from "./de/onboarding.json";
import deInvite from "./de/invite.json";
import deLabels from "./de/labels.json";
import deMembers from "./de/members.json";
import deMyIssues from "./de/my-issues.json";
import deSearch from "./de/search.json";
import deInbox from "./de/inbox.json";
import deWorkspace from "./de/workspace.json";
import deProjects from "./de/projects.json";
import deAutopilots from "./de/autopilots.json";
import deSkills from "./de/skills.json";
import deChat from "./de/chat.json";
import deModals from "./de/modals.json";
import deRuntimes from "./de/runtimes.json";
import deLayout from "./de/layout.json";
import deUsage from "./de/usage.json";
import deUi from "./de/ui.json";
import deSquads from "./de/squads.json";
import deBilling from "./de/billing.json";

const resources: LocaleResources = {
  docs: deDocs,
  common: deCommon,
  auth: deAuth,
  settings: deSettings,
  issues: deIssues,
  agents: deAgents,
  editor: deEditor,
  onboarding: deOnboarding,
  invite: deInvite,
  labels: deLabels,
  members: deMembers,
  "my-issues": deMyIssues,
  search: deSearch,
  inbox: deInbox,
  workspace: deWorkspace,
  projects: deProjects,
  autopilots: deAutopilots,
  skills: deSkills,
  chat: deChat,
  modals: deModals,
  runtimes: deRuntimes,
  layout: deLayout,
  usage: deUsage,
  ui: deUi,
  squads: deSquads,
  billing: deBilling,
};

export default resources;
