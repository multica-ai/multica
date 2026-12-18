"use client";

import { useState } from "react";
import { AlertTriangle, Loader2 } from "@multica/ui/icons";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import { Button } from "@multica/ui/components/ui/button";
import { copyText } from "@multica/ui/lib/clipboard";
import { api, ApiError } from "@multica/core/api";
import { useT } from "../i18n";

export interface CliRemoteAuthorizePageProps {
  email: string;
  /** PKCE S256 challenge from the URL `multica login --remote` printed. */
  codeChallenge: string;
  onSwitchAccount: () => void;
}

// An S256 challenge is an unpadded base64url SHA-256 digest: 43 characters.
const S256_CHALLENGE = /^[A-Za-z0-9_-]{43}$/;

// The server answers 410 Gone once a login through this link has succeeded.
const LINK_USED_STATUS = 410;

function LinkNotice({ title, description }: { title: string; description: string }) {
  return (
    <div className="flex min-h-svh items-center justify-center bg-background p-6">
      <Card className="w-full max-w-md shadow-floating">
        <CardHeader className="text-center">
          <div className="mx-auto mb-3">
            <MulticaIcon size={36} />
          </div>
          <CardTitle className="text-title-lg">{title}</CardTitle>
          <CardDescription>{description}</CardDescription>
        </CardHeader>
      </Card>
    </div>
  );
}

/**
 * Browser half of `multica login --remote` (MUL-11130): after an explicit
 * approval, mint a one-time code bound to the CLI's PKCE challenge and show it
 * for the user to paste into their terminal. The code is useless without the
 * verifier that never leaves that CLI, so a code seen by someone else cannot
 * sign them in. A link whose login already succeeded says so instead.
 */
export function CliRemoteAuthorizePage({
  email,
  codeChallenge,
  onSwitchAccount,
}: CliRemoteAuthorizePageProps) {
  const { t } = useT("auth");
  const [code, setCode] = useState<string | null>(null);
  const [expiresIn, setExpiresIn] = useState(0);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);
  const [linkUsed, setLinkUsed] = useState(false);

  if (!S256_CHALLENGE.test(codeChallenge)) {
    return (
      <LinkNotice
        title={t(($) => $.cli_remote.invalid_title)}
        description={t(($) => $.cli_remote.invalid_description)}
      />
    );
  }

  if (linkUsed) {
    return (
      <LinkNotice
        title={t(($) => $.cli_remote.used_title)}
        description={t(($) => $.cli_remote.used_description)}
      />
    );
  }

  const handleAuthorize = async () => {
    if (submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      const res = await api.createCliLoginCode(codeChallenge);
      if (!res.code) throw new Error(t(($) => $.cli_remote.authorize_failed));
      setCode(res.code);
      setExpiresIn(res.expires_in);
    } catch (err: unknown) {
      if (err instanceof ApiError && err.status === LINK_USED_STATUS) {
        setLinkUsed(true);
        return;
      }
      setError(
        err instanceof Error
          ? err.message
          : t(($) => $.cli_remote.authorize_failed),
      );
    } finally {
      setSubmitting(false);
    }
  };

  const handleCopy = () => {
    if (!code) return;
    void copyText(code).then((ok) => {
      setCopied(ok);
      setCopyFailed(!ok);
    });
  };

  return (
    <div className="flex min-h-svh flex-col items-center justify-center bg-background p-6">
      <Card className="w-full max-w-[424px] shadow-floating">
        <CardHeader className="items-center pb-2 text-center">
          <div className="mx-auto mb-3">
            <MulticaIcon size={40} />
          </div>
          <CardTitle className="text-title-lg">
            {code
              ? t(($) => $.cli_remote.code_title)
              : t(($) => $.cli_remote.title)}
          </CardTitle>
          <CardDescription className="text-label">
            {code ? (
              t(($) => $.cli_remote.code_description, {
                minutes: Math.max(1, Math.round(expiresIn / 60)),
              })
            ) : (
              <>
                {t(($) => $.cli_remote.signed_in_as, { email })}{" "}
                <button
                  type="button"
                  onClick={onSwitchAccount}
                  className="font-medium text-brand hover:underline"
                >
                  {t(($) => $.cli_remote.switch_account)}
                </button>
              </>
            )}
          </CardDescription>
        </CardHeader>

        <CardContent className="flex flex-col gap-4 pt-2">
          {code ? (
            <>
              <div className="flex items-center gap-2 rounded-lg border border-surface-border bg-muted px-3 py-2.5">
                <code
                  data-testid="cli-remote-code"
                  className="min-w-0 flex-1 select-all break-all font-mono text-body font-medium text-foreground"
                >
                  {code}
                </code>
                <button
                  type="button"
                  onClick={handleCopy}
                  aria-label={t(($) => $.cli_remote.copy)}
                  className="shrink-0 rounded-xs p-1 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                >
                  <CopyCheckIcon copied={copied} />
                </button>
              </div>
              {copyFailed ? (
                <p className="text-center text-caption text-destructive" role="alert">
                  {t(($) => $.cli_remote.copy_failed)}
                </p>
              ) : null}
              <p className="text-center text-caption text-muted-foreground">
                {t(($) => $.cli_remote.do_not_share)}
              </p>
            </>
          ) : (
            <>
              <div className="flex items-start gap-2 rounded-lg border border-warning/30 bg-warning/5 px-3 py-2.5 text-caption text-foreground">
                <AlertTriangle
                  className="mt-0.5 size-3.5 shrink-0 text-warning"
                  aria-hidden="true"
                />
                <span>{t(($) => $.cli_remote.phishing_warning)}</span>
              </div>

              {error ? (
                <p className="text-center text-caption text-destructive" role="alert">
                  {error}
                </p>
              ) : null}

              <Button
                type="button"
                size="lg"
                className="w-full"
                disabled={submitting}
                onClick={() => void handleAuthorize()}
              >
                {submitting ? (
                  <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
                ) : null}
                {submitting
                  ? t(($) => $.cli_remote.authorizing)
                  : t(($) => $.cli_remote.authorize)}
              </Button>
            </>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
