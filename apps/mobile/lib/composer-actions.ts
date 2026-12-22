export type RunningReplyMode = "steer" | "after_run";

export interface ComposerActionInput {
  /** A run is active for this conversation. */
  isSending: boolean;
  /** The owner accepts sends during a run (chat on a queue-capable server). */
  allowSubmitWhileSending: boolean;
  /**
   * Server-confirmed steering capability for the active turn. Steering stays
   * locked to Queue until `true` is explicitly confirmed (and no active skill
   * link is present), so a rapid second send right after the first is accepted
   * never accidentally steers before capability settles.
   */
  canSteerWhileSending?: boolean;
  /** User preference for default send behavior while a run is active. */
  defaultReplyMode?: RunningReplyMode;
  /** The owner provided a Stop control. */
  hasStop: boolean;
  /** The owner supports a one-shot send in the other mode (queue or steer). */
  hasQueueAction: boolean;
  hasContent: boolean;
  hasInFlightUpload: boolean;
  submitting: boolean;
  disabled: boolean;
}

export interface ComposerActions {
  canSend: boolean;
  showStop: boolean;
  /**
   * True when long-pressing Send offers this one message in the other mode.
   * There is no visible secondary button: the composer looks the same as
   * when idle, and the other mode stays one gesture away.
   */
  offersAlternate: boolean;
  /** True when tapping the primary round button queues for the next turn. */
  primaryQueues: boolean;
  /** True when the long-press alternative queues; false when it steers. */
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
  const canSteer = input.canSteerWhileSending === true;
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
  const offersAlternate =
    submitWhileSending &&
    canSteer &&
    input.hasQueueAction &&
    input.hasContent &&
    !input.hasInFlightUpload;
  return {
    canSend,
    showStop,
    offersAlternate,
    primaryQueues,
    alternateQueues: !primaryQueues,
  };
}
