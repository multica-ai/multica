export {
  OPEN_IN_WEB_QUERY_PARAM,
  PROJECT_DOC_MIN_EXCLUSIVE_VERSION,
  buildDesktopDeepLinkUrl,
  compareSemver,
  parseDesktopHandoffTarget,
  stripOpenInWebParam,
  supportsDesktopDeepLinkKind,
  type DesktopDeepLinkKind,
  type DesktopHandoffTarget,
} from "./deep-link";

export {
  DESKTOP_AUTO_OPEN_STORAGE_KEY,
  DESKTOP_CONFIRMATION_TTL_MS,
  DESKTOP_CONFIRMED_STORAGE_KEY,
  confirmDesktopInstallation,
  confirmedDesktopSupportsKind,
  getConfirmedDesktop,
  getDesktopAutoOpenPreference,
  isDesktopOS,
  setDesktopAutoOpenPreference,
  syncConfirmedDesktopVersion,
  useDesktopAutoOpenPreference,
  type ConfirmDesktopInput,
  type ConfirmedDesktopRecord,
  type DesktopOS,
  type KeyValueStorage,
} from "./preferences";

export {
  canSilentlyAttemptUnconfirmedAutoOpen,
  isFirefoxBrowser,
  launchDesktopDeepLink,
} from "./browser";

export {
  isSameDesktopHandoffPathname,
  recordCanonicalPathRewrite,
  resetCanonicalPathRewritesForTests,
  useDesktopHandoffNoticeStore,
  type DesktopHandoffNotice,
  type DesktopHandoffNoticeMode,
} from "./notice-store";
