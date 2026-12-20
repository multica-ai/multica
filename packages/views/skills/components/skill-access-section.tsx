"use client";

import { useMemo, useState, type ComponentProps } from "react";
import { Globe, Users } from "@multica/ui/icons";
import { toast } from "sonner";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { Skill, SkillVisibility } from "@multica/core/types";
import { ApiError } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useFeatureEnabled } from "@multica/core/config";
import { SKILL_MEMBER_ACCESS_FLAG } from "@multica/core/feature-flags";
import { refreshFeaturesOnLockedError, usePaidFeatureAccess } from "@multica/core/billing";
import { memberListOptions } from "@multica/core/workspace/queries";
import { useUpdateSkillAccess } from "@multica/core/skills/mutations";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { ActorAvatar } from "../../common/actor-avatar";
import {
  PaidFeatureNotice,
  PaidFeatureUpgradeBadge,
  usePaidFeatureErrorMessage,
} from "../../billing";
import { ObjectPanelSection } from "../../layout/object-page";
import { MemberPicker } from "../../runtimes/components/runtime-access-editor";
import { useT } from "../../i18n";

const SCOPE_ICON = { workspace: Globe, members: Users } as const;

const SKILL_ACCESS_DISABLED_CODE = "skill_access_disabled";

function skillAccessScope(skill: Pick<Skill, "visibility">): SkillVisibility {
  return skill.visibility === "members" ? "members" : "workspace";
}

function isSkillAccessDisabledError(error: unknown): boolean {
  return (
    error instanceof ApiError &&
    error.status === 403 &&
    typeof error.body === "object" &&
    error.body !== null &&
    (error.body as { code?: unknown }).code === SKILL_ACCESS_DISABLED_CODE
  );
}

/**
 * Who can view the skill, in the properties panel. Editors (creator, owners,
 * admins) switch between everyone and a member list; everyone else reads it.
 *
 * Limiting access needs both the deployment (`skill_member_access`) and the
 * plan (`skill_access_members`). Without either, an existing list can still
 * lose people or be opened to everyone, but nobody can be added. A skill open
 * to everyone on a deployment that doesn't offer the choice shows nothing.
 */
export function SkillAccessSection({
  skill,
  canEdit,
}: {
  skill: Skill;
  canEdit: boolean;
}) {
  const { t } = useT("skills");
  const wsId = useWorkspaceId();
  const offered = useFeatureEnabled(SKILL_MEMBER_ACCESS_FLAG, false);
  const current = skillAccessScope(skill);
  const memberAccess = usePaidFeatureAccess(wsId, "skill_access_members", {
    hasExistingConfig: current === "members",
  });
  if (!offered && current === "workspace") return null;

  return (
    <ObjectPanelSection title={t(($) => $.detail.access.title)}>
      <div className="space-y-2 pr-0.5 pt-1">
        {canEdit ? (
          <SkillAccessEditor
            skill={skill}
            canAdd={offered && memberAccess.canAdd}
          />
        ) : (
          <SkillAccessReadout skill={skill} />
        )}
        {current === "members" ? (
          <p className="px-1 text-caption text-muted-foreground">
            {t(($) => $.detail.access.members_note)}
          </p>
        ) : null}
        {canEdit &&
        offered &&
        (memberAccess.state === "read_only" || memberAccess.state === "unavailable") ? (
          <div className="flex items-start justify-between gap-2">
            <PaidFeatureNotice state={memberAccess.state} />
            <PaidFeatureUpgradeBadge feature="skill_access_members" className="shrink-0" />
          </div>
        ) : null}
      </div>
    </ObjectPanelSection>
  );
}

function useSkillRecipients(skill: Skill) {
  const wsId = useWorkspaceId();
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const persisted = useMemo(() => skill.visible_to ?? [], [skill.visible_to]);
  const recipients = useMemo(
    () => members.filter((member) => persisted.includes(member.user_id)),
    [members, persisted],
  );
  return { members, persisted, recipients };
}

function RecipientsSummary({
  persisted,
  recipients,
}: {
  persisted: string[];
  recipients: Array<{ user_id: string; name: string }>;
}) {
  const { t } = useT("skills");
  return (
    <>
      {recipients.length > 0 ? (
        <span className="flex shrink-0 -space-x-1.5">
          {recipients.slice(0, 4).map((member) => (
            <ActorAvatar key={member.user_id} actorType="member" actorId={member.user_id} size="xs" />
          ))}
        </span>
      ) : null}
      <span className="min-w-0 truncate">
        {recipients.length > 0
          ? recipients.map((member) => member.name).join(", ")
          : persisted.length > 0
            ? t(($) => $.detail.access.members_count, { count: persisted.length })
            : t(($) => $.detail.access.members_empty)}
      </span>
    </>
  );
}

