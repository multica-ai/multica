// Two-step verification (MUL-11964): the second step of sign-in
// (POST /auth/two-factor), its settings (/api/me/two-factor/*), and signing
// in with a passkey alone (POST /auth/passkey/*).

/** How the second step is proven. */
export type TwoFactorMethod = "passkey" | "totp" | "recovery_code";

/** The methods that are proven by typing a code. */
export type TwoFactorCodeMethod = Exclude<TwoFactorMethod, "passkey">;

/**
 * What sign-in answers instead of a session when the account has two-step
 * verification on. `methods` lists what the account has, in the server's
 * order of preference, and may name ones this client does not know, from a
 * newer server.
 */
export interface TwoFactorChallenge {
  challenge: string;
  methods: (TwoFactorMethod | (string & {}))[];
  /** Seconds the challenge stays usable, when the server said. */
  expiresIn: number | null;
}

/**
 * A WebAuthn answer as the browser serializes it. It travels from the browser
 * to the server untouched, so this app treats it as opaque.
 */
export type PasskeyCredentialJSON = Record<string, unknown>;

/**
 * What proves the second step: a code and which kind it is, or a passkey's
 * answer to a ceremony the server started.
 */
export type TwoFactorVerification =
  | { method: TwoFactorCodeMethod; code: string }
  | { method: "passkey"; ceremony: string; credential: PasskeyCredentialJSON };

/**
 * A passkey's answer to a ceremony started from the sign-in page. It signs in
 * on its own: the passkey names the account, and the device verified its user
 * before it signed.
 */
export interface PasskeySignInAnswer {
  ceremony: string;
  credential: PasskeyCredentialJSON;
}

/**
 * What allows adding a method: the emailed code while two-step verification
 * is off, a second step while it is on.
 */
export type TwoFactorSetupAuthorization = { emailCode: string } | TwoFactorVerification;

export interface TwoFactorPasskey {
  id: string;
  name: string;
  created_at: string;
  last_used_at: string | null;
}

export interface TwoFactorStatus {
  /** False when the server can offer no method; nothing is shown then. */
  available: boolean;
  enabled: boolean;
  enabled_at: string | null;
  recovery_codes_remaining: number;
  /**
   * Whether the server can set up an authenticator app and, for an account
   * that has one, check its codes. False with `totp_enabled` means the app is
   * still on the account and cannot be used here.
   */
  totp_available: boolean;
  totp_enabled: boolean;
  totp_enabled_at: string | null;
  /** Whether the server can use passkeys: it needs HTTPS on a domain name. */
  passkeys_available: boolean;
  passkeys: TwoFactorPasskey[];
}

export interface TwoFactorTotpSetup {
  /** Base32 secret, for typing into an authenticator app by hand. */
  secret: string;
  otpauth_url: string;
  /** Seconds until the setup has to be started again. */
  expires_in: number;
}

/**
 * A passkey ceremony the server started. `options` goes to the browser as it
 * is and can go again after a dismissed prompt; the ceremony is used up when
 * the browser's answer is sent back with `ceremony`.
 */
export interface PasskeyCeremony {
  ceremony: string;
  options: Record<string, unknown>;
  /** Seconds the ceremony can still be answered. */
  expires_in: number;
}

export interface PasskeyRegistration {
  passkey: TwoFactorPasskey;
  /** Not empty only when adding the passkey turned two-step verification on. */
  recovery_codes: string[];
}

/** Machine-readable `code` values of the two-step verification errors. */
export type TwoFactorErrorCode =
  | "two_factor_required"
  | "invalid_code"
  | "two_factor_challenge_expired"
  | "two_factor_setup_expired"
  | "two_factor_locked"
  | "two_factor_already_enabled"
  | "two_factor_not_enabled"
  | "two_factor_last_method"
  | "passkey_failed"
  | "passkeys_not_available"
  | "passkey_limit_reached"
  | "passkey_already_registered"
  | "passkey_not_registered";
