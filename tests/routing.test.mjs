import assert from "node:assert/strict";
import test from "node:test";
import {
  ROUTING_PRESETS, buildGroupFilterPreview, insertRoutingPreset, matchNodesForGroup,
  renderRoutingDSLFromRules,
} from "../web/js/presets.js";

const preset = ROUTING_PRESETS.find(p => p.id === "block-quic");
const block = "l4proto(udp) && dport(443) && !dip(geoip:cn) -> block";

test("DSL and visual presets follow the last active network exemption, even after intervening rules", () => {
  const rules = [
    { rawExpr: "pname(dnsmasq)", outbound: "must_direct" },
    { rawExpr: "dip(224.0.0.0/3, 'ff00::/8')", outbound: "direct" },
    { rawExpr: "dip(geoip:private)", outbound: "direct" },
    { rawExpr: "domain(geosite:private)", outbound: "direct" },
    { rawExpr: "domain(geosite:cn)", outbound: "direct", name: "国内直连" },
    { rawExpr: "pname(test)", outbound: "must_direct", enabled: false },
  ];
  const dsl = { mode: "dsl", rawDsl: renderRoutingDSLFromRules(rules, "direct") };
  const visual = { mode: "visual", rules, fallback: "direct" };
  for (const rt of [dsl, visual]) {
    assert.ok(insertRoutingPreset(preset, rt, []).changed);
    assert.ok(!insertRoutingPreset(preset, rt, []).changed);
  }
  assert.equal(visual.rules[4].outbound, "block");
  assert.ok(dsl.rawDsl.includes("domain(geosite:private) -> direct\n" + block + "\n# 国内直连\ndomain(geosite:cn) -> direct"));
});

test("comments, nested DNS, and lines outside routing never affect preset placement", () => {
  const source = [
    "dns {", "  routing {", "    request { fallback: local }", "  }", "}",
    "routing { # start", "  dip(geoip:private) -> direct # LAN", "  # rule name",
    "  domain(geosite:cn) -> direct", "  # pname(ignore) -> must_direct", "  # " + block,
    "  fallback: direct", "}", "pname(outside) -> must_direct",
  ];
  const rt = { mode: "dsl", rawDsl: source.join("\n") };
  insertRoutingPreset(preset, rt, []);
  source.splice(7, 0, "  " + block);
  assert.equal(rt.rawDsl, source.join("\n"));
});

test("generated subscription and region name lists keep their intersection in raw mode", () => {
  const pool = [
    { tag: "a", subId: "one", region: "US" },
    { tag: "b", subId: "one", region: "HK" },
    { tag: "c", subId: "two", region: "US" },
  ];
  const group = { filter: { subIds: ["one"], regions: ["US"] } };
  const raw = buildGroupFilterPreview(group, pool);
  assert.equal(raw, "filter: name(a, b) && name(a, c)");
  const rawGroup = { mode: "raw", rawFilterDsl: "# filter: name(b)\n" + raw + " # US" };
  assert.deepEqual(matchNodesForGroup(rawGroup, pool), [pool[0]]);
  assert.deepEqual(matchNodesForGroup({ mode: "raw", rawFilterDsl: "filter: name(regex: '^$')" }, pool), []);
});

test("raw alias lookup uses the Go compiler's enabled order, suffixes and Unicode code points", () => {
  const pool = ["x", "x", "x", "x_2", "🚀JP"].map((tag, id) => ({ tag, id, enabled: id !== 0 }));
  function ids(expression) {
    return matchNodesForGroup({ mode: "raw", rawFilterDsl: expression }, pool).map(n => n.id);
  }
  assert.deepEqual(ids("filter: name(x)"), [1]);
  assert.deepEqual(ids("name(x_2)"), [2]);
  assert.deepEqual(ids("filter: name(x_2_2, _JP)"), [3, 4]);
  assert.deepEqual(ids("filter: name(x) && name(x_2)"), []);
  assert.deepEqual(ids("filter: name(x) && name(regex: 'foo')"), [1, 2, 3, 4]);
});
