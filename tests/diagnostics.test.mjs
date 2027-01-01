import { test } from "node:test";
import assert from "node:assert/strict";
import {
  getRecommendations,
  observeNodeHealth,
  rankCandidates,
  isFreshProbe,
} from "../web/js/group-insights.js";
import { recentFlows, replayInput } from "../web/js/analysis.js";

const now = Date.parse("2026-01-01T12:00:00Z");
const nodes = ["A", "B", "C", "D"].map((id, index) => ({
  id,
  uri: "fixture://" + id,
  address: index < 2 ? "a.test" : id + ".test",
  port: 443,
}));
const sample = (ms, at, method = "tcp") => ({
  alive: ms > 0,
  status: ms > 0 ? "ok" : "error",
  method,
  latencyMs: ms,
  checkedAt: new Date(at).toISOString(),
});
const reset = () => observeNodeHealth({ nodes: [] }, () => null);

test("prefer a stable node, deduplicate a timestamp, and require a different backup endpoint", () => {
  reset();
  observeNodeHealth({ nodes }, (n) => sample(n.id === "D" ? 0 : 40, now - 10000));
  const results = [40, 45, 60, 9];
  for (let i = 0; i < 3; i++) observeNodeHealth({ nodes }, (n) => sample(results[nodes.indexOf(n)], now));
  const ranked = rankCandidates(nodes, now);
  const { best, backup } = getRecommendations(ranked);
  assert.equal(best.node.id, "A");
  assert.equal(best.count, 2);
  assert.equal(backup.node.id, "C");
  assert.equal(ranked.at(-1).node.id, "D");
  assert.equal(getRecommendations(rankCandidates(nodes, now + 601000)).best, undefined);
});

test("failed probes, remote TLS alerts, disabled nodes and replaced credentials never become picks", () => {
  reset();
  observeNodeHealth({ nodes }, (n) => sample(n.id === "C" ? 0 : 8, now, n.id === "A" ? "tls-alert" : "http"));
  const updated = nodes.map((n) => ({
    ...n,
    enabled: n.id !== "D",
    uri: n.id === "B" ? "test://changed" : n.uri,
  }));
  observeNodeHealth({ nodes: updated }, () => null);
  assert.equal(getRecommendations(rankCandidates(updated, now)).best, undefined);
  assert.equal(isFreshProbe(sample(3, now, "tls-alert"), now), false);
  assert.equal(isFreshProbe(sample(3, now, "tcp"), now), true);
});

test("recent flows respect hidden devices and preserve dual-stack targets and source ports", () => {
  const row = {
    ip: "192.168.0.7",
    hostname: "pc",
    recentConns: [{ target: "[2001:db8::1]:8443", sourceIP: "fd00::5", sourcePort: 39000, network: "tcp6" }],
  };
  assert.deepEqual(recentFlows([row], { "ip:192.168.0.7": { hidden: true } }), []);
  const [flow] = recentFlows([row], {});
  const input = replayInput(flow);
  assert.deepEqual(
    [input.destination, input.port, input.protocol, input.source, input.sourcePort],
    ["2001:db8::1", 8443, "tcp", "fd00::5", 39000],
  );
  assert.equal(
    replayInput({ ...flow, target: "example.test:443", targetIP: "192.0.2.2" }).domain,
    "example.test",
  );
  assert.equal(replayInput({ ...flow, target: "invalid" }), null);
});
