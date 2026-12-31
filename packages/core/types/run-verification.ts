// Two-step verification for runs on a machine (MUL-12583). A machine's owner
// can ask everyone to verify before their runs start on it. One verification
// covers its person's own runs there for a while.

export interface RunVerificationMachine {
  /** One of the machine's runtimes in this workspace; each has its own entry. */
  runtime_id: string;
  /** How long one verification lasts. */
  window_seconds: number;
  /** When the viewer's own verification for the machine ends; null without one. */
  verified_until: string | null;
}

/** A run of the viewer's that waits for their two-step verification. */
export interface HeldRun {
  task_id: string;
  agent_id: string;
  runtime_id: string;
  issue_id: string | null;
  issue_identifier: string;
  issue_title: string;
  chat_session_id: string | null;
  doc_id: string | null;
  /** An autopilot started it, not the viewer directly. */
  autopilot: boolean;
  summary: string;
  created_at: string;
  /** The run is cancelled when it still waits at this time. */
  expires_at: string;
}

export interface RunVerification {
  /** False when the server does not offer it; nothing is shown then. */
  available: boolean;
  /** Protected machines only, one entry per runtime the viewer's workspace has. */
  machines: RunVerificationMachine[];
  held_runs: HeldRun[];
}

/** New instructions an agent run submitted, which wait for the viewer to confirm. */
export interface InstructionChange {
  id: string;
  /** The agent whose instructions they are. */
  agent_id: string;
  agent_name: string;
  submitted_by_agent_id: string;
  before: string;
  after: string;
  /** The agent's instructions are no longer `before`: it can only be rejected. */
  outdated: boolean;
}
