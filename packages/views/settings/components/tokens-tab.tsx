"use client";

import { useEffect, useRef, useState, useCallback } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { QRCode } from "react-qr-code";
import { ChevronRight, Trash2, Info } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { useReducedMotion } from "@multica/core/appearance";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import type { PersonalAccessToken } from "@multica/core/types";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
} from "@multica/ui/components/ui/select";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { copyText } from "@multica/ui/lib/clipboard";
import { UI_CLIP_UNTIL_SETTLED, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useLocale, useT } from "../../i18n";
import { PanelDisclosure } from "../../layout/panel-nav";
import {
  SettingsSection,
  SettingsSkeleton,
  SettingsSkeletonControl,
  SettingsSkeletonRow,
  SettingsTab,
} from "./settings-layout";

const EXPIRY_KEYS = ["30", "90", "365", "never"] as const;

export function isMcpOnlyToken(token: Pick<PersonalAccessToken, "scopes">): boolean {
  const scopes = token.scopes;
  return Array.isArray(scopes) && scopes.length > 0 && !scopes.includes("full");
}

interface RevealedToken {
  id: string;
  value: string;
}

function TokenRevealPanel({
  value,
  tokenCopied,
  commandCopied,
  storedConfirmed,
  onCopyToken,
  onCopyCommand,
  onStoredConfirmedChange,
  onDone,
  onUnmount,
}: {
  value: string;
  tokenCopied: boolean;
  commandCopied: boolean;
  storedConfirmed: boolean;
  onCopyToken: () => void;
  onCopyCommand: () => void;
  onStoredConfirmedChange: (checked: boolean) => void;
  onDone: () => void;
  onUnmount: () => void;
}) {
  const { t } = useT("settings");
  const user = useAuthStore((st) => st.user);
  // Snapshot the plaintext on mount so the 150ms collapse exit never flashes
  // an empty string, and release the parent ref once PanelDisclosure unmounts.
  const [plaintext] = useState(value);
  // The QR encodes the account the token belongs to plus the secret itself,
  // so a scanner can confirm the account without a follow-up lookup.
  const qrPayload =
    user?.email != null ? JSON.stringify({ username: user.email, token: plaintext }) : null;
  const onUnmountRef = useRef(onUnmount);
  onUnmountRef.current = onUnmount;
  useEffect(() => () => onUnmountRef.current(), []);

  return (
    <div
      data-slot="token-reveal-panel"
      className="space-y-3 border-t border-surface-border px-4 pt-3"
    >
      <Alert>
        <Info />
        <AlertDescription>
          {t(($) => $.tokens.created_dialog.warning_prefix)}
          <span className="font-medium text-foreground">
            {t(($) => $.tokens.created_dialog.warning_emphasis)}
          </span>
          {t(($) => $.tokens.created_dialog.warning_suffix)}
        </AlertDescription>
      </Alert>

      {qrPayload !== null ? (
        <div
          data-slot="token-qr-code"
          className="inline-flex w-fit flex-col items-center gap-2 rounded-md border bg-white p-3"
        >
          <QRCode value={qrPayload} size={168} level="M" />
          <p className="max-w-[168px] text-center text-caption text-muted-foreground">
            {t(($) => $.tokens.created_dialog.qr_hint, { account: user?.email ?? "" })}
          </p>
        </div>
      ) : null}

      <div className="flex min-w-0 items-center gap-2">
        <code
          data-slot="token-plaintext"
          className={cn(
            "min-w-0 flex-1 truncate rounded-md border bg-muted/50 px-3 py-2 font-mono text-body select-all transition-[border-color,background-color] duration-150 ease-ui-out motion-reduce:transition-none",
            tokenCopied && "border-success/50 bg-success/5",
          )}
        >
          {plaintext}
        </code>
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                type="button"
                variant="outline"
                size="icon"
                onClick={onCopyToken}
                aria-label={t(($) => $.tokens.created_dialog.copy_tooltip)}
              >
                <CopyCheckIcon copied={tokenCopied} className="size-4" />
              </Button>
            }
          />
          <TooltipContent>{t(($) => $.tokens.created_dialog.copy_tooltip)}</TooltipContent>
        </Tooltip>
      </div>

      <div className="min-w-0 space-y-1.5">
        <p className="text-caption text-muted-foreground">
          {t(($) => $.tokens.created_dialog.cli_hint)}
        </p>
        <div className="flex min-w-0 items-center gap-2">
          <code
            data-slot="token-cli-command"
            className={cn(
              "min-w-0 flex-1 truncate rounded-md border bg-muted/50 px-3 py-2 font-mono text-body select-all transition-[border-color,background-color] duration-150 ease-ui-out motion-reduce:transition-none",
              commandCopied && "border-success/50 bg-success/5",
            )}
          >
            {`multica login --token ${plaintext}`}
          </code>
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  onClick={onCopyCommand}
                  aria-label={t(($) => $.tokens.created_dialog.copy_command_tooltip)}
                >
                  <CopyCheckIcon copied={commandCopied} className="size-4" />
                </Button>
              }
            />
            <TooltipContent>{t(($) => $.tokens.created_dialog.copy_command_tooltip)}</TooltipContent>
          </Tooltip>
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
        <label className="flex cursor-pointer items-center gap-2 text-body">
          <Checkbox
            checked={storedConfirmed}
            onCheckedChange={(v) => onStoredConfirmedChange(v === true)}
          />
          {t(($) => $.tokens.created_dialog.confirm_stored)}
        </label>
        <Button type="button" size="sm" disabled={!storedConfirmed} onClick={onDone}>
          {t(($) => $.tokens.created_dialog.done)}
        </Button>
      </div>
    </div>
  );
}

