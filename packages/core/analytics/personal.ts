// Same public surface, without importing an SDK or buffering any user data.
export interface AnalyticsConfig { key: string; host: string; appVersion?: string; environment?: string }
export interface CaptureEventOptions { sendInstantly?: boolean; onCaptured?: () => void }
export type ClientType = "desktop" | "web";
export const EVENT_SCHEMA_VERSION = 2;
export const detectClientType = () => "web" as const;
export const initAnalytics = (_config: unknown) => false;
const discard = (..._args: unknown[]): void => {};
export const identify = discard;
export const resetAnalytics = discard;
export const captureEvent = discard;
export const captureException = discard;
export const setPersonProperties = discard;
export const captureSignupSource = discard;
