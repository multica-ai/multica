"use client";

// qq-channel-authorization.tsx — the QR half of connecting a QQ official bot.
//
// The platform's official bind-task flow issues a short-lived task_id, the
// dialog renders the QR locally, and the server polls q.qq.com until the
// scanner authorizes a bot. The AppSecret comes back encrypted with a key that
// never leaves the server. Manual AppID/AppSecret entry stays available.

import { useCallback, useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { QRCode } from "react-qr-code";
import { RefreshCw } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { DialogFooter } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { api, ApiError } from "@multica/core/api";
import { qqKeys } from "@multica/core/qq";
import { useT } from "../../i18n";

type QQScanError =
  | "expired"
  | "session_lost"
  | "forbidden"
  | "installation_conflict"
  | "credentials_rejected"
  | "credentials_unverifiable"
  | "decrypt_failed"
  | "portal_unavailable"
  | "internal_error";

const SCAN_ERROR_REASONS: readonly string[] = [
  "expired",
  "session_lost",
  "forbidden",
  "installation_conflict",
  "credentials_rejected",
  "credentials_unverifiable",
  "decrypt_failed",
  "portal_unavailable",
  "internal_error",
];

function isScanError(reason: string | null): reason is QQScanError {
  return reason !== null && SCAN_ERROR_REASONS.includes(reason);
}

export function QQChannelAuthorization({
  wsId,
  agentId,
  onClose,
}: {
  wsId: string;
  agentId: string;
  onClose: () => void;
}) {
  const { t } = useT("settings");
  const qc = useQueryClient();
  const [session, setSession] = useState<null | {
    sessionId: string;
    qrCodeURL: string;
    pollIntervalSeconds: number;
  }>(null);
  const [status, setStatus] = useState<"pending" | "success" | "error">(
    "pending",
  );
  const [errorReason, setErrorReason] = useState<string | null>(null);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [webhookURL, setWebhookURL] = useState<string | null>(null);
  const [beginning, setBeginning] = useState(false);
  const closedRef = useRef(false);

  const beginSession = useCallback(async () => {
    setBeginning(true);
    setStatus("pending");
    setErrorReason(null);
    setErrorMessage(null);
    setWebhookURL(null);
    setSession(null);
    try {
      const res = await api.beginQQScan(wsId, agentId);
      if (closedRef.current) return;
      if (!res.session_id || !res.qr_code_url) {
        setStatus("error");
        setErrorReason("internal_error");
        return;
      }
      setSession({
        sessionId: res.session_id,
        qrCodeURL: res.qr_code_url,
        pollIntervalSeconds: res.poll_interval_seconds,
      });
    } catch (e) {
      if (closedRef.current) return;
      setStatus("error");
      setErrorReason(
        e instanceof ApiError && e.status === 503
          ? "portal_unavailable"
          : "internal_error",
      );
      setErrorMessage(e instanceof Error ? e.message : null);
    } finally {
      if (!closedRef.current) setBeginning(false);
    }
  }, [wsId, agentId]);

  useEffect(() => {
    closedRef.current = false;
    void beginSession();
    return () => {
      closedRef.current = true;
    };
  }, [beginSession]);

  useEffect(() => {
    if (!session || status !== "pending") return;
    const intervalMs = Math.max(2000, session.pollIntervalSeconds * 1000);
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;

    const poll = async () => {
      if (cancelled) return;
      try {
        const res = await api.getQQScanStatus(wsId, agentId, session.sessionId);
        if (cancelled) return;
        if (res.status === "success") {
          setStatus("success");
          setWebhookURL(res.webhook_url ?? "");
          await qc.invalidateQueries({ queryKey: qqKeys.installations(wsId) });
          toast.success(t(($) => $.channels.connect_success));
          return;
        }
        if (res.status === "expired") {
          setStatus("error");
          setErrorReason("expired");
          return;
        }
        if (res.status === "error") {
          setStatus("error");
          setErrorReason(res.error_reason ?? "internal_error");
          setErrorMessage(res.error_message ?? null);
          return;
        }
        timer = setTimeout(poll, intervalMs);
      } catch (e) {
        if (cancelled) return;
        if (e instanceof ApiError) {
          if (e.status === 404) {
            setStatus("error");
            setErrorReason("session_lost");
            return;
          }
          if (e.status === 401 || e.status === 403) {
            setStatus("error");
            setErrorReason("forbidden");
            return;
          }
          if (e.status === 503) {
            setStatus("error");
            setErrorReason("portal_unavailable");
            return;
          }
        }
        timer = setTimeout(poll, intervalMs);
      }
    };

    timer = setTimeout(poll, intervalMs);
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
    };
  }, [session, status, wsId, agentId, qc, t]);

  const errorText = isScanError(errorReason)
    ? {
        expired: t(($) => $.qq.scan_error_expired),
        session_lost: t(($) => $.qq.scan_error_session_lost),
        forbidden: t(($) => $.qq.scan_error_forbidden),
        installation_conflict: t(($) => $.qq.scan_error_installation_conflict),
        credentials_rejected: t(($) => $.qq.scan_error_credentials_rejected),
        credentials_unverifiable: t(
          ($) => $.qq.scan_error_credentials_unverifiable,
        ),
        decrypt_failed: t(($) => $.qq.scan_error_decrypt_failed),
        portal_unavailable: t(($) => $.qq.scan_error_portal_unavailable),
        internal_error: t(($) => $.qq.scan_error_internal),
      }[errorReason]
    : t(($) => $.qq.scan_error_internal);

  return (
    <>
      <div className="flex flex-col items-center gap-4 py-2">
        {(beginning || !session) && status !== "error" ? (
          <p className="text-body text-muted-foreground">
            {t(($) => $.qq.scan_starting)}
          </p>
        ) : null}

        {session && status === "pending" ? (
          <>
            <div className="rounded-md border bg-white p-3">
              <QRCode value={session.qrCodeURL} size={192} />
            </div>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.qq.scan_instructions)}
            </p>
            <a
              href={session.qrCodeURL}
              target="_blank"
              rel="noopener noreferrer"
              className="text-caption underline text-muted-foreground"
            >
              {t(($) => $.qq.scan_open_link)}
            </a>
          </>
        ) : null}

        {status === "success" ? (
          <div className="w-full space-y-3">
            <p className="text-body font-medium text-center">
              {t(($) => $.channels.connect_success)}
            </p>
            <p className="text-body">{t(($) => $.qq.webhook_title)}</p>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.qq.webhook_description)}
            </p>
            <Input
              readOnly
              value={webhookURL ?? ""}
              placeholder={t(($) => $.qq.webhook_url_unavailable)}
              aria-label={t(($) => $.qq.webhook_url_label)}
              onFocus={(event) => event.currentTarget.select()}
              className="font-mono text-caption"
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.qq.webhook_events)}
            </p>
          </div>
        ) : null}

        {status === "error" ? (
          <div className="space-y-2 text-center">
            <p className="text-body font-medium text-destructive">{errorText}</p>
            {errorMessage ? (
              <p className="text-micro text-muted-foreground break-all">
                {errorMessage}
              </p>
            ) : null}
          </div>
        ) : null}
      </div>

      <DialogFooter>
        {status === "error" ? (
          <>
            <Button variant="outline" size="sm" onClick={onClose}>
              {t(($) => $.lark.install_close)}
            </Button>
            <Button size="sm" onClick={beginSession} disabled={beginning}>
              <RefreshCw className="h-3 w-3" />
              {t(($) => $.lark.install_retry)}
            </Button>
          </>
        ) : (
          <Button variant="outline" size="sm" onClick={onClose}>
            {t(($) => $.lark.install_close)}
          </Button>
        )}
      </DialogFooter>
    </>
  );
}
