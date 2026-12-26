"use client";

import { useEffect, useRef, useState } from "react";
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
  const [attempt, setAttempt] = useState(0);
  const [session, setSession] = useState<
    (DingTalkScanSession & { expiresAt: number }) | null
  >();
  const begin = useRef<Promise<DingTalkScanSession | null> | null>(null);
  const announced = useRef(false);

  useEffect(() => {
    let closed = false;
    // StrictMode replays the effect while the first QR request is in flight.
    begin.current ??= api.beginDingTalkScan(wsId, agentId);
    void begin.current.then(
      (result) => {
        if (closed) return;
        setSession(
          result && {
            ...result,
            expiresAt: Date.now() + result.expires_in_seconds * 1000,
          },
        );
      },
      () => {
        if (!closed) setSession(null);
      },
    );
    return () => {
      closed = true;
    };
  }, [agentId, attempt, wsId]);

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
      count < 2 && (!(error instanceof ApiError) || error.status >= 500),
    gcTime: 0,
  });

  const connected = poll.data?.status === "connected";
  useEffect(() => {
    if (!connected || announced.current) return;
    announced.current = true;
    void queryClient.invalidateQueries({ queryKey: dingtalkKeys.installations(wsId) });
    toast.success(t(($) => $.channels.connect_success));
    onClose();
  }, [connected, onClose, queryClient, t, wsId]);

  const status = session === undefined
    ? "loading"
    : session === null || poll.isError
      ? "failed"
      : poll.data?.status ?? "pending";
  const problem = status === "expired"
    ? t(($) => $.dingtalk.scan_expired)
    : status === "conflict"
      ? t(($) => $.dingtalk.scan_conflict)
      : status === "failed"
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
            onClick={() => {
              begin.current = null;
              setSession(undefined);
              setAttempt((value) => value + 1);
            }}
          >
            {t(($) => $.dingtalk.scan_retry)}
          </Button>
        </DialogFooter>
      ) : null}
    </>
  );
}
