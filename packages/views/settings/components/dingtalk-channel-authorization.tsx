"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { QRCode } from "react-qr-code";
import { toast } from "sonner";
import { api, ApiError } from "@multica/core/api";
import { dingtalkKeys } from "@multica/core/dingtalk";
import type { DingTalkScanSession } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { DialogFooter } from "@multica/ui/components/ui/dialog";
import { useT } from "../../i18n";

export function DingTalkChannelAuthorization({
  wsId,
  agentId,
  onClose,
}: {
  wsId: string;
  agentId: string;
  onClose: () => void;
}) {
  const { t } = useT("settings");
  const queryClient = useQueryClient();
  const [session, setSession] = useState<
    (DingTalkScanSession & { expiresAt: number }) | null
  >();
  const mounted = useRef(false);
  const started = useRef(false);
  const pending = useRef("");
  const announced = useRef(false);

  // Follow the WeChat setup lifecycle: closing, switching methods, or an
  // unmounted begin must cancel the outstanding authorization. A short conflict
  // means the server is completing an in-flight poll; retry cancel rather than
  // issuing another begin against an undecided install.
  const cancelSession = useCallback(async (id: string) => {
    for (let attempt = 0; attempt < 11; attempt++) {
      try {
        await api.cancelDingTalkScan(wsId, agentId, id);
        await queryClient.invalidateQueries({ queryKey: dingtalkKeys.installations(wsId) });
        return;
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) return;
        if (!(error instanceof ApiError) || error.status !== 409 || attempt === 10) throw error;
        await new Promise((resolve) => setTimeout(resolve, 2000));
      }
    }
  }, [agentId, queryClient, wsId]);

  const beginSession = useCallback(async () => {
    setSession(undefined);
    try {
      if (pending.current) {
        await cancelSession(pending.current);
        pending.current = "";
      }
      if (!mounted.current) return;
      const result = await api.beginDingTalkScan(wsId, agentId);
      if (!mounted.current) {
        if (result) void cancelSession(result.session_id).catch(() => undefined);
        return;
      }
      pending.current = result?.session_id ?? "";
      setSession(result && {
        ...result,
        expiresAt: Date.now() + result.expires_in_seconds * 1000,
      });
    } catch {
      if (mounted.current) setSession(null);
    }
  }, [agentId, cancelSession, wsId]);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      const id = pending.current;
      pending.current = "";
      if (id) void cancelSession(id).catch(() => undefined);
    };
  }, [cancelSession]);

  useEffect(() => {
    if (started.current) return;
    started.current = true;
    void beginSession();
  }, [beginSession]);

  const sessionId = session?.session_id ?? "";
  const poll = useQuery({
    queryKey: ["dingtalk-scan", wsId, agentId, sessionId],
    queryFn: ({ signal }) => api.pollDingTalkScan(wsId, agentId, sessionId, signal),
    enabled: Boolean(sessionId),
    refetchInterval: ({ state }) => {
      if (!session || state.error || state.data?.status !== "pending") return false;
      const interval = session.poll_interval_seconds * 1000;
      const untilExpiry = session.expiresAt - Date.now();
      return untilExpiry > 0 ? Math.min(interval, untilExpiry) : interval;
    },
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: (count, error) =>
      count < 3 && (!(error instanceof ApiError) || error.status >= 500),
    retryDelay: () => Math.max(1000, (session?.poll_interval_seconds ?? 1) * 1000),
    gcTime: 0,
  });

  const connected = poll.data?.status === "connected";
  useEffect(() => {
    if (!connected || announced.current) return;
    announced.current = true;
    pending.current = "";
    void queryClient.invalidateQueries({ queryKey: dingtalkKeys.installations(wsId) });
    toast.success(t(($) => $.channels.connect_success));
    onClose();
  }, [connected, onClose, queryClient, t, wsId]);

  const status = session === undefined
    ? "loading"
    : session === null
      ? "failed"
      : poll.isError
        ? Date.now() >= session.expiresAt ? "expired" : "failed"
        : poll.data?.status ?? "pending";
  const problem = status === "expired"
    ? t(($) => $.dingtalk.scan_expired)
    : status === "conflict"
      ? t(($) => $.dingtalk.scan_conflict)
      : status === "failed" || status === "cancelled"
        ? t(($) => $.dingtalk.scan_failed)
        : null;

  return (
    <>
      <div className="grid min-h-56 place-items-center text-center" aria-live="polite">
        {problem ? (
          <p className="text-body text-muted-foreground">{problem}</p>
        ) : status === "loading" ? (
          <p className="text-body text-muted-foreground">{t(($) => $.dingtalk.loading)}</p>
        ) : session ? (
          <div className="flex flex-col items-center gap-3">
            <div className="rounded-md bg-white p-3">
              <QRCode
                value={session.qr_code_url}
                size={192}
                title={t(($) => $.dingtalk.scan_option_title)}
              />
            </div>
            <p className="text-body text-muted-foreground">
              {t(($) => $.dingtalk.scan_instructions)}
            </p>
          </div>
        ) : null}
      </div>
      {problem ? (
        <DialogFooter>
          <Button
            onClick={() => void beginSession()}
          >
            {t(($) => $.dingtalk.scan_retry)}
          </Button>
        </DialogFooter>
      ) : null}
    </>
  );
}
