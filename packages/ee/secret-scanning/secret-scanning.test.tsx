import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import type { WorkspaceFeatureState } from "@multica/core/types";
import { getSecretScanningExtension } from "@multica/views/extensions";
import { renderWithI18n } from "../test/i18n";
import { registerEE } from "../index";
import { secretScanningExtension } from "./components";
import { secretScanApi } from "./data";

const member = vi.hoisted(() => ({ role: "member" }));
const featureState = vi.hoisted(() => ({ state: "available" as WorkspaceFeatureState }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/realtime", () => ({ useWSEvent: () => {}, useWSReconnect: () => {} }));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: member.role }),
  useIsGuest: () => false,
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => (id === "u1" ? "Ada" : "Grace") }),
}));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useWorkspacePaths: () => ({
    issueDetail: (ref: string) => `/acme/issues/${ref}`,
    settings: () => "/acme/settings",
  }),
  useCurrentWorkspace: () => ({ id: "ws", name: "Acme" }),
}));
vi.mock("@multica/views/navigation", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useNavigation: () => ({ push: vi.fn() }),
  AppLink: ({ href, children, className }: { href: string; children: ReactNode; className?: string }) => (
    <a href={href} className={className}>
      {children}
    </a>
  ),
}));

const { CommentBadge, CommentNotice, settings } = secretScanningExtension;

function finding(over: Record<string, unknown> = {}) {
  return {
    id: "f1",
    issue_id: "i1",
    issue_identifier: "DEV-3",
    issue_title: "Payments webhook 502",
    comment_id: "c1",
    author_type: "member",
    author_id: "u1",
    rule: "github_token",
    masked: "ghp_••••••••0oQi",
    fingerprint: "fp1",
    status: "open",
    resolved_by_type: null,
    resolved_by_id: null,
    resolved_at: null,
    created_at: new Date().toISOString(),
    ...over,
  };
}

let qc: QueryClient;
let request: ReturnType<typeof vi.fn>;
let getWorkspaceFeatures: ReturnType<typeof vi.fn>;

beforeEach(() => {
  member.role = "member";
  featureState.state = "available";
  qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  getWorkspaceFeatures = vi.fn().mockImplementation(async () => ({
    features: { secret_scanning: featureState.state },
  }));
  request = vi.fn().mockImplementation(async (path: string) => {
    if (path === "/api/secret-scan/issues/i1/findings") {
      return {
        findings: [finding(), finding({ id: "f2", comment_id: "c2", rule: "openai_api_key" })],
        redactions: [
          {
            comment_id: "c3",
            resolved_by_type: "member",
            resolved_by_id: "u1",
            resolved_at: new Date().toISOString(),
          },
          {
            comment_id: "c4",
            resolved_by_type: null,
            resolved_by_id: null,
            resolved_at: new Date().toISOString(),
          },
        ],
      };
    }
    if (path === "/api/secret-scan/settings") return { mode: "notify" };
    if (path === "/api/secret-scan/findings?status=open") {
      return {
        findings: [finding(), finding({ id: "f3", comment_id: "c3", author_id: "u2" }), finding({ id: "f4", fingerprint: "fp2", rule: "aws_access_key", masked: "AKIA••••••••MPLE" })],
        counts: { open: 3, redacted: 12, dismissed: 2 },
        next_cursor: null,
      };
    }
    return undefined;
  });
  setApiInstance({ request, getWorkspaceFeatures } as unknown as ApiClient);
});
afterEach(() => qc.clear());