function TokenRow({
  token,
  locale,
  reduceMotion,
  revoking,
  revealedValue,
  tokenCopied,
  commandCopied,
  storedConfirmed,
  onCopyToken,
  onCopyCommand,
  onStoredConfirmedChange,
  onDoneReveal,
  onRequestRevoke,
}: {
  token: PersonalAccessToken;
  locale: string;
  reduceMotion: boolean;
  revoking: boolean;
  revealedValue: string | null;
  tokenCopied: boolean;
  commandCopied: boolean;
  storedConfirmed: boolean;
  onCopyToken: () => void;
  onCopyCommand: () => void;
  onStoredConfirmedChange: (checked: boolean) => void;
  onDoneReveal: () => void;
  onRequestRevoke: (id: string) => void;
}) {
  const { t } = useT("settings");
  const isPresent = useIsPresent();
  const isRevealed = revealedValue !== null;
  const lastRevealedRef = useRef<string | null>(null);
  if (revealedValue !== null) {
    lastRevealedRef.current = revealedValue;
  }
  const panelValue = revealedValue ?? lastRevealedRef.current;

  return (
    <motion.div
      data-slot="token-row"
      data-revealed={isRevealed ? "true" : undefined}
      inert={!isPresent}
      initial={reduceMotion ? false : { opacity: 0, height: 0, y: -4, overflow: "hidden" }}
      animate={{
        opacity: 1,
        height: "auto",
        y: 0,
        transition: reduceMotion
          ? { duration: 0 }
          : { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
        ...UI_CLIP_UNTIL_SETTLED,
      }}
      exit={
        reduceMotion
          ? { opacity: 0, transition: { duration: 0 } }
          : {
              opacity: 0,
              height: 0,
              overflow: "hidden",
              transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
            }
      }
      className={cn("pb-2", !isPresent && "pointer-events-none")}
    >
      <Card
        className={cn(
          "group transition-[border-color,box-shadow] duration-150 ease-ui-out motion-reduce:transition-none",
          isRevealed && "border-foreground/20",
        )}
      >
        <CardContent className="flex items-center gap-3">
          <div className="min-w-0 flex-1">
            <div className="truncate text-body font-medium">{token.name}</div>
            <div className="text-caption text-muted-foreground">
              {t(($) => $.tokens.metadata_prefix, {
                prefix: token.token_prefix,
                created: new Date(token.created_at).toLocaleDateString(locale),
                lastUsed: token.last_used_at
                  ? t(($) => $.tokens.last_used_with_date, {
                      date: new Date(token.last_used_at).toLocaleDateString(locale),
                    })
                  : t(($) => $.tokens.last_used_never),
              })}
              {token.expires_at &&
                t(($) => $.tokens.expires_with_date, {
                  date: new Date(token.expires_at).toLocaleDateString(locale),
                })}
            </div>
          </div>

          {!isRevealed ? (
            <div
              data-slot="token-revoke-action"
              className="shrink-0 transition-[opacity,translate] duration-150 ease-ui-out [@media(hover:hover)]:translate-x-1 [@media(hover:hover)]:opacity-0 group-hover:translate-x-0 group-hover:opacity-100 group-focus-within:translate-x-0 group-focus-within:opacity-100 motion-reduce:translate-x-0 motion-reduce:transition-none"
            >
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
                onClick={() => onRequestRevoke(token.id)}
                disabled={revoking}
                aria-label={t(($) => $.tokens.revoke_aria, { name: token.name })}
              >
                <Trash2 className="size-3.5" aria-hidden="true" />
                <span>{t(($) => $.tokens.revoke_tooltip)}</span>
              </Button>
            </div>
          ) : null}
        </CardContent>

        <PanelDisclosure open={isRevealed}>
          {panelValue !== null ? (
            <TokenRevealPanel
              value={panelValue}
              tokenCopied={tokenCopied}
              commandCopied={commandCopied}
              storedConfirmed={storedConfirmed}
              onCopyToken={onCopyToken}
              onCopyCommand={onCopyCommand}
              onStoredConfirmedChange={onStoredConfirmedChange}
              onDone={onDoneReveal}
              onUnmount={() => {
                lastRevealedRef.current = null;
              }}
            />
          ) : null}
        </PanelDisclosure>
      </Card>
    </motion.div>
  );
}

export function TokensTab({ embedded = false }: { embedded?: boolean } = {}) {
  const { t } = useT("settings");
  const locale = useLocale();
  const reduceMotion = useReducedMotion();
  const expiryItems = EXPIRY_KEYS.map((value) => ({
    value,
    label: t(($) => $.tokens.expiry[value]),
  }));
  const [tokens, setTokens] = useState<PersonalAccessToken[]>([]);
  const [tokenName, setTokenName] = useState("");
  const [tokenExpiry, setTokenExpiry] = useState("90");
  const [tokenCreating, setTokenCreating] = useState(false);
  const [revealedToken, setRevealedToken] = useState<RevealedToken | null>(null);
  const [tokenCopied, setTokenCopied] = useState(false);
  const [commandCopied, setCommandCopied] = useState(false);
  const [storedConfirmed, setStoredConfirmed] = useState(false);
  const [tokenRevoking, setTokenRevoking] = useState<string | null>(null);
  const [revokeConfirmId, setRevokeConfirmId] = useState<string | null>(null);
  const [tokensLoading, setTokensLoading] = useState(true);
  const [tokensLoadFailed, setTokensLoadFailed] = useState(false);

  const tokenCopiedTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const commandCopiedTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearCopyTimers = useCallback(() => {
    if (tokenCopiedTimerRef.current !== null) {
      clearTimeout(tokenCopiedTimerRef.current);
      tokenCopiedTimerRef.current = null;
    }
    if (commandCopiedTimerRef.current !== null) {
      clearTimeout(commandCopiedTimerRef.current);
      commandCopiedTimerRef.current = null;
    }
  }, []);

  useEffect(() => clearCopyTimers, [clearCopyTimers]);

  const loadTokens = useCallback(async () => {
    try {
      const list = await api.listPersonalAccessTokens();
      setTokens(list.filter((item) => !isMcpOnlyToken(item)));
      setTokensLoadFailed(false);
    } catch (e) {
      setTokensLoadFailed(true);
      toast.error(e instanceof Error ? e.message : t(($) => $.tokens.toast_load_failed));
    } finally {
      setTokensLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void loadTokens();
  }, [loadTokens]);

  const dismissRevealedToken = useCallback(() => {
    clearCopyTimers();
    setRevealedToken(null);
    setTokenCopied(false);
    setCommandCopied(false);
    setStoredConfirmed(false);
  }, [clearCopyTimers]);

  const handleCreateToken = async () => {
    if (tokenCreating || !tokenName.trim()) return;
    setTokenCreating(true);
    try {
      const expiresInDays = tokenExpiry === "never" ? undefined : Number(tokenExpiry);
      const result = await api.createPersonalAccessToken({
        name: tokenName,
        expires_in_days: expiresInDays,
      });
      const createdRecord: PersonalAccessToken = {
        id: result.id,
        name: result.name,
        token_prefix: result.token_prefix,
        expires_at: result.expires_at,
        last_used_at: result.last_used_at,
        created_at: result.created_at,
      };
      clearCopyTimers();
      setTokenCopied(false);
      setCommandCopied(false);
      setStoredConfirmed(false);
      setRevealedToken({ id: result.id, value: result.token });
      setTokens((prev) => [createdRecord, ...prev.filter((item) => item.id !== result.id)]);
      setTokenName("");
      setTokenExpiry("90");
      await loadTokens();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.tokens.toast_create_failed));
    } finally {
      setTokenCreating(false);
    }
  };

  const handleRevokeToken = async (id: string) => {
    setTokenRevoking(id);
    try {
      await api.revokePersonalAccessToken(id);
      if (revealedToken?.id === id) {
        dismissRevealedToken();
      }
      setTokens((prev) => prev.filter((item) => item.id !== id));
      await loadTokens();
      toast.success(t(($) => $.tokens.toast_revoked));
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.tokens.toast_revoke_failed));
    } finally {
      setTokenRevoking(null);
    }
  };

  const handleCopyToken = async () => {
    if (!revealedToken) return;
    if (await copyText(revealedToken.value)) {
      if (tokenCopiedTimerRef.current !== null) clearTimeout(tokenCopiedTimerRef.current);
      setTokenCopied(true);
      tokenCopiedTimerRef.current = setTimeout(() => {
        tokenCopiedTimerRef.current = null;
        setTokenCopied(false);
      }, 2000);
    }
  };

  const handleCopyCommand = async () => {
    if (!revealedToken) return;
    if (await copyText(`multica login --token ${revealedToken.value}`)) {
      if (commandCopiedTimerRef.current !== null) clearTimeout(commandCopiedTimerRef.current);
      setCommandCopied(true);
      commandCopiedTimerRef.current = setTimeout(() => {
        commandCopiedTimerRef.current = null;
        setCommandCopied(false);
      }, 2000);
    }
  };

  const content = (
    <div className="space-y-4">
      <SettingsSection description={t(($) => $.tokens.security_note)} anchor="tokens">
        <Card className="py-0 shadow-surface">
          <CardContent className="space-y-2.5 px-4 py-3">
            <form
              className="grid gap-2 sm:grid-cols-[1fr_120px_auto]"
              onSubmit={(e) => {
                e.preventDefault();
                void handleCreateToken();
              }}
            >
              <Input
                type="text"
                name="token-name"
                autoComplete="off"
                aria-label={t(($) => $.tokens.name_placeholder)}
                value={tokenName}
                onChange={(e) => setTokenName(e.target.value)}
                placeholder={t(($) => $.tokens.name_placeholder)}
              />
              <Select
                items={expiryItems}
                value={tokenExpiry}
                onValueChange={(v) => {
                  if (v) setTokenExpiry(v);
                }}
              >
                <SelectTrigger size="sm" aria-label={t(($) => $.tokens.title)}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {expiryItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button type="submit" size="sm" className="h-8" disabled={tokenCreating || !tokenName.trim()}>
                {tokenCreating ? t(($) => $.tokens.creating) : t(($) => $.tokens.create)}
              </Button>
            </form>
            <Collapsible>
              <CollapsibleTrigger className="group inline-flex cursor-pointer items-center gap-1 rounded-sm text-caption text-muted-foreground transition-colors duration-100 ease-ui-out hover:text-foreground outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring motion-reduce:transition-none">
                <ChevronRight
                  aria-hidden="true"
                  className="size-3 shrink-0 transition-transform duration-200 ease-ui-out group-aria-expanded:rotate-90 motion-reduce:transition-none"
                />
                <span>{t(($) => $.tokens.usage_help)}</span>
              </CollapsibleTrigger>
              <CollapsibleContent>
                <p className="pt-1.5 pl-4 text-caption text-muted-foreground">
                  {t(($) => $.tokens.description)}
                </p>
              </CollapsibleContent>
            </Collapsible>
          </CardContent>
        </Card>

        {tokensLoading ? (
          <SettingsSkeleton label={t(($) => $.tokens.title)}>
            {Array.from({ length: 2 }).map((_, i) => (
              <SettingsSkeletonRow
                key={i}
                title={<Skeleton className="h-3.5 w-32 rounded-full" />}
                description={<Skeleton className="h-2.5 w-48 rounded-full" />}
                control={<SettingsSkeletonControl kind="button" className="w-16" />}
              />
            ))}
          </SettingsSkeleton>
        ) : tokens.length === 0 ? (
          <Card>
            <CardContent>
              <p className="text-caption text-muted-foreground">
                {tokensLoadFailed ? t(($) => $.tokens.load_failed) : t(($) => $.tokens.empty)}
              </p>
            </CardContent>
          </Card>
        ) : (
          <div className="-mb-2" data-slot="tokens-list">
            <AnimatePresence initial={false}>
              {tokens.map((token) => (
                <TokenRow
                  key={token.id}
                  token={token}
                  locale={locale}
                  reduceMotion={reduceMotion}
                  revoking={tokenRevoking === token.id}
                  revealedValue={revealedToken?.id === token.id ? revealedToken.value : null}
                  tokenCopied={tokenCopied}
                  commandCopied={commandCopied}
                  storedConfirmed={storedConfirmed}
                  onCopyToken={() => void handleCopyToken()}
                  onCopyCommand={() => void handleCopyCommand()}
                  onStoredConfirmedChange={setStoredConfirmed}
                  onDoneReveal={dismissRevealedToken}
                  onRequestRevoke={setRevokeConfirmId}
                />
              ))}
            </AnimatePresence>
          </div>
        )}
      </SettingsSection>

      <AlertDialog
        open={!!revokeConfirmId}
        onOpenChange={(v) => {
          if (!v) setRevokeConfirmId(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.tokens.revoke_dialog.title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.tokens.revoke_dialog.description)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.tokens.revoke_dialog.cancel)}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={async () => {
                if (revokeConfirmId) await handleRevokeToken(revokeConfirmId);
                setRevokeConfirmId(null);
              }}
            >
              {t(($) => $.tokens.revoke_dialog.confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );

  if (embedded) return content;

  return (
    <SettingsTab title={t(($) => $.tokens.title)} description={t(($) => $.tokens.purpose)} scope="account">
      {content}
    </SettingsTab>
  );
}
