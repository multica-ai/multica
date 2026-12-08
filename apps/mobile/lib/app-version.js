/**
 * The app version: it becomes the native bundle version and is what the API
 * client reports as `X-Client-Version`.
 *
 * Plain CommonJS because `app.config.ts` imports it and Expo compiles the
 * config to CJS before requiring it, resolving only JS/JSON — a `.ts` import
 * fails there. Keep the annotation: TypeScript reads it for typing.
 */

/** @type {string} */
const APP_VERSION = "0.0.1";

module.exports = { APP_VERSION };
