import test from "node:test";
import assert from "node:assert/strict";
import { createApp } from "../server.mjs";
import { filterFeedback, loadFeedback } from "../src/filter.mjs";

test("dataset contains 12 fictional feedback entries", () => {
  const items = loadFeedback();
  assert.equal(items.length, 12);
});

test("filtering Status=Open and Category=Billing yields exact 3 demo rows", () => {
  const items = loadFeedback();
  const filtered = filterFeedback(items, { status: "Open", category: "Billing" });
  assert.deepEqual(
    filtered.map((item) => item.id),
    ["FB-101", "FB-106", "FB-111"],
  );
});

test("GET /api/feedback returns filtered count and total", async () => {
  const server = createApp();
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();

  try {
    const res = await fetch(`http://127.0.0.1:${port}/api/feedback?status=Open&category=Billing`);
    assert.equal(res.status, 200);
    const body = await res.json();
    assert.equal(body.total, 12);
    assert.equal(body.filteredCount, 3);
    assert.deepEqual(
      body.items.map((item) => item.id),
      ["FB-101", "FB-106", "FB-111"],
    );
  } finally {
    server.closeAllConnections?.();
    await new Promise((resolve) => server.close(resolve));
  }
});
