"use client";

import { useState } from "react";
import { UserMinus } from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { memberListOptions, agentListOptions } from "@multica/core/workspace/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { useAuthStore } from "@multica/core/auth";
import { canChangeProjectLead, useProjectAccessManagerId } from "@multica/core/projects/access";
import { useActorName } from "@multica/core/workspace/hooks";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import type { Project, UpdateProjectRequest } from "@multica/core/types";
import { useT } from "../../i18n";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import { ActorAvatar } from "../../common/actor-avatar";

export type ProjectLeadChoice = { type: "member" | "agent"; id: string } | null;

/** The project's lead, for a project that exists. */
export function ProjectLeadPicker({ project, handleUpdate, renderTrigger, align }: {
  project: Project;
  handleUpdate: (data: UpdateProjectRequest) => void;
  renderTrigger: (leadName: string | null) => React.ReactElement;
  align?: "start" | "end" | "center"
}) {
  const wsId = useWorkspaceId();
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const userId = useAuthStore((s) => s.user?.id);
  const role = members.find((m) => m.user_id === userId)?.role;
  const managerId = useProjectAccessManagerId(wsId, project, userId, role);
  return (
    <LeadPicker
      lead={project.lead_type && project.lead_id ? { type: project.lead_type, id: project.lead_id } : null}
      onSelect={(lead) => handleUpdate({ lead_type: lead?.type ?? null, lead_id: lead?.id ?? null })}
      renderTrigger={renderTrigger}
      align={align}
      disabled={!canChangeProjectLead(project, userId, role, managerId)}
    />
  );
}

/** The same choice without a project, as the New project dialog needs it. */
export function LeadPicker({ lead, onSelect, renderTrigger, align = "start", disabled = false }: {
  lead: ProjectLeadChoice;
  onSelect: (lead: ProjectLeadChoice) => void;
  renderTrigger: (leadName: string | null) => React.ReactElement;
  align?: "start" | "end" | "center";
  disabled?: boolean;
}) {
  const { t } = useT("projects");
  const wsId = useWorkspaceId();
  const { getActorName } = useActorName();
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));

  const [leadOpen, setLeadOpen] = useState(false);
  const [leadFilter, setLeadFilter] = useState("");
  const leadQuery = leadFilter.toLowerCase();

  const filteredMembers = members.filter((m) => m.name.toLowerCase().includes(leadQuery) || matchesPinyin(m.name, leadQuery));
  const filteredAgents = agents.filter((a) => !a.archived_at && (a.name.toLowerCase().includes(leadQuery) || matchesPinyin(a.name, leadQuery)));

  const leadName = lead ? getActorName(lead.type, lead.id) : null;

  return (
    <Popover open={leadOpen && !disabled} onOpenChange={(v) => { setLeadOpen(v); if (!v) setLeadFilter(""); }}>
      <PopoverTrigger disabled={disabled} render={renderTrigger(leadName)} />
      <PopoverContent align={align} className="w-52 p-0">
        <div className="px-2 py-1.5 border-b">
          <input
            type="text"
            value={leadFilter}
            onChange={(e) => setLeadFilter(e.target.value)}
            placeholder={t(($) => $.lead.assign_placeholder)}
            className="w-full bg-transparent text-body placeholder:text-muted-foreground outline-none"
          />
        </div>
        <div className="p-1 max-h-48 overflow-y-auto">
          <button
            type="button"
            onClick={() => { onSelect(null); setLeadOpen(false); }}
            className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-body hover:bg-accent transition-colors"
          >
            <UserMinus className="h-3.5 w-3.5 text-muted-foreground" />
            <span className="text-muted-foreground">{t(($) => $.lead.no_lead)}</span>
          </button>
          {filteredMembers.length > 0 && (
            <>
              <div className="px-2 pt-2 pb-1 text-caption font-medium text-muted-foreground uppercase tracking-wider">{t(($) => $.lead.members_group)}</div>
              {filteredMembers.map((m) => (
                <button
                  type="button"
                  key={m.user_id}
                  onClick={() => { onSelect({ type: "member", id: m.user_id }); setLeadOpen(false); }}
                  className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-body hover:bg-accent transition-colors"
                >
                  <ActorAvatar actorType="member" actorId={m.user_id} size="sm" />
                  <span>{m.name}</span>
                </button>
              ))}
            </>
          )}
          {filteredAgents.length > 0 && (
            <>
              <div className="px-2 pt-2 pb-1 text-caption font-medium text-muted-foreground uppercase tracking-wider">{t(($) => $.lead.agents_group)}</div>
              {filteredAgents.map((a) => (
                <button
                  type="button"
                  key={a.id}
                  onClick={() => { onSelect({ type: "agent", id: a.id }); setLeadOpen(false); }}
                  className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-body hover:bg-accent transition-colors"
                >
                  <ActorAvatar actorType="agent" actorId={a.id} size="sm" showStatusDot />
                  <span>{a.name}</span>
                </button>
              ))}
            </>
          )}
          {filteredMembers.length === 0 && filteredAgents.length === 0 && leadFilter && (
            <div className="px-2 py-3 text-center text-body text-muted-foreground">{t(($) => $.lead.no_results)}</div>
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}
