"use client";

import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Trash2 } from "@multica/ui/icons";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  agentListOptions,
  memberListOptions,
  workspaceKeys,
} from "@multica/core/workspace/queries";
import { issueKeys } from "@multica/core/issues/queries";
import type { Issue, Squad, SquadMember } from "@multica/core/types";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { ChevronDown, UserPlus } from "@multica/ui/icons";
import { toast } from "sonner";
import { ActorAvatar } from "../../common/actor-avatar";
import {
  PickerEmpty,
  PickerItem,
  PickerSection,
} from "../../issues/components/pickers/property-picker";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import { useT } from "../../i18n";
import { parseDispatchPaste } from "../dispatch-paste";

interface DispatchDraftRow {
  key: string;
  title: string;
  assigneeType: "member" | "agent" | null;
  assigneeId: string | null;
}

let dispatchRowKeyCounter = 0;
const nextRowKey = () => `dispatch-row-${++dispatchRowKeyCounter}`;

// DispatchPanel — the human leader's task-decomposition surface (F8). Draft
// rows start unassigned so saving never launches an agent run by accident;
// rows explicitly assigned to an agent member start that run at save time,
// which is the deliberate pick the leader made. Failed rows stay as drafts
// so nothing a leader typed is lost to a transient error.
export function DispatchPanel({
  issue,
  squad,
  onClose,
}: {
  issue: Pick<Issue, "id" | "title">;
  squad: Squad;
  onClose: () => void;
}) {
  const { t } = useT("squads");
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();

  const { data: squadMembers = [] } = useQuery<SquadMember[]>({
    queryKey: [...workspaceKeys.squads(wsId), squad.id, "members"],
    queryFn: () => api.listSquadMembers(squad.id),
  });
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: wsMembers = [] } = useQuery(memberListOptions(wsId));

  // Roster names: the picker lists squad members only, resolved against the
  // workspace directories for display names.
  const roster = useMemo(() => {
    const agentNames = new Map(agents.map((a) => [a.id, a.name]));
    const memberNames = new Map(wsMembers.map((m) => [m.user_id, m.name]));
    return squadMembers
      .map((m) => ({
        type: m.member_type,
        id: m.member_id,
        name:
          m.member_type === "agent"
            ? agentNames.get(m.member_id) ?? m.member_id.slice(0, 8)
            : memberNames.get(m.member_id) ?? m.member_id.slice(0, 8),
      }))
      .filter((m) => !(m.type === "agent" && m.id === squad.leader_id && squad.leader_type === "agent"))
      .sort((a, b) => a.type.localeCompare(b.type) || a.name.localeCompare(b.name));
  }, [squadMembers, agents, wsMembers, squad.leader_id, squad.leader_type]);

  const [rows, setRows] = useState<DispatchDraftRow[]>([]);
  const [pasteOpen, setPasteOpen] = useState(false);
  const [pasteText, setPasteText] = useState("");
  const [pickerRowKey, setPickerRowKey] = useState<string | null>(null);
  const [pickerFilter, setPickerFilter] = useState("");
  const [saving, setSaving] = useState(false);

  const addRows = (titles: string[]) => {
    if (titles.length === 0) return;
    setRows((prev) => [
      ...prev,
      ...titles.map((title) => ({
        key: nextRowKey(),
        title,
        assigneeType: null,
        assigneeId: null,
      })),
    ]);
  };

  const applyPaste = () => {
    addRows(parseDispatchPaste(pasteText).map((r) => r.title));
    setPasteText("");
    setPasteOpen(false);
  };

  const updateRow = (key: string, patch: Partial<Omit<DispatchDraftRow, "key">>) => {
    setRows((prev) => prev.map((r) => (r.key === key ? { ...r, ...patch } : r)));
  };

  const removeRow = (key: string) => {
    setRows((prev) => prev.filter((r) => r.key !== key));
    if (pickerRowKey === key) setPickerRowKey(null);
  };

  const canSave = rows.some((r) => r.title.trim().length > 0) && !saving;

  const handleSave = async () => {
    if (!canSave) return;
    setSaving(true);
    const queryKey = issueKeys.children(wsId, issue.id);
    const drafted = rows.filter((r) => r.title.trim().length > 0);
    const failed: DispatchDraftRow[] = [];
    let created = 0;
    for (const row of drafted) {
      try {
        await api.createIssue({
          title: row.title.trim(),
          parent_issue_id: issue.id,
          ...(row.assigneeType && row.assigneeId
            ? { assignee_type: row.assigneeType, assignee_id: row.assigneeId }
            : {}),
        });
        created++;
      } catch {
        failed.push(row);
      }
    }

    if (created > 0) {
      queryClient.invalidateQueries({ queryKey });
    }
    if (failed.length === 0) {
      toast.success(t(($) => $.dispatch_panel.toast_saved, { count: created }));
      onClose();
      return;
    }
    // Failed rows come back as drafts (titles kept, assignments kept so the
    // leader does not re-pick them); created rows are dropped from the panel.
    setRows(failed);
    setSaving(false);
    if (created > 0) {
      toast.warning(t(($) => $.dispatch_panel.toast_partial, { created, failed: failed.length }));
    } else {
      toast.error(t(($) => $.dispatch_panel.toast_failed));
    }
  };
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v && !saving) onClose();
      }}
    >
      <DialogContent className="flex max-h-[85%] w-full max-w-2xl flex-col gap-0 overflow-hidden p-0">
        <DialogHeader className="border-b px-5 py-3 space-y-0">
          <DialogTitle className="text-title-sm font-semibold">
            {t(($) => $.dispatch_panel.title)}
          </DialogTitle>
          <p className="truncate text-caption text-muted-foreground">{issue.title}</p>
        </DialogHeader>

        <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
          <div className="space-y-2">
            {rows.map((row) => (
              <div key={row.key} className="flex items-center gap-2">
                <input
                  type="text"
                  value={row.title}
                  onChange={(e) => updateRow(row.key, { title: e.target.value })}
                  placeholder={t(($) => $.dispatch_panel.row_placeholder)}
                  className="h-9 min-w-0 flex-1 rounded-md border bg-background px-3 text-body outline-none placeholder:text-muted-foreground focus-visible:border-foreground/40"
                />
                <DispatchAssigneePicker
                  roster={roster}
                  value={
                    row.assigneeType && row.assigneeId
                      ? { type: row.assigneeType, id: row.assigneeId }
                      : null
                  }
                  open={pickerRowKey === row.key}
                  onOpenChange={(v) => {
                    setPickerRowKey(v ? row.key : null);
                    setPickerFilter("");
                  }}
                  onPick={(pick) => {
                    updateRow(row.key, { assigneeType: pick.type, assigneeId: pick.id });
                    setPickerRowKey(null);
                  }}
                  filter={pickerFilter}
                  onFilterChange={setPickerFilter}
                />
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t(($) => $.dispatch_panel.remove_row)}
                  onClick={() => removeRow(row.key)}
                >
                  <Trash2 className="h-4 w-4" />
                </Button>
              </div>
            ))}
            {rows.length === 0 && (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.dispatch_panel.empty_hint)}
              </p>
            )}
            {rows.some((r) => r.assigneeType === "agent") && (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.dispatch_panel.run_hint)}
              </p>
            )}
          </div>

          {pasteOpen ? (
            <div className="mt-3 space-y-2">
              <Textarea
                rows={5}
                autoFocus
                value={pasteText}
                onChange={(e) => setPasteText(e.target.value)}
                placeholder={t(($) => $.dispatch_panel.paste_placeholder)}
                className="field-sizing-fixed resize-y font-mono text-body"
              />
              <div className="flex items-center gap-2">
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={pasteText.trim().length === 0}
                  onClick={applyPaste}
                >
                  {t(($) => $.dispatch_panel.parse_button)}
                </Button>
                <Button variant="ghost" size="sm" onClick={() => setPasteOpen(false)}>
                  {t(($) => $.dispatch_panel.paste_cancel)}
                </Button>
              </div>
            </div>
          ) : (
            <button
              type="button"
              className="mt-3 inline-flex items-center gap-1.5 text-label text-muted-foreground transition-colors hover:text-foreground"
              onClick={() => setPasteOpen(true)}
            >
              {t(($) => $.dispatch_panel.paste_toggle)}
            </button>
          )}
        </div>

        <div className="flex items-center justify-between gap-2 border-t bg-background px-5 py-3">
          <Button variant="ghost" size="sm" onClick={() => addRows([""])}>
            {t(($) => $.dispatch_panel.add_row)}
          </Button>
          <div className="flex items-center gap-2">
            <Button variant="outline" size="sm" onClick={onClose} disabled={saving}>
              {t(($) => $.dispatch_panel.cancel)}
            </Button>
            <Button size="sm" disabled={!canSave} onClick={() => void handleSave()}>
              {saving ? t(($) => $.dispatch_panel.saving) : t(($) => $.dispatch_panel.save)}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

