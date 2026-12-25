"use client";

import { useEffect, useRef } from "react";
import { useOptionalWS } from "./context";

/**
 * Receive the run's `task:message` frames while `taskId` is set (MUL-11279).
 * The server sends an issue run's frames only to the clients subscribed to
 * it, so a view showing a live transcript must hold this. `onSubscribed`
 * should refetch the transcript: it runs once the server confirms the
 * subscription, including after a reconnect, and frames written before that
 * were not sent here.
 */
export function useTaskMessageSubscription(
  taskId: string | null | undefined,
  onSubscribed: () => void,
) {
  const subscribeTask = useOptionalWS()?.subscribeTask;
  const latest = useRef(onSubscribed);
  useEffect(() => {
    latest.current = onSubscribed;
  });
  useEffect(() => {
    if (!taskId || !subscribeTask) return;
    return subscribeTask(taskId, () => latest.current());
  }, [taskId, subscribeTask]);
}
