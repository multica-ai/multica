/**
 * Prefix a root-relative public asset path with the deployment's base path.
 *
 * Next.js prefixes the router, `next/link` and `/_next/` assets with
 * `basePath`, but not URLs written into metadata (icons), the web manifest or
 * hand-built `Location` headers. Behind a path mount (`/multica`) those still
 * point at the origin root and miss the app, so the tab shows no icon.
 * `NEXT_PUBLIC_BASE_PATH` is inlined at build time; unset means a root mount
 * and the path is returned unchanged.
 *
 * Like Next.js, this always prefixes: pass an app path, never a browser path.
 * A workspace slug may equal the base path (`/multica/multica/issues`), so an
 * already-prefixed path cannot be told apart from an app path.
 */
export function withBasePath(path: string, basePath = process.env.NEXT_PUBLIC_BASE_PATH ?? ""): string {
  const prefix = basePath.replace(/\/+$/, "");
  if (!prefix || !path.startsWith("/")) return path;
  return `${prefix}${path}`;
}

/** The app-relative path for a browser path under the base path. */
export function withoutBasePath(path: string, basePath = process.env.NEXT_PUBLIC_BASE_PATH ?? ""): string {
  const prefix = basePath.replace(/\/+$/, "");
  if (!prefix || !path.startsWith(prefix)) return path;
  const rest = path.slice(prefix.length);
  if (rest.startsWith("/")) return rest;
  return rest === "" || /^[?#]/.test(rest) ? `/${rest}` : path;
}
