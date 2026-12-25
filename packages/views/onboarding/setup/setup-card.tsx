"use client";

import { useEffect, useState, type CSSProperties, type FormEvent, type ReactNode } from "react";
import { SETUP_DIALOG, useSessionPromptStore } from "@multica/core/session-prompt";
import { ArrowLeft, Check, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Kbd, KbdGlyph } from "@multica/ui/components/ui/kbd";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { DragStrip } from "../../platform";
import { useT } from "../../i18n";
import { OnboardingLogoutButton } from "../components/onboarding-logout-button";

/**
 * The window setup and joining a workspace happen in: one card in one centred
 * column. The card hangs from a fixed line, so its title stays put while steps
 * of different heights follow each other.
 */
export function SetupStage({
  step,
  onClose,
  children,
}: {
  /** Position among the setup steps; no dots without it. */
  step?: { index: number; count: number };
  /** Leaves setup for the app. Offered in place of signing out. */
  onClose?: () => void;
  children: ReactNode;
}) {
  const { t } = useT("onboarding");
  useEffect(() => {
    const { setDialogOpen } = useSessionPromptStore.getState();
    setDialogOpen(SETUP_DIALOG, true);
    return () => setDialogOpen(SETUP_DIALOG, false);
  }, []);
  return (
    <div className="flex min-h-full flex-1 flex-col bg-app-shell">
      <DragStrip />
      {onClose ? (
        <Button
          variant="ghost"
          size="sm"
          className="fixed top-8 right-8 z-50 text-muted-foreground"
          style={{ WebkitAppRegion: "no-drag" } as CSSProperties}
          onClick={onClose}
        >
          <X />
          {t(($) => $.setup.close)}
        </Button>
      ) : (
        <OnboardingLogoutButton />
      )}
      <main className="mx-auto w-full max-w-[488px] flex-1 px-6 pt-[clamp(1.5rem,14vh,9rem)] pb-8">{children}</main>
      <div className="flex h-14 shrink-0 justify-center gap-1.5" aria-hidden>
        {step &&
          Array.from({ length: step.count }, (_, i) => (
            <i key={i} className={cn("size-1.5 rounded-full", i === step.index ? "bg-foreground" : "bg-foreground/20")} />
          ))}
      </div>
    </div>
  );
}

export function SetupPanel({
  title,
  description,
  children,
  footer,
  onSubmit,
}: {
  title: string;
  description?: string;
  children?: ReactNode;
  footer?: ReactNode;
  /** Runs for Enter and for the footer's submit button. */
  onSubmit?: () => void;
}) {
  return (
    <form
      noValidate
      onSubmit={(event: FormEvent) => {
        event.preventDefault();
        onSubmit?.();
      }}
      className="rounded-page bg-page-canvas p-7 shadow-page ring-hairline ring-page-border"
    >
      <h1 className="text-title-lg font-semibold tracking-tight text-balance">{title}</h1>
      {description && <p className="mt-1.5 text-body text-pretty text-muted-foreground">{description}</p>}
      {children && <div className="mt-6">{children}</div>}
      {footer && <div className="mt-7 flex min-h-8 flex-wrap items-center gap-2">{footer}</div>}
    </form>
  );
}

export function SetupBack({ onClick, disabled }: { onClick?: () => void; disabled?: boolean }) {
  const { t } = useT("onboarding");
  if (!onClick) return null;
  return (
    <Button type="button" variant="ghost" className="-ml-3 text-muted-foreground" disabled={disabled} onClick={onClick}>
      <ArrowLeft />
      {t(($) => $.common.back)}
    </Button>
  );
}

/** The step's one primary action. Its label stays while it works, so it keeps its width. */
export function SetupSubmit({
  children,
  pending = false,
  disabled = false,
  autoFocus = false,
}: {
  children: ReactNode;
  pending?: boolean;
  disabled?: boolean;
  autoFocus?: boolean;
}) {
  return (
    <Button type="submit" className="ml-auto" disabled={disabled || pending} aria-busy={pending} autoFocus={autoFocus}>
      {children}
      <span className="flex w-5 justify-center" aria-hidden>
        {pending ? (
          <Spinner className="size-3.5" />
        ) : (
          <Kbd compact className="text-primary-foreground/70">
            <KbdGlyph name="enter" />
          </Kbd>
        )}
      </span>
    </Button>
  );
}

export function SetupWaiting({ children }: { children: ReactNode }) {
  return (
    <span role="status" className="ml-auto flex items-center gap-2 text-label text-muted-foreground">
      <Spinner aria-hidden className="size-3.5" />
      {children}
    </span>
  );
}

export function SetupError({ children }: { children?: ReactNode }) {
  return children ? (
    <p role="alert" className="mt-3 text-caption text-destructive">
      {children}
    </p>
  ) : null;
}

export function SetupHint({ children }: { children: ReactNode }) {
  return <p className="mt-3 text-caption text-pretty text-muted-foreground">{children}</p>;
}

export function SetupRows({ children }: { children: ReactNode }) {
  return <ul className="divide-y divide-border rounded-xl border border-border">{children}</ul>;
}

export function SetupRow({
  icon,
  name,
  detail,
  action,
}: {
  icon: ReactNode;
  name: string;
  detail: string;
  action?: ReactNode;
}) {
  return (
    <li className="flex min-h-16 items-center gap-3 px-4 py-2.5">
      <span className="flex size-6 shrink-0 items-center justify-center text-foreground [&_svg]:size-5">{icon}</span>
      <div className="min-w-0 flex-1">
        <div className="truncate text-body font-medium">{name}</div>
        <div className="text-caption text-pretty text-muted-foreground">{detail}</div>
      </div>
      {action && <div className="flex shrink-0 items-center">{action}</div>}
    </li>
  );
}

export const SetupSelected = ({ label }: { label: string }) => <Check aria-label={label} className="size-4 text-foreground" />;

export function SetupCommand({ children }: { children: string }) {
  const { t } = useT("onboarding");
  const [copied, setCopied] = useState(false);
  return (
    <div className="flex min-h-9 items-center gap-2 rounded-md bg-muted py-1.5 pr-1.5 pl-3 font-mono text-caption">
      <code className="min-w-0 flex-1 break-all">{children}</code>
      <button
        type="button"
        aria-label={t(($) => $.cli_install.copy_aria)}
        className="shrink-0 rounded-xs p-1 text-muted-foreground transition-colors hover:text-foreground"
        onClick={() => {
          void copyText(children).then((ok) => {
            if (!ok) return;
            setCopied(true);
            setTimeout(() => setCopied(false), 2000);
          });
        }}
      >
        <CopyCheckIcon copied={copied} />
      </button>
    </div>
  );
}
