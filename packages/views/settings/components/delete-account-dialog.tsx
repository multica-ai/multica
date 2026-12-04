"use client";

import { useEffect, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  accountDeletionPreflightOptions,
  classifyAccountDeletionError,
  useDeleteAccount,
  useSendAccountDeletionCode,
} from "@multica/core/account-deletion";
import { paths } from "@multica/core/paths";
import type {
  AccountDeletionBlocker,
  AccountDeletionPreflight,
  AccountDeletionWorkspace,
} from "@multica/core/types";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { InputOTP, InputOTPGroup, InputOTPSlot } from "@multica/ui/components/ui/input-otp";
import { Label } from "@multica/ui/components/ui/label";
import { AlertTriangle, Loader2 } from "@multica/ui/icons";
import { useLogout } from "../../auth";
import { useLocale, useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { WorkspaceAvatar } from "../../workspace/workspace-avatar";

const CODE_LENGTH = 6;
const RESEND_SECONDS = 60;

type Step = "review" | "verify";

/** The server compares addresses trimmed and lower-cased; so does the gate. */
function normalizeEmail(value: string) {
  return value.trim().toLowerCase();
}

/**
 * Self-service account deletion: review what the deletion does, then confirm
 * with the account email and a code sent to it.
 *
 * The workspaces deleted with the account are snapshotted when the person
 * continues from the review, and exactly that list is submitted. If the server
 * finds more (a co-owner left meanwhile), the review comes back with the new
 * list, and continuing again re-submits with the same code.
 *
 * Success signs out through the shared logout flow. That follow-up hangs on the
 * request promise rather than per-call `mutate` callbacks, so it still runs if
 * this dialog is gone by the time the server answers.
 *
 * Mount a fresh instance per opening (`key`) so no input survives a close.
 */
export function DeleteAccountDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("settings");
  const locale = useLocale();
  const logout = useLogout();
  const preflightQuery = useQuery({ ...accountDeletionPreflightOptions(), enabled: open });
  const sendCode = useSendAccountDeletionCode();
  const deleteAccount = useDeleteAccount();
  const deleting = deleteAccount.isPending;

  const [step, setStep] = useState<Step>("review");
  const [listChanged, setListChanged] = useState(false);
  const [confirmedIds, setConfirmedIds] = useState<string[]>([]);
  const [email, setEmail] = useState("");
  const [code, setCode] = useState("");
  const [codeSent, setCodeSent] = useState(false);
  const [cooldown, setCooldown] = useState(0);
  const [emailError, setEmailError] = useState<string | null>(null);
  const [codeError, setCodeError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);

  useEffect(() => {
    if (cooldown <= 0) return;
    const timer = setTimeout(() => setCooldown((c) => c - 1), 1000);
    return () => clearTimeout(timer);
  }, [cooldown]);

  const preflight = preflightQuery.data;
  const emailMatches = !!preflight?.email && normalizeEmail(email) === normalizeEmail(preflight.email);
  const canSubmit = emailMatches && code.length === CODE_LENGTH && !deleting;

  const close = () => onOpenChange(false);

  const continueToVerify = () => {
    if (!preflight?.can_delete) return;
    setConfirmedIds(preflight.workspaces_to_delete.map((ws) => ws.id));
    setListChanged(false);
    setFormError(null);
    setStep("verify");
  };

  // Shared by both requests: each re-checks the deletion on the server.
  const handleFailure = (err: unknown, request: "send" | "delete") => {
    const failure = classifyAccountDeletionError(err);
    switch (failure.kind) {
      case "changed":
        setListChanged(true);
        setStep("review");
        return;
      case "blocked":
        setListChanged(false);
        setStep("review");
        return;
      case "email_mismatch":
        setEmailError(t(($) => $.account.delete.dialog.email_mismatch));
        return;
      case "invalid_code":
        setCode("");
        setCodeError(t(($) => $.account.delete.dialog.code_invalid));
        return;
      case "rate_limited":
        if (request === "send") {
          setCooldown(Math.max(RESEND_SECONDS, Math.ceil((failure.retryAfterMs ?? 0) / 1000)));
          setFormError(t(($) => $.account.delete.dialog.send_rate_limited));
          return;
        }
        setCode("");
        setCodeError(
          failure.retryAfterMs != null
            ? t(($) => $.account.delete.dialog.too_many_attempts_until, {
                time: new Intl.DateTimeFormat(locale, { timeStyle: "short" }).format(
                  new Date(Date.now() + failure.retryAfterMs),
                ),
              })
            : t(($) => $.account.delete.dialog.too_many_attempts),
        );
        return;
      default:
        setFormError(
          failure.message ??
            (request === "send"
              ? t(($) => $.account.delete.dialog.send_failed)
              : t(($) => $.account.delete.dialog.delete_failed)),
        );
    }
  };

  const handleSendCode = () => {
    if (!emailMatches || sendCode.isPending || cooldown > 0) return;
    setEmailError(null);
    setFormError(null);
    sendCode.mutateAsync(email.trim()).then(
      () => {
        setCodeSent(true);
        setCooldown(RESEND_SECONDS);
      },
      (err: unknown) => handleFailure(err, "send"),
    );
  };

  const handleSubmit = () => {
    if (!canSubmit) return;
    setEmailError(null);
    setCodeError(null);
    setFormError(null);
    deleteAccount
      .mutateAsync({ email: email.trim(), code, workspace_ids_to_delete: confirmedIds })
      .then(
        () => {
          toast.success(t(($) => $.account.delete.toast_deleted));
          logout();
        },
        (err: unknown) => handleFailure(err, "delete"),
      );
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        // The deletion cannot be called back once sent; keep its outcome on screen.
        if (!next && deleting) return;
        onOpenChange(next);
      }}
    >
      <DialogContent className="sm:max-w-lg" showCloseButton={!deleting}>
        <DialogHeader>
          <DialogTitle>{t(($) => $.account.delete.dialog.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.account.delete.dialog.description)}</DialogDescription>
        </DialogHeader>

        {step === "review" ? (
          <>
            <ReviewBody
              preflight={preflight}
              isPending={preflightQuery.isPending}
              isError={preflightQuery.isError}
              isFetching={preflightQuery.isFetching}
              onRetry={() => void preflightQuery.refetch()}
              listChanged={listChanged}
              onNavigate={close}
            />
            <DialogFooter>
              <Button type="button" variant="outline" onClick={close}>
                {t(($) => $.account.delete.dialog.cancel)}
              </Button>
              <Button
                type="button"
                onClick={continueToVerify}
                disabled={!preflight?.can_delete || preflightQuery.isFetching}
              >
                {t(($) => $.account.delete.dialog.continue)}
              </Button>
            </DialogFooter>
          </>
        ) : (
          <form
            className="grid gap-4"
            onSubmit={(event) => {
              event.preventDefault();
              handleSubmit();
            }}
          >
            <div className="space-y-2">
              <Label htmlFor="delete-account-email" className="text-caption">
                {t(($) => $.account.delete.dialog.email_label_prefix)}{" "}
                <code className="rounded-xs bg-muted px-1 py-0.5 font-mono text-caption">
                  {preflight?.email}
                </code>{" "}
                {t(($) => $.account.delete.dialog.email_label_suffix)}
              </Label>
              <Input
                id="delete-account-email"
                type="email"
                value={email}
                onChange={(event) => {
                  setEmail(event.target.value);
                  setEmailError(null);
                }}
                placeholder={preflight?.email}
                autoFocus
                autoComplete="off"
                autoCapitalize="off"
                autoCorrect="off"
                spellCheck={false}
                disabled={deleting}
                aria-invalid={!!emailError}
              />
              {emailError ? <p className="text-caption text-destructive">{emailError}</p> : null}
            </div>

            <div className="space-y-2">
              <Label htmlFor="delete-account-code" className="text-caption">
                {t(($) => $.account.delete.dialog.code_label)}
              </Label>
              <div className="flex flex-wrap items-center gap-3">
                <InputOTP
                  id="delete-account-code"
                  maxLength={CODE_LENGTH}
                  value={code}
                  onChange={(value) => {
                    setCode(value.replace(/\D/g, ""));
                    setCodeError(null);
                  }}
                  disabled={deleting}
                  aria-invalid={!!codeError}
                >
                  <InputOTPGroup>
                    {Array.from({ length: CODE_LENGTH }, (_, index) => (
                      <InputOTPSlot key={index} index={index} />
                    ))}
                  </InputOTPGroup>
                </InputOTP>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={handleSendCode}
                  disabled={!emailMatches || sendCode.isPending || cooldown > 0 || deleting}
                  aria-busy={sendCode.isPending || undefined}
                >
                  {sendCode.isPending ? <Loader2 className="size-3.5 animate-spin" aria-hidden="true" /> : null}
                  {cooldown > 0
                    ? t(($) => $.account.delete.dialog.resend_in, { seconds: cooldown })
                    : codeSent
                      ? t(($) => $.account.delete.dialog.resend_code)
                      : t(($) => $.account.delete.dialog.send_code)}
                </Button>
              </div>
              {codeError ? (
                <p className="text-caption text-destructive">{codeError}</p>
              ) : codeSent ? (
                <p className="text-caption text-muted-foreground" aria-live="polite">
                  {t(($) => $.account.delete.dialog.code_sent, { email: preflight?.email ?? "" })}
                </p>
              ) : null}
            </div>

            {formError ? <p className="text-caption text-destructive">{formError}</p> : null}

            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setFormError(null);
                  setStep("review");
                }}
                disabled={deleting}
              >
                {t(($) => $.account.delete.dialog.back)}
              </Button>
              <Button
                type="submit"
                variant="destructive"
                disabled={!canSubmit}
                aria-busy={deleting || undefined}
              >
                {deleting ? <Loader2 className="size-3.5 animate-spin" aria-hidden="true" /> : null}
                {deleting
                  ? t(($) => $.account.delete.dialog.deleting)
                  : t(($) => $.account.delete.dialog.submit)}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}

