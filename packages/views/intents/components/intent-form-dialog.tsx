"use client";

import { useMemo, useState, type FormEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { intentListOptions, useCreateIntent, useUpdateIntent } from "@multica/core/intents";
import { INTENT_STATUSES, type Intent, type IntentStatus } from "@multica/core/types";
import { useWorkspaceId } from "@multica/core/hooks";
import { memberListOptions } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@multica/ui/components/ui/select";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";
import { useIntentStatusLabel } from "./intent-status";

const NONE = "none";

/** Intents that may be `intentId`'s parent: every other intent that isn't below it. */
export function parentCandidates(intents: readonly Intent[], intentId: string | null): Intent[] {
  if (!intentId) return [...intents];
  const below = new Set<string>([intentId]);
  let grew = true;
  while (grew) {
    grew = false;
    for (const intent of intents) {
      if (intent.parent_intent_id && below.has(intent.parent_intent_id) && !below.has(intent.id)) {
        below.add(intent.id);
        grew = true;
      }
    }
  }
  return intents.filter((intent) => !below.has(intent.id));
}

interface IntentFormDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Edit this intent; create a new one when absent. */
  intent?: Intent;
  /** Called with the created intent. */
  onCreated?: (intent: Intent) => void;
}

export function IntentFormDialog({ open, onOpenChange, intent, onCreated }: IntentFormDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        {/* Remount per open so the fields start from the intent each time. */}
        {open && <IntentForm intent={intent} onDone={() => onOpenChange(false)} onCreated={onCreated} />}
      </DialogContent>
    </Dialog>
  );
}

function IntentForm({
  intent,
  onDone,
  onCreated,
}: {
  intent?: Intent;
  onDone: () => void;
  onCreated?: (intent: Intent) => void;
}) {
  const { t } = useT("intents");
  const statusLabel = useIntentStatusLabel();
  const wsId = useWorkspaceId();
  const create = useCreateIntent();
  const update = useUpdateIntent();
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: intents = [] } = useQuery(intentListOptions(wsId));

  const [title, setTitle] = useState(intent?.title ?? "");
  const [measure, setMeasure] = useState(intent?.measure ?? "");
  const [status, setStatus] = useState<IntentStatus>(
    (INTENT_STATUSES as readonly string[]).includes(intent?.status ?? "") ? (intent!.status as IntentStatus) : "on_track",
  );
  const [ownerId, setOwnerId] = useState(intent?.owner_id ?? NONE);
  const [targetDate, setTargetDate] = useState(intent?.target_date ?? "");
  const [parentId, setParentId] = useState(intent?.parent_intent_id ?? NONE);
  const [error, setError] = useState<string | null>(null);

  const parents = useMemo(() => parentCandidates(intents, intent?.id ?? null), [intents, intent?.id]);
  const ownerItems = [
    { value: NONE, label: t(($) => $.form.none) },
    ...members.map((member) => ({ value: member.user_id, label: member.name })),
  ];
  const parentItems = [
    { value: NONE, label: t(($) => $.form.none) },
    ...parents.map((candidate) => ({ value: candidate.id, label: candidate.title })),
  ];
  const statusItems = INTENT_STATUSES.map((value) => ({ value, label: statusLabel(value) }));

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const trimmed = title.trim();
    if (!trimmed) {
      setError(t(($) => $.form.title_required));
      return;
    }
    const body = {
      title: trimmed,
      measure: measure.trim(),
      status,
      owner_id: ownerId === NONE ? null : ownerId,
      target_date: targetDate || null,
      parent_intent_id: parentId === NONE ? null : parentId,
    };
    if (intent) {
      // Optimistic: the page shows the edit now and rolls back on failure.
      onDone();
      update.mutateAsync({ id: intent.id, ...body }).catch(() => toast.error(t(($) => $.form.save_error)));
      return;
    }
    create.mutateAsync(body).then(
      (created) => {
        onDone();
        onCreated?.(created);
      },
      () => setError(t(($) => $.form.save_error)),
    );
  };

  return (
    <form onSubmit={submit} className="flex flex-col gap-4" noValidate>
      <DialogHeader>
        <DialogTitle>{intent ? t(($) => $.form.edit_title) : t(($) => $.form.create_title)}</DialogTitle>
      </DialogHeader>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="intent-title">{t(($) => $.form.title)}</Label>
        <Input
          id="intent-title"
          autoFocus
          value={title}
          maxLength={200}
          placeholder={t(($) => $.form.title_placeholder)}
          aria-invalid={error === t(($) => $.form.title_required) || undefined}
          onChange={(event) => {
            setTitle(event.target.value);
            setError(null);
          }}
        />
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="intent-measure">{t(($) => $.form.measure)}</Label>
        <Textarea
          id="intent-measure"
          value={measure}
          maxLength={2000}
          rows={3}
          placeholder={t(($) => $.form.measure_placeholder)}
          onChange={(event) => setMeasure(event.target.value)}
        />
      </div>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <div className="flex min-w-0 flex-col gap-1.5">
          <Label>{t(($) => $.form.status)}</Label>
          <Select items={statusItems} value={status} onValueChange={(value) => value && setStatus(value as IntentStatus)}>
            <SelectTrigger aria-label={t(($) => $.form.status)} className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {statusItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <div className="flex min-w-0 flex-col gap-1.5">
          <Label>{t(($) => $.form.owner)}</Label>
          <Select items={ownerItems} value={ownerId} onValueChange={(value) => value && setOwnerId(value)}>
            <SelectTrigger aria-label={t(($) => $.form.owner)} className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {ownerItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <div className="flex min-w-0 flex-col gap-1.5">
          <Label htmlFor="intent-target-date">{t(($) => $.form.target_date)}</Label>
          <Input
            id="intent-target-date"
            type="date"
            value={targetDate}
            onChange={(event) => setTargetDate(event.target.value)}
          />
        </div>
        <div className="flex min-w-0 flex-col gap-1.5">
          <Label>{t(($) => $.form.parent)}</Label>
          <Select items={parentItems} value={parentId} onValueChange={(value) => value && setParentId(value)}>
            <SelectTrigger aria-label={t(($) => $.form.parent)} className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {parentItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
      </div>
      {error && (
        <p role="alert" className="text-caption text-destructive">
          {error}
        </p>
      )}
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onDone}>
          {t(($) => $.form.cancel)}
        </Button>
        <Button type="submit" disabled={create.isPending}>
          {intent ? t(($) => $.form.save) : t(($) => $.form.create)}
        </Button>
      </DialogFooter>
    </form>
  );
}