// DispatchAssigneePicker — single-select roster picker for one draft row.
// Unassigned is the default: saving never starts an agent run the leader did
// not explicitly place.
function DispatchAssigneePicker({
  roster,
  value,
  open,
  onOpenChange,
  onPick,
  filter,
  onFilterChange,
}: {
  roster: { type: "member" | "agent"; id: string; name: string }[];
  value: { type: "member" | "agent"; id: string } | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onPick: (pick: { type: "member" | "agent"; id: string }) => void;
  filter: string;
  onFilterChange: (v: string) => void;
}) {
  const { t } = useT("squads");
  const q = filter.trim().toLowerCase();
  const matches = (name: string) =>
    !q || name.toLowerCase().includes(q) || matchesPinyin(name, q);
  const agents = roster.filter((m) => m.type === "agent" && matches(m.name));
  const members = roster.filter((m) => m.type === "member" && matches(m.name));
  const selected = roster.find((m) => value?.type === m.type && value.id === m.id);

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger className="flex h-9 min-w-36 shrink-0 items-center gap-2 rounded-md border bg-background px-2.5 text-left text-body transition-colors hover:bg-muted">
        {selected ? (
          <>
            <ActorAvatar actorType={selected.type} actorId={selected.id} size="xs" />
            <span className="min-w-0 flex-1 truncate">{selected.name}</span>
          </>
        ) : (
          <>
            <UserPlus className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate text-muted-foreground">
              {t(($) => $.dispatch_panel.unassigned)}
            </span>
          </>
        )}
        <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      </PopoverTrigger>
      <PopoverContent align="end" className="w-64 p-0">
        <div className="border-b px-2 py-1.5">
          <input
            autoFocus
            type="text"
            value={filter}
            onChange={(e) => onFilterChange(e.target.value)}
            placeholder={t(($) => $.dispatch_panel.picker_search_placeholder)}
            className="w-full bg-transparent text-body placeholder:text-muted-foreground outline-none"
          />
        </div>
        <div className="max-h-64 overflow-y-auto p-1">
          {agents.length > 0 && (
            <PickerSection label={t(($) => $.dispatch_panel.group_agents)}>
              {agents.map((m) => (
                <PickerItem
                  key={m.id}
                  selected={value?.type === "agent" && value.id === m.id}
                  onClick={() => onPick({ type: "agent", id: m.id })}
                >
                  <ActorAvatar actorType="agent" actorId={m.id} size="sm" />
                  <span className="truncate">{m.name}</span>
                </PickerItem>
              ))}
            </PickerSection>
          )}
          {members.length > 0 && (
            <PickerSection label={t(($) => $.dispatch_panel.group_members)}>
              {members.map((m) => (
                <PickerItem
                  key={m.id}
                  selected={value?.type === "member" && value.id === m.id}
                  onClick={() => onPick({ type: "member", id: m.id })}
                >
                  <ActorAvatar actorType="member" actorId={m.id} size="sm" />
                  <span className="truncate">{m.name}</span>
                </PickerItem>
              ))}
            </PickerSection>
          )}
          {agents.length === 0 && members.length === 0 && <PickerEmpty />}
        </div>
      </PopoverContent>
    </Popover>
  );
}
