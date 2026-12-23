// Two-step verification (MUL-11964): the second step of sign-in
// (POST /auth/two-factor) and its settings (/api/me/two-factor/*).

/** How the second step is proven. */
export type TwoFactorMethod = "totp" | "recovery_code";

/**
 * What sign-in answers instead of a session when the account has two-step
 * verification on. `methods` may name ones this client does not know, from a
 * newer server.
 */
export interface TwoFactorChallenge {
  challenge: string;
  methods: (TwoFactorMethod | (string & {}))[];
  /** Seconds the challenge stays usable, when the server said. */
  expiresIn: number | null;
}

/** The code that proves the second step, and which kind it is. */
export interface TwoFactorVerification {
  method: TwoFactorMethod;
  code: string;
}

export interface TwoFactorStatus {
  /** False when the server has the feature off; nothing is shown then. */
  available: boolean;
  enabled: boolean;
  enabled_at: string | null;
  recovery_codes_remaining: number;
}

export interface TwoFactorTotpSetup {
  /** Base32 secret, for typing into an authenticator app by hand. */
  secret: string;
  otpauth_url: string;
  /** Seconds until the setup has to be started again. */
  expires_in: number;
}

/** Machine-readable `code` values of the two-step verification errors. */
export type TwoFactorErrorCode =
  | "two_factor_required"
  | "invalid_code"
  | "two_factor_challenge_expired"
  | "two_factor_setup_expired"
  | "two_factor_locked"
  | "two_factor_already_enabled"
  | "two_factor_not_enabled";
