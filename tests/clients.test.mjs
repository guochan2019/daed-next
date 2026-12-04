import assert from "node:assert/strict";
import test from "node:test";
import { setClientPolicy } from "../web/js/clients.js";
import { insertRoutingPreset, ROUTING_PRESETS } from "../web/js/presets.js";

function state() {
  const rules = ["pname(netifd)", "l4proto(udp) && dport(123)", "dip(geoip:private, 224.0.0.0/3)", "domain(geosite:private)", "domain(geosite:cn)"]
    .map((rawExpr, i) => ({ id: "import-" + i, enabled: true, outbound: "direct", rawExpr }));
  return { routing: { rules, mode: "visual" }, groups: [{ enabled: true, name: "proxy" }] };
}

test("client policy preserves LAN access and requires confirmation", () => {
  const st = state();
  const device = { ip: "192.168.1.2", mac: "02:11:22:33:44:55", hostname: "平板" };
  const initial = structuredClone(st);
  globalThis.window = { confirm: () => false };
  setClientPolicy(device, "block", st);
  assert.deepEqual(st, initial);
  globalThis.window.confirm = () => true;
  for (const choice of ["block", "proxy"]) {
    setClientPolicy(device, choice, st);
    assert.deepEqual(st.routing.rules.slice(0,4), initial.routing.rules.slice(0,4));
    assert.equal(st.routing.rules[4].name, "终端设备 平板 (02:11:22:33:44:55)");
    assert.equal(st.routing.rules[4].outbound, choice);
    assert.equal(st.routing.rules.length, 6);
  }
  setClientPolicy(device, "default", st);
  assert.deepEqual(st, initial);
  setClientPolicy({ip:device.ip}, "direct", st);
  assert.equal(st.routing.rules[4].name, "终端设备 192.168.1.2");
  assert.equal(st.routing.rules[4].conditions[0].field, "sip");
});

test("preset placement uses expressions instead of fixed IDs", () => {
  const st = state();
  const preset = ROUTING_PRESETS.find(p => p.id === "telegram");
  insertRoutingPreset(preset, st.routing, st.groups, { hasTelegramIP: true });
  assert.equal(st.routing.rules[4].conditions[0].value, "geosite:telegram");
  assert.equal(st.routing.rules[6].rawExpr, "domain(geosite:cn)");
});

test("an intervening rule cannot put a new device block ahead of private networks", () => {
  const st = state();
  st.routing.rules.splice(1, 0, { id: "multicast", enabled: true, outbound: "direct",
    rawExpr: "dip(224.0.0.0/3, 'ff00::/8')" });
  globalThis.window = { confirm: () => true };
  setClientPolicy({ ip: "192.168.1.25" }, "block", st);
  assert.equal(st.routing.rules[4].rawExpr, "domain(geosite:private)");
  assert.equal(st.routing.rules[5].outbound, "block");
});
