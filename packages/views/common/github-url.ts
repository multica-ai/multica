// Short display label for a git repository URL: the repository path (e.g.
// "owner/repo", or "group/subgroup/project" on GitLab) instead of the full
// address, so truncated labels stay meaningful when URLs share a long host and
// group prefix. Works for any host and handles:
//   https://host/owner/repo[/...]
//   ssh://git@host[:port]/owner/repo.git
//   git@host:owner/repo.git   (scp shorthand)
// On github.com only owner/repo is kept (later segments are browse paths such
// as /tree/main); on other hosts the whole path is kept, except that a GitLab
// web page URL (http(s), no .git suffix) is cut at its "/-/" separator. Clone
// addresses keep "-" segments, since there they are part of the path. The .git suffix is stripped in all cases. When the
// label is still long, middle-truncation keeps the repository name at the end
// visible (the case where many repos share a long common prefix, e.g.
// customer-alpha vs customer-beta). Input with no recognisable repository path
// (malformed strings, bare hosts) is returned unchanged.
export function repoShortLabel(url: string): string {
  const path = repoPath(url.trim());
  return path ? midTruncate(path) : url;
}

function repoPath(url: string, allowedHosts?: readonly string[]): string | null {
  let host: string;
  let segments: string[];
  let webPage = false;
  // scp shorthand — new URL() can't parse these, so match before the try block.
  // Like git, split host and path at the first colon outside IPv6 brackets.
  // The (?!//) guard keeps "https://..." out of this branch.
  const scp = url.match(
    /^(?:[^@/:\s[\]]+@)?(\[[^\]\s]+\]|[^@/:\s[\]]+):(?!\/\/)(\S+)$/,
  );
  if (scp) {
    host = scp[1]!;
    segments = scp[2]!.split("/").filter(Boolean);
  } else {
    try {
      const u = new URL(url);
      if (!["http:", "https:", "ssh:", "git:"].includes(u.protocol)) return null;
      if (!u.hostname) return null;
      host = u.hostname;
      segments = u.pathname.split("/").filter(Boolean);
      webPage =
        (u.protocol === "http:" || u.protocol === "https:") &&
        !u.pathname.replace(/\/+$/, "").endsWith(".git");
    } catch {
      return null;
    }
  }

  host = host.toLowerCase();
  if (allowedHosts && !allowedHosts.includes(host)) return null;
  if (host === "github.com" || host === "www.github.com") {
    if (segments.length < 2) return null;
    segments = segments.slice(0, 2);
  } else if (webPage) {
    const browse = segments.indexOf("-");
    if (browse !== -1) segments = segments.slice(0, browse);
  }

  const last = segments.length - 1;
  if (last < 0) return null;
  segments[last] = segments[last]!.replace(/\.git$/, "");
  if (!segments[last]) return null;
  return segments.join("/");
}

// Middle-truncate a string to at most maxLen characters, preserving both the
// leading and trailing portions. The trailing portion is what distinguishes
// repos that share a long common prefix (e.g. customer-alpha vs customer-beta).
export function midTruncate(s: string, maxLen = 40): string {
  if (s.length <= maxLen) return s;
  const tail = Math.floor((maxLen - 1) / 2);
  const head = maxLen - 1 - tail;
  return `${s.slice(0, head)}…${s.slice(-tail)}`;
}

export function githubRepoWebUrl(url: string): string | null {
  const slug = repoPath(url.trim(), ["github.com", "www.github.com"]);
  if (
    !slug ||
    !/^[a-z\d-]+\/[a-z\d_.-]+$/i.test(slug) ||
    slug.endsWith("/.") ||
    slug.endsWith("/..")
  ) return null;
  return `https://github.com/${slug}`;
}