function ReviewBody({
  preflight,
  isPending,
  isError,
  isFetching,
  onRetry,
  listChanged,
  onNavigate,
}: {
  preflight: AccountDeletionPreflight | undefined;
  isPending: boolean;
  isError: boolean;
  isFetching: boolean;
  onRetry: () => void;
  listChanged: boolean;
  onNavigate: () => void;
}) {
  const { t } = useT("settings");
  // Logos only; the list is already cached by the workspace switcher.
  const { data: workspaces } = useQuery({ ...workspaceListOptions(), enabled: false });
  const avatarOf = (id: string) => workspaces?.find((ws) => ws.id === id)?.avatar_url ?? null;

  if (isPending) {
    return (
      <p className="flex items-center gap-2 text-body text-muted-foreground" role="status">
        <Loader2 className="size-4 animate-spin" aria-hidden="true" />
        {t(($) => $.account.delete.dialog.loading)}
      </p>
    );
  }
  if (isError || !preflight) {
    return (
      <div className="flex flex-wrap items-center gap-3">
        <p className="text-body text-destructive">{t(($) => $.account.delete.dialog.load_failed)}</p>
        <Button type="button" variant="outline" size="sm" onClick={onRetry} disabled={isFetching}>
          {t(($) => $.account.delete.dialog.retry)}
        </Button>
      </div>
    );
  }

  // A preflight that refuses without saying why (a malformed answer falls
  // back to that) still has to explain the disabled Continue.
  const blockers: AccountDeletionBlocker[] =
    preflight.can_delete || preflight.blockers.length > 0
      ? preflight.blockers
      : [{ kind: "unknown", workspace: null }];

  return (
    <div className="grid gap-4" aria-busy={isFetching || undefined}>
      {listChanged ? (
        <p className="rounded-lg border border-surface-border bg-muted/50 px-3 py-2 text-body" role="status">
          {t(($) => $.account.delete.dialog.list_changed)}
        </p>
      ) : null}

      {blockers.length > 0 ? (
        <section className="space-y-2 rounded-lg border border-destructive/40 px-3 py-2.5">
          <h3 className="flex items-center gap-1.5 text-body font-medium text-destructive">
            <AlertTriangle className="size-4" aria-hidden="true" />
            {t(($) => $.account.delete.dialog.blockers_title)}
          </h3>
          <ul className="space-y-2.5">
            {blockers.map((blocker, index) => (
              <BlockerItem
                key={`${blocker.kind}:${blocker.workspace?.id ?? index}`}
                blocker={blocker}
                onRetry={onRetry}
                retrying={isFetching}
                onNavigate={onNavigate}
              />
            ))}
          </ul>
        </section>
      ) : null}

      {preflight.workspaces_to_delete.length > 0 ? (
        <WorkspaceList
          title={t(($) => $.account.delete.dialog.to_delete_title)}
          hint={t(($) => $.account.delete.dialog.to_delete_hint)}
          workspaces={preflight.workspaces_to_delete}
          avatarOf={avatarOf}
        />
      ) : null}

      {preflight.workspaces_to_leave.length > 0 ? (
        <WorkspaceList
          title={t(($) => $.account.delete.dialog.to_leave_title)}
          hint={t(($) => $.account.delete.dialog.to_leave_hint)}
          workspaces={preflight.workspaces_to_leave}
          avatarOf={avatarOf}
        />
      ) : null}

      <ul className="list-disc space-y-1 pl-5 text-body text-muted-foreground marker:text-faint-foreground">
        <li>{t(($) => $.account.delete.dialog.private_data)}</li>
        <li>{t(($) => $.account.delete.dialog.sign_out)}</li>
      </ul>
    </div>
  );
}

