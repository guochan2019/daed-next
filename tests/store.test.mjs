import test from "node:test";
import assert from "node:assert/strict";
import { apiFetch, store, formatBytes } from "../web/js/store.js";

test("observations do not rebase a local draft onto an unrelated revision", async t => {
  store.state = { revision: "draft" };
  t.after(() => { store.state = null; });
  const fetch = t.mock.method(globalThis, "fetch", async () =>
    Response.json({ ok: true, revision: "remote" }));
  for (const path of ["/api/v1/nodes/probe", "/api/v1/geodata/update", "/api/v1/config/render"]) {
    await apiFetch(path, { method: "POST" });
    assert.equal(store.state.revision, "draft");
  }
  await apiFetch("/api/v1/snapshots", { method: "POST" });
  assert.equal(fetch.mock.calls.at(-1).arguments[1].headers["If-Match"], "draft");
  assert.equal(store.state.revision, "remote");
  const delayed = apiFetch("/api/v1/snapshots", { method: "POST" });
  store.state.revision = "newer";
  await delayed;
  assert.equal(store.state.revision, "newer");
});

test("fractional rates and invalid samples keep valid units", () => {
  assert.equal(formatBytes(0.8), "1 B");
  assert.equal(formatBytes(Infinity), "0 B");
  assert.equal(formatBytes("invalid"), "0 B");
  assert.equal(formatBytes(1024), "1.00 KB");
});
