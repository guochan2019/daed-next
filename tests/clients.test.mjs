import assert from "node:assert/strict";
import test from "node:test";
import { clientScope, setClientPolicy } from "../web/js/clients.js";
import { afterNetworkExemptions, insertRoutingPreset, ROUTING_PRESETS } from "../web/js/presets.js";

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

test("select a named group and preserve the legacy proxy fallback", () => {
  const st = state();
  const device = { ip: "192.168.1.25", mac: "02:11:22:33:44:55" };
  st.groups.push({ enabled: true, name: "streaming" });
  for (const choice of ["group:streaming", "streaming", "proxy"]) {
    assert.equal(setClientPolicy(device, choice, st), undefined);
    assert.equal(st.routing.rules[4].outbound, choice === "proxy" ? "proxy" : "streaming");
    assert.equal(st.routing.rules.length, 6);
  }
  st.groups[0].enabled = false;
  const before = structuredClone(st);
  assert.match(setClientPolicy(device, "group:proxy", st), /停用/);
  assert.deepEqual(st, before);
  setClientPolicy(device, "proxy", st);
  assert.equal(st.routing.rules[4].outbound, "streaming");
});

test("a non-direct pname or private rule cannot move the insertion point", () => {
  const { rules } = state().routing;
  for (const outbound of ["block", "proxy"]) {
    rules.push({ rawExpr: "pname(browser)", outbound }, { rawExpr: "dip(geoip:private)", outbound });
  }
  assert.equal(afterNetworkExemptions(rules), 4);
  rules.push({ rawExpr: "pname(netifd)", outbound: "must_direct" });
  assert.equal(afterNetworkExemptions(rules), rules.length);
});

test("device rule names prefer persistent aliases using MAC or private IP", () => {
  for (const device of [{mac:"02:AA:BB:CC:DD:12", ip:"192.168.1.12"}, {ip:"fd00::12"}]) {
    const st = state();
    const key = device.mac ? "mac:" + device.mac.toLowerCase() : "ip:" + device.ip;
    st.clientMeta = {[key]: {alias:"客厅电视", hidden:true}};
    setClientPolicy({...device, hostname:"Apple-TV"}, "direct", st);
    assert.equal(st.routing.rules[4].name, "终端设备 客厅电视 (" + (device.mac || device.ip) + ")");
  }
});

test("routed scope retains idle dedicated devices and excludes hidden counters", () => {
  const st = state();
  const devices = [
    {ip: "10.0.0.1", online: true, routed: true, activeConns: 4, downloadBps: 120, uploadBps: 30},
    {ip: "10.0.0.2", online: true, mac: "02:AA:BB:CC:DD:12"},
    {ip: "10.0.0.3", online: false},
    {ip: "10.0.0.4", online: true},
    {ip: "10.0.0.5", online: true, routed: true, activeConns: 100, downloadBps: 500, uploadBps: 80},
    {ip: "10.0.0.6", online: true},
  ];
  st.clientMeta = {"ip:10.0.0.5": {hidden: true}, "ip:10.0.0.6": {hidden: true}};
  st.routing.rules.push({enabled: true, rawExpr: "mac('02:aa:bb:cc:dd:12')", outbound: "block"});
  setClientPolicy(devices[2], "group:proxy", st);
  const scoped = clientScope(devices, st, "routed");
  assert.deepEqual(scoped.visible, devices.slice(0,3));
  assert.equal(scoped.skipped, 1);
  assert.equal(scoped.online, 2);
  assert.equal(scoped.activeConns, 4);
  assert.equal(scoped.downloadBps, 120);
  assert.equal(scoped.uploadBps, 30);
  const all = clientScope(devices, st, "all");
  assert.deepEqual(all.visible, devices.slice(0,4));
  assert.equal(all.online, 3);
  assert.equal(all.skipped, 0);
  st.clientMeta["mac:02:aa:bb:cc:dd:12"] = {hidden: true};
  setClientPolicy(devices[2], "default", st);
  const filtered = clientScope(devices, st, "routed");
  assert.deepEqual(filtered.visible, [devices[0]]);
  assert.equal(filtered.skipped, 2);
});

test("disabled and compound rules do not grant an idle device dedicated status", () => {
  const st = state();
  st.routing.rules.push({enabled: false, rawExpr: "sip('10.0.0.2')", outbound: "block"},
    {enabled: true, rawExpr: "sip('10.0.0.2') && dport(443)", outbound: "proxy"});
  const scoped = clientScope([{ip:"10.0.0.2", online:true}], st, "routed");
  assert.equal(scoped.visible.length, 0);
  assert.equal(scoped.skipped, 1);
  assert.equal(scoped.online, 0);
});
