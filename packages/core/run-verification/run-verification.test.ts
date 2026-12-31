// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient, ApiError, SecondFactorCancelledError, type SecondFactorPrompt } from "../api/client";
import { RUN_VERIFICATION_UNAVAILABLE } from "../api/schemas";
import type { RunVerification } from "../types";
import { isHeldRun, isVerifiedFor } from "./queries";

afterEach(() => vi.unstubAllGlobals());

const proof = { method: "totp" as const, code: "123456" };
const required = { status: 403, body: { error: "verify", code: "second_factor_required" } };

/** Answers each request with the next reply and records the second step it carried. */
function server(...replies: { status: number; body: unknown }[]) {
  const sent: (string | undefined)[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
    sent.push((init.headers as Record<string, string>)["X-Second-Factor"]);
    const reply = replies.shift();
    if (!reply) throw new Error("unexpected request");
    return new Response(reply.status === 204 ? null : JSON.stringify(reply.body), {
      status: reply.status,
      headers: { "Content-Type": "application/json" },
    });
  }));
  return sent;
}

function clientWith(prompt?: SecondFactorPrompt) {
  const client = new ApiClient("https://api.example.test");
  const asked = vi.fn();
  const uninstall = prompt
    ? client.setSecondFactorPrompt((attempt) => {
        asked();
        return prompt(attempt);
      })
    : () => {};
  return { client, asked, uninstall };
}

describe("a request that needs a second step", () => {
  it("is sent again with the answer", async () => {
    const sent = server(required, { status: 204, body: null });
    const { client, asked } = clientWith((attempt) => attempt(proof));
    await client.setRunVerification("runtime-1", 1800);
    expect(asked).toHaveBeenCalledTimes(1);
    expect(sent).toEqual([undefined, JSON.stringify(proof)]);
  });

  it("lets the prompt ask again after a wrong code, without a second prompt", async () => {
    const wrong = { status: 401, body: { error: "wrong code", code: "invalid_code" } };
    const sent = server(required, wrong, required, { status: 204, body: null });
    const { client, asked } = clientWith(async (attempt) => {
      await expect(attempt(proof)).rejects.toBeInstanceOf(ApiError);
      // Even the same refusal reaches the prompt that is already open.
      await expect(attempt(proof)).rejects.toMatchObject({ status: 403 });
      return attempt(proof);
    });
    await client.setRunVerification("runtime-1", null);
    expect(asked).toHaveBeenCalledTimes(1);
    expect(sent).toHaveLength(4);
  });

  it("rejects when the person gives up, and sends nothing more", async () => {
    const sent = server(required);
    const { client } = clientWith(() => Promise.reject(new SecondFactorCancelledError("cancelled")));
    await expect(client.setRunVerification("runtime-1", 1800)).rejects.toBeInstanceOf(SecondFactorCancelledError);
    expect(sent).toHaveLength(1);
  });

  it("fails like any other request where nothing can ask", async () => {
    server(required, required);
    await expect(clientWith().client.setRunVerification("runtime-1", 1800)).rejects.toMatchObject({ status: 403 });
    const { client, uninstall } = clientWith((attempt) => attempt(proof));
    uninstall();
    await expect(client.setRunVerification("runtime-1", 1800)).rejects.toMatchObject({ status: 403 });
  });

  it("does not ask for any other refusal", async () => {
    server({ status: 403, body: { error: "no", code: "session_required" } });
    const { client, asked } = clientWith((attempt) => attempt(proof));
    await expect(client.setRunVerification("runtime-1", 1800)).rejects.toMatchObject({ status: 403 });
    expect(asked).not.toHaveBeenCalled();
  });
});

describe("reading held runs", () => {
  it("treats a server without the feature as having none", async () => {
    server({ status: 404, body: {} });
    expect(await clientWith().client.getRunVerification()).toEqual(RUN_VERIFICATION_UNAVAILABLE);
  });

  it("keeps the readable rows of a malformed answer", async () => {
    server({
      status: 200,
      body: {
        available: true,
        machines: [{ runtime_id: "runtime-1", window_seconds: 1800 }, { window_seconds: 60 }],
        held_runs: [{ task_id: "task-1", agent_id: "agent-1", runtime_id: "runtime-1" }, null],
      },
    });
    const answer = await clientWith().client.getRunVerification();
    expect(answer.machines).toEqual([{ runtime_id: "runtime-1", window_seconds: 1800, verified_until: null }]);
    expect(answer.held_runs).toMatchObject([{ task_id: "task-1", issue_id: null, summary: "" }]);
  });
});

it("knows a held run from one that waits for something else", () => {
  expect(isHeldRun({ status: "deferred", needs_verification_from: "user-1" })).toBe(true);
  expect(isHeldRun({ status: "deferred" })).toBe(false);
  expect(isHeldRun({ status: "queued", needs_verification_from: "user-1" })).toBe(false);
});

it("counts a machine as verified only until its time", () => {
  const now = Date.parse("2026-06-01T10:00:00Z");
  const data: RunVerification = {
    available: true,
    machines: [
      { runtime_id: "valid", window_seconds: 1800, verified_until: "2026-06-01T10:20:00Z" },
      { runtime_id: "over", window_seconds: 1800, verified_until: "2026-06-01T10:00:00Z" },
      { runtime_id: "never", window_seconds: 1800, verified_until: null },
    ],
    held_runs: [],
  };
  expect(isVerifiedFor(data, ["valid"], now)).toBe(true);
  expect(isVerifiedFor(data, ["valid", "over"], now)).toBe(false);
  expect(isVerifiedFor(data, ["never"], now)).toBe(false);
  // It stopped asking since the run was held.
  expect(isVerifiedFor(data, ["valid", "unprotected"], now)).toBe(true);
});

describe("new instructions that wait for the viewer", () => {
  const change = {
    id: "change-1", agent_id: "agent-1", agent_name: "Atlas", submitted_by_agent_id: "agent-2",
    before: "Be brief.", after: "", outdated: false,
  };
  const reply = (body: unknown, status = 200) => server({ status, body });
  const load = () => clientWith().client.getInstructionChange("change-1");

  it("reads them, whatever a newer server adds or leaves out around the texts", async () => {
    reply({ ...change, extra: true });
    await expect(load()).resolves.toMatchObject(change);
    reply({ id: "change-1", agent_id: "agent-1", before: "a", after: "b" });
    await expect(load()).resolves.toMatchObject({ agent_name: "", submitted_by_agent_id: "", outdated: false });
  });

  // Confirming puts the stored text into effect, so it has to be on screen.
  it("is an error, never a change to confirm, without both texts", async () => {
    for (const body of [{ ...change, after: undefined }, { ...change, before: null }, {}, null]) {
      reply(body);
      await expect(load()).rejects.toThrow();
    }
  });

  it("is null once they no longer wait for the viewer", async () => {
    for (const status of [404, 403]) {
      reply({ error: "gone" }, status);
      await expect(load()).resolves.toBeNull();
    }
  });
});
