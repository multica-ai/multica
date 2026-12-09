"use client";

import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { toast } from "sonner";
import {
  accountDeletionPreflightOptions,
  classifyAccountDeletionError,
  useDeleteAccount,
  useSendAccountDeletionCode,
} from "@multica/core/account-deletion";
import { useReducedMotion } from "@multica/core/appearance";
import { useAuthStore } from "@multica/core/auth";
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
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useLogout } from "../../auth";
import { useLocale, useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { WorkspaceAvatar } from "../../workspace/workspace-avatar";

const CODE_LENGTH = 6;
const RESEND_SECONDS = 60;
const VERIFY_FORM_ID = "delete-account-verify";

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
 * this dialog is gone by the time the server answers. While the request is in
 * flight the dialog cannot be dismissed.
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
  const deleteAccount = useDeleteAccount();
  const deleting = deleteAccount.isPending;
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
        {/* Mounted with the popup, so the preflight is read only while it is
            open and stays on screen through the exit animation. */}
        <DeleteAccountFlow deleteAccount={deleteAccount} onClose={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}

function DeleteAccountFlow({
  deleteAccount,
  onClose,
}: {
  deleteAccount: ReturnType<typeof useDeleteAccount>;
  onClose: () => void;
}) {
  const { t } = useT("settings");
  const locale = useLocale();
  const logout = useLogout();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const preflightQuery = useQuery({ ...accountDeletionPreflightOptions(userId), enabled: !!userId });
  const sendCode = useSendAccountDeletionCode();
  const deleting = deleteAccount.isPending;

  const [step, setStep] = useState<Step>("review");
  // The step whose content is on screen: the footer switches with it, not
  // while the previous step is still fading out.
  const [shownStep, setShownStep] = useState<Step>("review");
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
  // Only a list that is on screen can be confirmed: not one being re-read,
  // not a stale one kept after the re-read failed (the review hides it), and
  // not after Continue was already pressed. While the review fades out its
  // footer is still there, and a second click would snapshot whatever list
  // the cache holds by then, which the fading review never showed.
  const canConfirm =
    step === "review" && !!preflight?.can_delete && !preflightQuery.isFetching && !preflightQuery.isError;

  const continueToVerify = () => {
    if (!preflight || !canConfirm) return;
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
    sendCode.mutateAsync({ userId, email: email.trim() }).then(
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
    const requester = userId;
    deleteAccount
      .mutateAsync({ userId: requester, email: email.trim(), code, workspace_ids_to_delete: confirmedIds })
      .then(
        () => {
          // The answer is about the account that asked. If someone else has
          // signed in since, it is not theirs to act on.
          const current = useAuthStore.getState().user?.id;
          if (current && current !== requester) return;
          toast.success(t(($) => $.account.delete.toast_deleted));
          // Also when another request's 401 already ended the session: an
          // expiry keeps Desktop's daemon and its token, a deleted account
          // keeps neither, and the sign-in page should not say "expired".
          logout();
        },
        (err: unknown) => handleFailure(err, "delete"),
      );
  };

  return (
    <>
      <DialogHeader>
        <DialogTitle>{t(($) => $.account.delete.dialog.title)}</DialogTitle>
        <DialogDescription>{t(($) => $.account.delete.dialog.description)}</DialogDescription>
      </DialogHeader>

      <StepBody step={step} onShown={setShownStep}>
        {step === "review" ? (
          <ReviewBody
            preflight={preflight}
            isPending={preflightQuery.isPending}
            isError={preflightQuery.isError}
            isFetching={preflightQuery.isFetching}
            onRetry={() => void preflightQuery.refetch()}
            listChanged={listChanged}
            onNavigate={onClose}
          />
        ) : (
          <form
            id={VERIFY_FORM_ID}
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
                  {sendCode.isPending ? <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" aria-hidden="true" /> : null}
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
          </form>
        )}
      </StepBody>

      <DialogFooter>
        {/* Keyed so a step's buttons replace the other step's instead of
            morphing their colors into each other. */}
        {shownStep === "review" ? (
          <>
            <Button key="cancel" type="button" variant="outline" onClick={onClose}>
              {t(($) => $.account.delete.dialog.cancel)}
            </Button>
            <Button
              key="continue"
              type="button"
              onClick={continueToVerify}
              disabled={!canConfirm}
            >
              {t(($) => $.account.delete.dialog.continue)}
            </Button>
          </>
        ) : (
          <>
            <Button
              key="back"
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
              key="submit"
              type="submit"
              form={VERIFY_FORM_ID}
              variant="destructive"
              disabled={!canSubmit}
              aria-busy={deleting || undefined}
            >
              {deleting ? <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" aria-hidden="true" /> : null}
              {deleting
                ? t(($) => $.account.delete.dialog.deleting)
                : t(($) => $.account.delete.dialog.submit)}
            </Button>
          </>
        )}
      </DialogFooter>
    </>
  );
}

/**
 * The dialog body. Switching steps fades the old one out and the new one in,
 * and the body eases to each new height (a step switch, the preflight
 * arriving, an inline error), so the centered dialog never jumps. It clips
 * only while the height moves, keeping focus rings whole at rest.
 */
function StepBody({
  step,
  onShown,
  children,
}: {
  step: Step;
  onShown: (step: Step) => void;
  children: ReactNode;
}) {
  const reduceMotion = useReducedMotion();
  const innerRef = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState<number | "auto">("auto");
  const [resizing, setResizing] = useState(false);

  useLayoutEffect(() => {
    const inner = innerRef.current;
    if (!inner) return;
    const observer = new ResizeObserver(() => setHeight(inner.offsetHeight));
    observer.observe(inner);
    return () => observer.disconnect();
  }, [reduceMotion]);

  useLayoutEffect(() => {
    if (reduceMotion) onShown(step);
  }, [reduceMotion, step, onShown]);

  if (reduceMotion) return <div data-delete-account-body>{children}</div>;
  return (
    <motion.div
      data-delete-account-body
      initial={false}
      animate={{ height }}
      transition={{ duration: UI_MOTION_DURATION.standard, ease: UI_EASE_OUT }}
      onAnimationStart={() => setResizing(true)}
      onAnimationComplete={() => setResizing(false)}
      className={cn(resizing && "overflow-hidden")}
    >
      <div ref={innerRef}>
        <AnimatePresence mode="wait" initial={false}>
          <StepPane key={step} step={step} onShown={onShown}>
            {children}
          </StepPane>
        </AnimatePresence>
      </div>
    </motion.div>
  );
}

function StepPane({
  step,
  onShown,
  children,
}: {
  step: Step;
  onShown: (step: Step) => void;
  children: ReactNode;
}) {
  // The step on its way out takes no clicks and no focus.
  const isPresent = useIsPresent();
  // Mounts once the previous step has faded out.
  useLayoutEffect(() => onShown(step), [onShown, step]);
  return (
    <motion.div
      inert={!isPresent}
      initial={{ opacity: 0 }}
      animate={{ opacity: 1, transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT } }}
      exit={{ opacity: 0, transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN } }}
    >
      {children}
    </motion.div>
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
        <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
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
  // Every action reads the same, whether it opens a page or runs the check again.
  const actionClassName = "font-medium text-foreground underline underline-offset-3 hover:text-brand";
  const link = (href: string, label: string) => (
    <AppLink key={href} href={href} onNavigateInPlace={onNavigate} className={actionClassName}>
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
      // The payer of a workspace that is gone, or that they left: there is
      // no settings page to send them to, so support cancels it by its ID.
      if (!ws || !ws.slug || !ws.role) {
        text = t(($) => $.account.delete.dialog.blocker.billing_payer_unavailable);
        actions = ws ? (
          <span className="text-muted-foreground">
            {t(($) => $.account.delete.dialog.blocker.workspace_id)}{" "}
            <code className="rounded-xs bg-muted px-1 py-0.5 font-mono text-caption text-foreground select-all">
              {ws.id}
            </code>
          </span>
        ) : null;
        break;
      }
      text = t(($) => $.account.delete.dialog.blocker.billing_payer, { workspace: ws.name });
      actions = link(
        `${paths.workspace(ws.slug).settings()}?tab=billing`,
        t(($) => $.account.delete.dialog.blocker.open_billing),
      );
      break;
    case "subscription_active":
      if (!ws) {
        text = t(($) => $.account.delete.dialog.blocker.unknown);
        break;
      }
      text = t(($) => $.account.delete.dialog.blocker.subscription_active, { workspace: ws.name });
      actions = link(
        `${paths.workspace(ws.slug).settings()}?tab=billing`,
        t(($) => $.account.delete.dialog.blocker.open_billing),
      );
      break;
    case "billing_check_failed":
      text = t(($) => $.account.delete.dialog.blocker.billing_check_failed);
      actions = (
        <Button
          type="button"
          variant="link"
          size="xs"
          className={cn("h-auto px-0", actionClassName)}
          onClick={onRetry}
          disabled={retrying}
        >
          {t(($) => $.account.delete.dialog.blocker.check_again)}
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
