export { OFFICIAL_DOCS_URL as DOCS_URL } from "@multica/core/config";
export const CHANGELOG_URL = "https://multica.ai/changelog";
export const PRICING_URL = "https://multica.ai/pricing";
// Absolute, including on self-hosted deployments: the installers we ship are
// the same binaries either way, and the desktop client can point at a
// self-hosted backend once installed. A self-host-relative /download would
// only serve a copy of this page that still has to reach our release assets.
export const DOWNLOAD_URL = "https://multica.ai/download";
