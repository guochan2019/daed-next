import assert from "node:assert/strict";
import test from "node:test";
import { estimateHealthCheckLoad, parseDurationSeconds } from "../web/js/presets.js";

function estimate(size, interval, groups = [{}]) {
  const pool = Array.from({ length: size }, (_, i) => ({
    id: "id" + i, tag: "tag" + i, name: "node" + i, region: i % 2 ? "JP" : "US",
  }));
  return estimateHealthCheckLoad({ global: {checkInterval: interval}, groups }, pool);
}

test("duration parses full units and rejects partial, malformed and non-string input", () => {
  for (const [raw, seconds] of Object.entries({
    "30s": 30, "300s": 300, "5m": 300, "10m": 600, "1m30s": 90, "1h": 3600,
    " 1h2m3s ": 3723, "500ms": 0.5, "1.5m": 90,
  })) assert.equal(parseDurationSeconds(raw), seconds);
  for (const raw of ["", "30", "-10s", "5x", "1m30", "s", "30s!", "2m 4s", null, 60]) {
    assert.equal(parseDurationSeconds(raw), 0);
  }
});

test("a pinned ID or legacy tag counts once, even if its original filter is broad", () => {
  const result = estimate(80, "", [
    { policy: "fixed", pinnedNodeId: "id2", mode: "raw", rawFilterDsl: "filter: name(tag2)" },
    { policy: "fixed", pinnedNodeTag: "tag1" },
    { enabled: false, checkInterval: "30s" },
  ]);
  assert.deepEqual(result.groups.map(g => g.count), [1,1]);
  assert.equal(result.totalChecks, 2);
  assert.equal(result.minIntervalSec, 300);
  assert.equal(result.riskLevel, "low");
});

test("custom DSL and missing pins stay unknown, enabled groups honor overrides and shared pools", () => {
  const result = estimate(24, "10m", [
    { mode: "raw", rawFilterDsl: "filter: name(tag1)", checkInterval: "5m" },
    { policy: "fixed", pinnedNodeId: "missing", pinnedNodeTag: "tag1" },
    { filter: { regions: ["JP"] } },
    { filter: { regions: ["JP"] }, checkInterval: "bad" },
  ]);
  assert.deepEqual(result.groups.map(g => g.count), [null,null,12,12]);
  assert.equal(result.totalChecks, 24);
  assert.equal(result.minIntervalSec, 300);
  assert.equal(result.riskLevel, "low");
  assert.equal(estimate(100, "30s", []).minIntervalSec, 0);
});

test("risk thresholds include per-group load, combined load, and short intervals", () => {
  for (const [size, interval, risk] of [
    [19,"120s","low"], [20,"300s","medium"], [14,"30s","medium"], [15,"30s","high"],
    [15,"120s","low"], [59,"5m","medium"], [60,"5m","high"], [60,"301s","medium"],
  ]) assert.equal(estimate(size, interval).riskLevel, risk, size + " at " + interval);
  assert.equal(estimate(15,"600s",[{},{}]).riskLevel,"medium");
  assert.equal(estimate(30,"600s",[{}, {checkInterval:"300s"}]).riskLevel,"high");
  assert.equal(estimate(8,"600s",[{}, {checkInterval:"1m30s"}]).riskLevel,"high");
});