function wrap(ui: ReactNode) {
  return renderWithI18n(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

it("registers with the app", () => {
  registerEE();
  expect(getSecretScanningExtension()).toBe(secretScanningExtension);
});

it("drops findings it cannot read and keeps the rest", async () => {
  request.mockResolvedValueOnce({
    findings: [finding(), { id: 7 }, null],
    redactions: [
      { comment_id: "c3", resolved_by_type: "member", resolved_by_id: "u1", resolved_at: "2026-01-01T00:00:00Z" },
      { comment_id: 99 },
    ],
  });
  const res = await secretScanApi.issueFindings("i1");
  expect(res.findings.map((f) => f.id)).toEqual(["f1"]);
  expect(res.redactions.map((r) => r.comment_id)).toEqual(["c3"]);
});

it("falls back to the defaults for malformed settings", async () => {
  request.mockResolvedValueOnce({ mode: "shred" });
  expect(await secretScanApi.settings()).toEqual({ mode: "notify" });
});

it("shows a comment's findings under it and redacts them", async () => {
  wrap(<CommentNotice issueId="i1" commentId="c1" />);
  expect(await screen.findByText("Possible GitHub token in this comment")).toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Redact" }));
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/secret-scan/findings/redact", {
      method: "POST",
      body: JSON.stringify({ finding_ids: ["f1"] }),
    }),
  );
});

it("dismisses a finding that is not a secret", async () => {
  wrap(<CommentNotice issueId="i1" commentId="c2" />);
  await userEvent.click(await screen.findByRole("button", { name: "Not a secret" }));
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/secret-scan/findings/dismiss", {
      method: "POST",
      body: JSON.stringify({ finding_ids: ["f2"] }),
    }),
  );
});

it("shows nothing under a comment without findings", async () => {
  const { container } = wrap(<CommentNotice issueId="i1" commentId="c9" />);
  await waitFor(() => expect(request).toHaveBeenCalled());
  expect(container).toBeEmptyDOMElement();
});

it("does not load the settings for a member", async () => {
  wrap(<settings.Content />);
  expect(await screen.findByText("Security")).toBeInTheDocument();
  expect(request).not.toHaveBeenCalledWith("/api/secret-scan/settings");
  expect(screen.queryByText("Findings")).not.toBeInTheDocument();
});

it("lists one row per secret for an admin and redacts every comment it is in", async () => {
  member.role = "admin";
  wrap(<settings.Content />);
  expect(await screen.findByText("In 2 comments")).toBeInTheDocument();
  expect(screen.getByText("AKIA••••••••MPLE")).toBeInTheDocument();
  expect(screen.getByText(/Ada's comment/)).toBeInTheDocument();

  await userEvent.click(screen.getAllByRole("button", { name: "Redact" })[0]!);
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/secret-scan/findings/redact", {
      method: "POST",
      body: JSON.stringify({ finding_ids: ["f1", "f3"] }),
    }),
  );
});

it("locks secret scanning with an upgrade link when unavailable on the plan", async () => {
  member.role = "admin";
  featureState.state = "locked";
  request.mockImplementation(async (path: string) => {
    if (path === "/api/secret-scan/settings") return { mode: "notify" };
    if (path === "/api/secret-scan/findings?status=open") {
      return { findings: [], counts: { open: 0, redacted: 0, dismissed: 0 } };
    }
    return undefined;
  });

  wrap(<settings.Content />);
  const link = await screen.findByRole("link");
  expect(link).toHaveAttribute("href", "/acme/settings?tab=billing&from=secret_scanning");
  expect(screen.getByRole("combobox", { name: "When a secret is found" })).toBeDisabled();
  expect(screen.queryByText("Findings")).not.toBeInTheDocument();
});

it("keeps existing findings manageable after a plan downgrade and states scanning is paused", async () => {
  member.role = "admin";
  featureState.state = "locked";
  wrap(<settings.Content />);

  const link = await screen.findByRole("link");
  expect(link).toHaveAttribute("href", "/acme/settings?tab=billing&from=secret_scanning");
  expect(
    await screen.findByText(/New comment scanning \(including automatic redaction\) is paused/),
  ).toBeInTheDocument();
  expect(await screen.findByText("In 2 comments")).toBeInTheDocument();
  expect(screen.getAllByRole("button", { name: "Redact" })[0]).toBeEnabled();
});

