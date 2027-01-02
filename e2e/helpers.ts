import { expect, type BrowserContext, type Page } from "@playwright/test";
import { API_BASE, TestApiClient } from "./fixtures";

const DEFAULT_E2E_NAME = "E2E User";
const E2E_WORKER = process.env.TEST_PARALLEL_INDEX ?? process.env.TEST_WORKER_INDEX ?? "0";
const E2E_RUN_ID = process.env.E2E_RUN_ID ?? `${Date.now().toString(36)}-${process.pid.toString(36)}`;
const DEFAULT_E2E_EMAIL = `e2e-${E2E_WORKER}-${E2E_RUN_ID}@multica.ai`;
const DEFAULT_E2E_WORKSPACE = `e2e-workspace-${E2E_WORKER}-${E2E_RUN_ID}`;

async function waitForIssuesPage(page: Page) {
  // The Issues panel's create button is icon-only; its label is the name.
  await expect(page.getByRole("button", { name: "New Issue" }).first()).toBeVisible({
    timeout: 15000,
  });
}

export async function waitForPageText(page: Page, text: string, timeout = 30000) {
  await page.waitForFunction(
    (expected) => document.body?.innerText.includes(expected),
    text,
    { timeout },
  );
}

export async function reloadAppPage(page: Page) {
  await page.reload({ waitUntil: "domcontentloaded" });
  await waitForIssuesPage(page);
}

/**
 * Keep the one-time Projects introduction from opening over the page. Every
 * E2E account is new to its browser, so it would open in every workspace.
 */
export async function skipProjectsIntro(target: Page | BrowserContext, token: string | null) {
  const res = await fetch(`${API_BASE}/api/me`, { headers: { Authorization: `Bearer ${token}` } });
  if (!res.ok) throw new Error(`GET /api/me failed: ${res.status}`);
  const { id } = (await res.json()) as { id: string };
  await target.addInitScript((userId) => {
    localStorage.setItem(
      "multica_projects_feature_intro_seen",
      JSON.stringify({ state: { seenByUserId: { [userId]: true } }, version: 0 }),
    );
  }, id);
}

/** Open the app signed in, with the floating chat and one-time dialogs closed. */
export async function signIn(target: Page | BrowserContext, token: string | null) {
  if (!token) throw new Error("E2E login did not return an auth token");
  await target.addInitScript((t) => {
    localStorage.setItem("multica_token", t);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, token);
  await skipProjectsIntro(target, token);
}

/**
 * Log in as the default E2E user and ensure the workspace exists first.
 * Authenticates via API (send-code → DB read → verify-code), then injects
 * the token into localStorage so the browser session is authenticated.
 *
 * Returns the E2E workspace slug so callers can build workspace-scoped URLs.
 */
export async function loginAsDefault(page: Page): Promise<string> {
  const api = new TestApiClient();
  await api.login(DEFAULT_E2E_EMAIL, DEFAULT_E2E_NAME);
  const workspace = await api.ensureWorkspace(
    `E2E Workspace ${E2E_WORKER}`,
    DEFAULT_E2E_WORKSPACE,
  );
  await api.markUserOnboarded();

  await signIn(page, api.getToken());
  await page.goto(`/${workspace.slug}/issues`, { waitUntil: "domcontentloaded" });
  await waitForIssuesPage(page);
  return workspace.slug;
}

/**
 * Create a TestApiClient logged in as the default E2E user.
 * Call api.cleanup() in afterEach to remove test data created during the test.
 */
export async function createTestApi(scenario?: string): Promise<TestApiClient> {
  const api = new TestApiClient();
  const email = scenario ? DEFAULT_E2E_EMAIL.replace("@", `-${scenario}@`) : DEFAULT_E2E_EMAIL;
  const workspace = scenario ? `${DEFAULT_E2E_WORKSPACE}-${scenario}` : DEFAULT_E2E_WORKSPACE;
  await api.login(email, DEFAULT_E2E_NAME);
  await api.ensureWorkspace(`E2E Workspace ${E2E_WORKER}`, workspace);
  await api.markUserOnboarded();
  return api;
}

/** The app rail: workspace tiles, spaces, and the account menu. */
export function appRail(page: Page) {
  return page.getByRole("navigation", { name: "App navigation" });
}

/** The workspace switcher button at the top of the rail. */
export function currentWorkspaceTile(page: Page) {
  return appRail(page).getByRole("button", { name: "Switch workspace" });
}

export async function openAccountMenu(page: Page) {
  // In `next dev`, the Next.js dev indicator sits in the bottom-left corner
  // directly over the rail's Account button and intercepts pointer clicks.
  await page.addStyleTag({ content: "nextjs-portal { display: none !important; }" });
  const accountButton = appRail(page).getByRole("button", { name: "Account" });
  await expect(accountButton).toBeVisible({ timeout: 15000 });
  await accountButton.click();
  await expect(page.getByRole("menu")).toBeVisible();
}
