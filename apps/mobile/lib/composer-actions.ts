export type RunningReplyMode = "steer" | "after_run";

export interface ComposerActionInput {
  /** A run is active for this conversation. */
  isSending: boolean;
  /** The owner accepts sends during a run (chat on a queue-capable server). */
  allowSubmitWhileSending: boolean;
  /**
   * Server-confirmed steering capability for the active turn. `false` means
   * this turn cannot accept steered guidance (not yet running, unsupported
   * runtime, channel session) so sends must queue and no alternate steer
   * control is offered. `undefined` keeps both actions available for older
   * servers that omit `can_supplement`.
   */
  canSteerWhileSending?: boolean;
  /** User preference for default send behavior while a run is active. */
  defaultReplyMode?: RunningReplyMode;
  /** The owner provided a Stop control. */
  hasStop: boolean;
  /** The owner provided an alternate send action (queue or steer). */
  hasQueueAction: boolean;
  hasContent: boolean;
  hasInFlightUpload: boolean;
  submitting: boolean;
  disabled: boolean;
}

export interface ComposerActions {
  canSend: boolean;
  showStop: boolean;
  /** True when the secondary alternate-mode button should be visible. */
  showQueue: boolean;
  /** True when tapping the primary round button queues for the next turn. */
  primaryQueues: boolean;
  /** True when tapping the secondary button queues; false when it steers. */
  alternateQueues: boolean;
}

/**
 * Which trailing actions the composer offers. One slot holds Send or Stop:
 * during a run that accepts sends, content claims the slot for the user's
 * preferred primary action (steer or queue) and an empty composer (or an
 * upload) keeps Stop reachable, matching web chat. While a send is in flight
 * the slot stays on a disabled Send: the composer clears optimistically, and
 * swapping straight to Stop would put a run-ending button under the finger
 * that just tapped Send.
 */
export function composerActions(input: ComposerActionInput): ComposerActions {
  const submitWhileSending = input.isSending && input.allowSubmitWhileSending;
  const canSteer = input.canSteerWhileSending !== false;
  const defaultQueues = input.defaultReplyMode === "after_run";
  const primaryQueues = submitWhileSending && (!canSteer || defaultQueues);
  const canSend =
    !input.disabled &&
    (!input.isSending || input.allowSubmitWhileSending) &&
    !input.submitting &&
    !input.hasInFlightUpload &&
    input.hasContent;
  const showStop =
    input.isSending &&
    input.hasStop &&
    (!submitWhileSending ||
      input.hasInFlightUpload ||
      (!input.hasContent && !input.submitting));
  const showQueue =
    submitWhileSending &&
    canSteer &&
    input.hasQueueAction &&
    input.hasContent &&
    !input.hasInFlightUpload;
  return {
    canSend,
    showStop,
    showQueue,
    primaryQueues,
    alternateQueues: !primaryQueues,
  };
}