it("shows manual and automatic redaction badges in comment headers", async () => {
  wrap(
    <>
      <CommentBadge issueId="i1" commentId="c3" />
      <CommentBadge issueId="i1" commentId="c4" />
      <CommentBadge issueId="i1" commentId="c9" />
    </>,
  );
  expect(await screen.findByText("Redacted by Ada")).toBeInTheDocument();
  expect(screen.getByText("Redacted automatically")).toBeInTheDocument();
});

it("shows an error and retry action instead of empty state when findings fail to load", async () => {
  member.role = "admin";
  let failedOnce = false;
  request.mockImplementation(async (path: string) => {
    if (path === "/api/secret-scan/settings") return { mode: "notify" };
    if (path === "/api/secret-scan/findings?status=open") {
      if (!failedOnce) {
        failedOnce = true;
        throw new Error("boom");
      }
      return { findings: [finding()], counts: { open: 1, redacted: 0, dismissed: 0 }, next_cursor: null };
    }
    return undefined;
  });

  wrap(<settings.Content />);
  expect(await screen.findByText("Could not load secret scanning data.")).toBeInTheDocument();
  expect(screen.queryByText("No open findings.")).not.toBeInTheDocument();

  await userEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByText("ghp_••••••••0oQi")).toBeInTheDocument();
});

it("shows findings load error and retry button on a downgraded notify workspace instead of hiding them", async () => {
  member.role = "admin";
  featureState.state = "locked";
  let failedOnce = false;
  request.mockImplementation(async (path: string) => {
    if (path === "/api/secret-scan/settings") return { mode: "notify" };
    if (path === "/api/secret-scan/findings?status=open") {
      if (!failedOnce) {
        failedOnce = true;
        throw new Error("network down");
      }
      return { findings: [finding()], counts: { open: 1, redacted: 0, dismissed: 0 }, next_cursor: null };
    }
    return undefined;
  });

  wrap(<settings.Content />);
  expect(await screen.findByText("Could not load secret scanning data.")).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByText("ghp_••••••••0oQi")).toBeInTheDocument();
  expect(
    await screen.findByText(/New comment scanning \(including automatic redaction\) is paused/),
  ).toBeInTheDocument();
});

it("loads additional fingerprint pages via Load more", async () => {
  member.role = "admin";
  request.mockImplementation(async (path: string) => {
    if (path === "/api/secret-scan/settings") return { mode: "notify" };
    if (path === "/api/secret-scan/findings?status=open") {
      return {
        findings: [finding()],
        counts: { open: 2, redacted: 0, dismissed: 0 },
        next_cursor: "cursor-page-2",
      };
    }
    if (path === "/api/secret-scan/findings?status=open&cursor=cursor-page-2") {
      return {
        findings: [finding({ id: "f9", fingerprint: "fp9", rule: "stripe_key", masked: "sk_l••••••••9999" })],
        counts: { open: 2, redacted: 0, dismissed: 0 },
        next_cursor: null,
      };
    }
    return undefined;
  });

  wrap(<settings.Content />);
  expect(await screen.findByText("ghp_••••••••0oQi")).toBeInTheDocument();
  const loadMore = screen.getByRole("button", { name: "Load more" });
  await userEvent.click(loadMore);
  expect(await screen.findByText("sk_l••••••••9999")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
});

it("chunks redact requests over 200 findings into batches", async () => {
  const many = Array.from({ length: 205 }, (_, i) => `f-${i}`);
  await secretScanApi.redact(many);

  const calls = request.mock.calls.filter(([p]) => p === "/api/secret-scan/findings/redact");
  expect(calls).toHaveLength(2);
  expect(JSON.parse((calls[0]![1] as { body: string }).body).finding_ids).toHaveLength(200);
  expect(JSON.parse((calls[1]![1] as { body: string }).body).finding_ids).toHaveLength(5);
});