function SkillAccessReadout({ skill }: { skill: Skill }) {
  const { t } = useT("skills");
  const scope = skillAccessScope(skill);
  const Icon = SCOPE_ICON[scope];
  const { persisted, recipients } = useSkillRecipients(skill);
  return (
    <div className="space-y-1.5" data-testid="skill-access-readout">
      <span className="inline-flex items-center gap-1.5 rounded-md border bg-muted/30 px-2 py-1.5 text-caption">
        <Icon className="size-3 text-muted-foreground" aria-hidden="true" />
        <span className="font-medium">{t(($) => $.detail.access.label[scope])}</span>
      </span>
      {scope === "members" ? (
        <div className="flex items-center gap-2 px-1 text-caption text-muted-foreground">
          <RecipientsSummary persisted={persisted} recipients={recipients} />
        </div>
      ) : null}
    </div>
  );
}

function SkillAccessEditor({ skill, canAdd }: { skill: Skill; canAdd: boolean }) {
  const { t } = useT("skills");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const paidFeatureError = usePaidFeatureErrorMessage();
  const updateAccess = useUpdateSkillAccess(wsId);
  const current = skillAccessScope(skill);
  const { members, persisted, recipients } = useSkillRecipients(skill);
  const [pickerOpen, setPickerOpen] = useState(false);
  // The creator always sees the skill and guests never can, so neither is a
  // choice. Without the feature only people already on the list stay
  // pickable, so saving can only remove.
  const candidates = useMemo(
    () =>
      members.filter(
        (member) =>
          member.role !== "guest" &&
          member.user_id !== skill.created_by &&
          (canAdd || persisted.includes(member.user_id)),
      ),
    [members, skill.created_by, canAdd, persisted],
  );
  const membersDisabled = !canAdd && current !== "members";
  const disabled = updateAccess.isPending;

  const apply = (scope: SkillVisibility, visibleTo: string[], onApplied?: () => void) => {
    // Toasts follow the request, not the popover that may close first.
    updateAccess.mutateAsync({ skillId: skill.id, visibility: scope, visibleTo }).then(
      () => {
        onApplied?.();
        toast.success(
          t(($) => $.detail.access.toast_updated, {
            access: t(($) => $.detail.access.label[scope]),
          }),
        );
      },
      (err: unknown) => {
        refreshFeaturesOnLockedError(qc, wsId, err);
        const fallback = isSkillAccessDisabledError(err)
          ? t(($) => $.detail.access.toast_disabled)
          : err instanceof Error && err.message
            ? err.message
            : t(($) => $.detail.access.toast_failed);
        toast.error(paidFeatureError(err, fallback));
      },
    );
  };

  return (
    <div className="space-y-2">
      <div
        role="group"
        aria-label={t(($) => $.detail.access.group_label)}
        className="flex w-full items-center gap-0.5 rounded-md bg-muted p-0.5"
      >
        <ScopeButton
          scope="workspace"
          active={current === "workspace"}
          disabled={disabled}
          onClick={() => {
            if (current !== "workspace") apply("workspace", []);
          }}
        />
        <Popover
          open={pickerOpen}
          onOpenChange={(open) => setPickerOpen(open && !disabled && !membersDisabled)}
        >
          <PopoverTrigger
            render={
              <ScopeButton
                scope="members"
                active={current === "members"}
                disabled={disabled || membersDisabled}
              />
            }
          />
          <PopoverContent align="end" className="w-72 p-0">
            {pickerOpen ? (
              <MemberPicker
                title={t(($) => $.detail.access.picker_title)}
                members={candidates}
                initial={persisted}
                saving={updateAccess.isPending}
                allowEmpty
                scopeChange={current !== "members"}
                onCancel={() => setPickerOpen(false)}
                onSave={(ids) => apply("members", ids, () => setPickerOpen(false))}
              />
            ) : null}
          </PopoverContent>
        </Popover>
      </div>
      {current === "members" ? (
        <button
          type="button"
          disabled={disabled}
          onClick={() => setPickerOpen(true)}
          className="group flex w-full items-center gap-2 rounded-md px-1 py-1 text-left text-caption text-muted-foreground hover:bg-muted hover:text-foreground disabled:pointer-events-none"
        >
          <RecipientsSummary persisted={persisted} recipients={recipients} />
          <span className="ml-auto shrink-0 font-medium text-foreground">
            {t(($) => $.detail.access.edit)}
          </span>
        </button>
      ) : null}
    </div>
  );
}

function ScopeButton({
  scope,
  active,
  disabled,
  ...props
}: {
  scope: SkillVisibility;
  active: boolean;
  disabled: boolean;
} & ComponentProps<"button">) {
  const { t } = useT("skills");
  const Icon = SCOPE_ICON[scope];
  return (
    <button
      type="button"
      {...props}
      aria-pressed={active}
      disabled={disabled}
      className={`inline-flex min-w-0 flex-auto items-center justify-center gap-1.5 rounded-xs px-2 py-1 text-caption font-medium transition-colors ${
        active
          ? "bg-background text-foreground shadow-surface"
          : "text-muted-foreground hover:text-foreground"
      } disabled:cursor-not-allowed disabled:opacity-60`}
    >
      <Icon className="size-3 shrink-0" aria-hidden="true" />
      <span className="truncate">{t(($) => $.detail.access.choice[scope])}</span>
    </button>
  );
}
