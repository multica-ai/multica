export interface ValidateCliCallbackOptions {
  /**
   * Allow strictly parsed RFC 1918 IPv4 literals (10.0.0.0/8, 172.16.0.0/12,
   * 192.168.0.0/16) in addition to loopback hosts. Off by default — intended
   * only for self-hosted deployments that explicitly enable
   * `ALLOW_PRIVATE_CLI_CALLBACK=true`.
   */
  allowPrivateIps?: boolean;
}

const LOOPBACK_HOSTS = new Set(["localhost", "127.0.0.1", "[::1]"]);

function parseStrictIPv4(host: string): [number, number, number, number] | null {
  const parts = host.split(".");
  if (parts.length !== 4) return null;
  const octets: number[] = [];
  for (const part of parts) {
    if (!/^(0|[1-9]\d{0,2})$/.test(part)) return null;
    const value = Number(part);
    if (value > 255) return null;
    octets.push(value);
  }
  return octets as [number, number, number, number];
}

function isRfc1918IPv4(host: string): boolean {
  const octets = parseStrictIPv4(host);
  if (!octets) return false;
  const [a, b] = octets;
  if (a === 10) return true;
  if (a === 172 && b >= 16 && b <= 31) return true;
  if (a === 192 && b === 168) return true;
  return false;
}

/**
 * Validate that a CLI callback URL points to an allowed host over HTTP.
 *
 * By default only loopback hosts (`localhost`, `127.0.0.1`, `[::1]`) are
 * accepted. When `allowPrivateIps` is explicitly enabled (self-hosted opt-in),
 * strictly parsed RFC 1918 IPv4 literals are also accepted while hostnames
 * such as `10.evil.com` or `192.168.attacker.net` are always rejected.
 */
export function validateCliCallback(
  cliCallback: string,
  options?: ValidateCliCallbackOptions,
): boolean {
  try {
    const cbUrl = new URL(cliCallback);
    if (cbUrl.protocol !== "http:") return false;
    if (cbUrl.username !== "" || cbUrl.password !== "") return false;
    const host = cbUrl.hostname;
    if (LOOPBACK_HOSTS.has(host)) return true;
    if (options?.allowPrivateIps === true && isRfc1918IPv4(host)) return true;
    return false;
  } catch {
    return false;
  }
}

/**
 * Extract the human-visible target `host[:port]` for display on the CLI
 * authorization confirmation screen.
 */
export function formatCliCallbackHost(cliCallback: string): string {
  try {
    return new URL(cliCallback).host;
  } catch {
    return cliCallback;
  }
}

/**
 * Perform a full-page external navigation (OAuth redirect or local CLI
 * callback). Exposed as a method object so tests can spy on `.assign` while
 * still executing the real `redirectToCliCallback` URL construction.
 */
export const externalNavigation = {
  assign(url: string) {
    // eslint-disable-next-line no-restricted-syntax -- full-page OAuth / local CLI callback redirect in web app
    window.location.href = url;
  },
};

export function redirectToCliCallback(url: string, token: string, state: string) {
  const separator = url.includes("?") ? "&" : "?";
  externalNavigation.assign(
    `${url}${separator}token=${encodeURIComponent(token)}&state=${encodeURIComponent(state)}`,
  );
}