function WorkspaceList({
  title,
  hint,
  workspaces,
  avatarOf,
}: {
  title: string;
  hint: string;
  workspaces: AccountDeletionWorkspace[];
  avatarOf: (id: string) => string | null;
}) {
  return (
    <section className="space-y-1.5">
      <div>
        <h3 className="text-body font-medium">{title}</h3>
        <p className="text-caption text-muted-foreground">{hint}</p>
      </div>
      <ul className="max-h-40 space-y-1 overflow-y-auto">
        {workspaces.map((ws) => (
          <li key={ws.id} className="flex min-w-0 items-center gap-2 text-body">
            <WorkspaceAvatar name={ws.name} avatarUrl={avatarOf(ws.id)} radius="xs" />
            <span className="min-w-0 truncate">{ws.name}</span>
          </li>
        ))}
      </ul>
    </section>
  );
}

function BlockerItem({
  blocker,
  onRetry,
  retrying,
  onNavigate,
}: {
  blocker: AccountDeletionBlocker;
  onRetry: () => void;
  retrying: boolean;
  onNavigate: () => void;
}) {
  const { t } = useT("settings");
  const ws = blocker.workspace;
  const link = (href: string, label: string) => (
    <AppLink
      key={href}
      href={href}
      onNavigateInPlace={onNavigate}
      className="font-medium text-foreground underline underline-offset-3 hover:text-brand"
    >
      {label}
    </AppLink>
  );

  let text: string;
  let actions: ReactNode = null;
  switch (blocker.kind) {
    case "sole_owner":
      if (!ws) {
        text = t(($) => $.account.delete.dialog.blocker.unknown);
        break;
      }
      text = t(($) => $.account.delete.dialog.blocker.sole_owner, { workspace: ws.name });
      actions = (
        <>
          {link(`${paths.workspace(ws.slug).settings()}?tab=members`, t(($) => $.account.delete.dialog.blocker.open_members))}
          {link(
            `${paths.workspace(ws.slug).settings()}?tab=workspace&section=delete`,
            t(($) => $.account.delete.dialog.blocker.open_delete_workspace),
          )}
        </>
      );
      break;
    case "billing_payer":
    case "subscription_active":
      if (!ws) {
        text = t(($) => $.account.delete.dialog.blocker.unknown);
        break;
      }
      text =
        blocker.kind === "billing_payer"
          ? t(($) => $.account.delete.dialog.blocker.billing_payer, { workspace: ws.name })
          : t(($) => $.account.delete.dialog.blocker.subscription_active, { workspace: ws.name });
      actions = link(
        `${paths.workspace(ws.slug).settings()}?tab=billing`,
        t(($) => $.account.delete.dialog.blocker.open_billing),
      );
      break;
    case "billing_check_failed":
      text = t(($) => $.account.delete.dialog.blocker.billing_check_failed);
      actions = (
        <Button type="button" variant="link" size="xs" className="h-auto px-0" onClick={onRetry} disabled={retrying}>
          {t(($) => $.account.delete.dialog.retry)}
        </Button>
      );
      break;
    default:
      text = t(($) => $.account.delete.dialog.blocker.unknown);
  }

  return (
    <li className="space-y-1 text-body">
      <p>{text}</p>
      {actions ? <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-caption">{actions}</div> : null}
    </li>
  );
}
