// Run separately with Node 22+, Playwright and Chrome: node tests/panel.browser.cjs
// All assets come from web/ and all API requests are intercepted. No server required.
const { test, before, after } = require("node:test");
const assert = require("node:assert/strict");
const { join } = require("node:path");
const { chromium } = require("playwright");

const origin = "https://panel.test";
const state = {
  revision: "1", global: {}, dns: { upstreams: [] },
  routing: { mode: "visual", fallback: "direct", rules: [] },
  groups: [{ name: "proxy", enabled: true, policy: "min", filter: {} }],
  subscriptions: [{ id: "s", tag: "test", url: "https://sub.test/", enabled: true }],
  nodes: [{ id: "n", tag: "demo", name: "Demo", subId: "s", uri: "test://example", enabled: true }],
};
const replies = {
  "config/render": { configDae: "routing {\n  fallback: direct\n}" },
  rulesets: { ok: true, ruleSets: [], files: [] },
  connectivity: { targets: [] },
  stats: {},
  usage: {ok:true, mode:"preview", mock:true, day:{date:"2026-12-31",hour:0,known:false,hours:Array(24).fill({known:false,download:0,upload:0})}},
};
let browser;
before(async () => { browser = await chromium.launch({ channel: "chrome" }); });
after(async () => browser?.close());

async function panel(t, overrides = {}, extra = {}) {
  const page = await browser.newPage({ serviceWorkers: "block" });
  const bootstrap = { state: { ...state, ...overrides }, stats: { mockMode: true }, ...extra };
  t.after(() => page.close());
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/*", route => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) return route.abort();
    const path = url.pathname;
    if (path.startsWith("/api/v1/")) {
      const json = path === "/api/v1/bootstrap" ? bootstrap : replies[path.slice("/api/v1/".length)];
      if (json) return route.fulfill({ json });
      errors.push("Unexpected request " + path);
      return route.abort();
    }
    return route.fulfill({ path: join(__dirname, "../web", path === "/" ? "index.html" : path) });
  });
  await page.goto(origin);
  await page.locator("[data-pick-id]").first().waitFor();
  t.after(() => assert.deepEqual(errors, []));
  return page;
}

// Hold one response until the user has finished the intervening action.
async function delayedClick(page, selector, endpoint, during, json) {
  const url = origin + "/api/v1/" + endpoint;
  const release = Promise.withResolvers();
  await page.route(url, async route => {
    await release.promise;
    await route.fulfill({ json });
  }, { times: 1 });
  let response;
  try {
    await Promise.all([page.waitForRequest(url), page.click(selector)]);
    await during();
    response = page.waitForResponse(url);
  } finally {
    release.resolve();
  }
  assert.equal(await (await response).finished(), null);
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
}

async function recordSaves(page) {
  const saves = [];
  await page.route(origin + "/api/v1/state", route => {
    const { state } = route.request().postDataJSON();
    saves.push(state);
    return route.fulfill({ json: { ok: true, state } });
  });
  return saves;
}

test("switching an outbound cannot submit or discard a config.dae draft", async t => {
  const page = await panel(t);
  const saves = await recordSaves(page);
  const draft = "# keep this draft";
  await page.click('[data-tab="system"]');
  await page.click('[data-sys-tab="configfile"]');
  await page.fill("#cfg-raw-editor", draft);
  await page.click('[data-tab="overview"]');
  await page.click('[data-pick-id="n"]');
  await page.locator("#btn-save-apply:enabled").waitFor();
  await page.click('[data-tab="system"]');
  assert.equal(await page.inputValue("#cfg-raw-editor"), draft);
  assert.equal(saves.length, 0);
  assert.ok(await page.isVisible("#unsaved-indicator"));
  assert.match(await page.textContent("#toast-stack"), /config\.dae/);
});

test("clicking the active DSL tab preserves edits", async t => {
  const page = await panel(t);
  await page.click('[data-tab="rules"]');
  await page.click("#rt-dsl");
  await page.fill("#rt-dsl-area", "fallback: block");
  await page.click("#rt-dsl");
  assert.equal(await page.inputValue("#rt-dsl-area"), "fallback: block");
});

test("a late DSL parse cannot replace newer text", async t => {
  const page = await panel(t);
  await page.click('[data-tab="rules"]');
  await page.click("#rt-dsl");
  await page.fill("#rt-dsl-area", "fallback: proxy");
  await delayedClick(page, "#rt-parse-back", "routing/parse-dsl",
    () => page.fill("#rt-dsl-area", "fallback: block"),
    { ok: true, rules: [], fallback: "proxy" });
  assert.ok(await page.isVisible("#rt-dsl-area"));
  assert.equal(await page.inputValue("#rt-dsl-area"), "fallback: block");
});

test("subscription refresh does not navigate back to the nodes page", async t => {
  const page = await panel(t);
  await page.click('[data-tab="proxies"]');
  const nodes = [{ ...state.nodes[0], name: "Updated demo" }];
  await delayedClick(page, "[data-sub-sync]", "subscriptions/parse",
    () => page.click('[data-tab="groups"]'),
    { ok: true, addedCount: 1, state: { ...state, revision: "2", nodes } });
  assert.ok(await page.isVisible('[data-tab="groups"].active'));
  assert.ok(await page.isVisible("#g-name"));
  await page.click('[data-tab="proxies"]');
  assert.equal(await page.textContent(".nd-name"), "Updated demo");
});

test("cancelling an outbound switch keeps the pending form change", async t => {
  const page = await panel(t);
  const saves = await recordSaves(page);
  await page.click('[data-tab="groups"]');
  await page.fill("#g-desc", "Pending edit");
  await page.click('[data-tab="overview"]');
  let prompt;
  page.once("dialog", dialog => { prompt = dialog.type(); return dialog.dismiss(); });
  await page.click('[data-pick-id="n"]');
  assert.equal(prompt, "confirm");
  assert.equal(await page.getAttribute('[data-pick-id="n"]', "aria-pressed"), "false");
  await page.click('[data-tab="groups"]');
  assert.equal(await page.inputValue("#g-desc"), "Pending edit");
  assert.ok(await page.isVisible("#unsaved-indicator"));
  assert.equal(saves.length, 0);
});

test("Ctrl+S commits a focused group rename and updates its references", async t => {
  const routing = {
    mode: "visual", fallback: "proxy", rules: [{ outbound: "proxy" }, { outbound: "direct" }],
    rawDsl: "domain(example.test) -> proxy # proxy\nfallback: proxy",
  };
  const page = await panel(t, { routing });
  const saves = await recordSaves(page);
  await page.click('[data-tab="groups"]');
  await page.fill("#g-name", "renamed");
  await page.keyboard.press("Control+s");
  await page.locator('#apply-status[data-phase="success"]').waitFor();
  assert.equal(saves.length, 1);
  assert.equal(saves[0].groups[0].name, "renamed");
  assert.equal(saves[0].routing.fallback, "renamed");
  assert.deepEqual(saves[0].routing.rules.map(r => r.outbound), ["renamed", "direct"]);
  assert.equal(saves[0].routing.rawDsl, "domain(example.test) -> renamed # proxy\nfallback: renamed");
});

test("blank, reserved and duplicate group names block keyboard save", async t => {
  const page = await panel(t, { groups: [...state.groups, { ...state.groups[0], name: "other" }] });
  const saves = await recordSaves(page);
  await page.click('[data-tab="groups"]');
  for (const invalid of ["  ", "direct", "other"]) {
    await page.fill("#g-name", invalid);
    await page.keyboard.press("Control+s");
    assert.ok(await page.isVisible("#g-name:invalid:focus"));
  }
  assert.equal(saves.length, 0);
});

test("node filters combine, reset and recover after deleting the last protocol match", async t => {
  const nodes = [
    { ...state.nodes[0], protocol: "vless" },
    { ...state.nodes[0], id: "b", name: "Second", protocol: "ss", region: "JP" },
    { ...state.nodes[0], id: "c", name: "Manual", subId: "", protocol: "vless" },
  ];
  const page = await panel(t, { nodes });
  const names = page.locator(".nd-name");
  await page.click('[data-tab="proxies"]');
  await page.selectOption("#nd-source", "__manual");
  assert.deepEqual(await names.allTextContents(), ["Manual"]);
  await page.selectOption("#nd-source", "s");
  await page.selectOption("#nd-proto", "vless");
  assert.deepEqual(await names.allTextContents(), ["Demo"]);
  await page.selectOption("#nd-region", "JP");
  await page.fill("#nd-search", "Second");
  assert.equal(await names.count(), 0);
  await page.click("#nd-reset");
  assert.equal(await names.count(), 3);
  assert.ok(await page.isDisabled("#nd-reset"));
  assert.equal(await page.isVisible("#unsaved-indicator"), false);
  await page.selectOption("#nd-proto", "ss");
  await page.click('[data-nd-del="b"]');
  assert.equal(await page.inputValue("#nd-proto"), "ALL");
  assert.deepEqual(await names.allTextContents(), ["Demo", "Manual"]);
});

test("a folded overview mounts two rows including the pin and searches the full pool", async t => {
  const nodes = Array.from({ length: 120 }, (_, i) =>
    ({ ...state.nodes[0], id: String(i), tag: "tag" + i, name: "Node " + i }));
  const groups = [{ ...state.groups[0], policy: "fixed", pinnedNodeId: "119" }];
  const page = await panel(t, { nodes, groups });
  const cards = page.locator("[data-pick-id]");
  const folded = await cards.count();
  assert.ok(folded < nodes.length);
  assert.equal(await cards.evaluateAll(els => new Set(els.map(el => el.offsetTop)).size), 2);
  assert.ok(await page.isVisible('[data-pick-id="119"][aria-pressed="true"]'));
  await page.fill("[data-outbound-search]", "node 118");
  assert.equal(await cards.count(), 1);
  assert.equal(await cards.getAttribute("data-pick-id"), "118");
  await page.fill("[data-outbound-search]", "");
  await page.click("[data-toggle-nodes]");
  assert.equal(await cards.count(), nodes.length);
  await page.click("[data-toggle-nodes]");
  assert.equal(await cards.count(), folded);
  assert.ok(await page.isVisible('[data-pick-id="119"][aria-pressed="true"]'));
});

test("mobile navigation restores focus on Escape and unlocks the workspace at desktop width", async t => {
  const page = await panel(t);
  const resize = width => page.setViewportSize({ width, height: 720 });
  const menu = page.locator("#btn-mobile-menu");
  await resize(320);
  await menu.click();
  assert.ok(await page.isVisible(".workspace[inert]"));
  assert.ok(await page.isVisible(".nav-btn.active:focus"));
  await page.keyboard.press("Escape");
  assert.ok(await page.isVisible("#btn-mobile-menu:focus"));
  assert.ok(await page.isVisible(".workspace:not([inert])"));
  await menu.click();
  await resize(901);
  await page.locator(".workspace:not([inert])").waitFor();
  assert.equal(await menu.getAttribute("aria-expanded"), "false");
  assert.ok(await page.isVisible(".nav-btn.active:focus"));
  await resize(900);
  assert.equal(await page.isVisible("#sidebar"), false);
  assert.ok(await menu.isVisible());
});

test("DNS migration honors the chosen upstream and keeps the fallback label current", async t => {
  const upstreams = ["local", "old", "backup"].map(tag => ({ tag, url: "udp://192.0.2.1:53" }));
  const dns = { upstreams, requestFallback: "old", responseFallback: "old",
    responseRules: [{ expr: "upstream(old)", target: "accept" }] };
  const page = await panel(t, { dns });
  await page.click('[data-tab="system"]');
  await page.click('[data-up-rm="1"]');
  await page.selectOption("#dns-replacement", "backup");
  await page.click("#m-dup-ok");
  assert.equal(await page.inputValue("#dns-fb"), "backup");
  await page.fill('[data-up-url="1"]', "udp://192.0.2.2:53");
  assert.match(await page.textContent("#dns-fb option:checked"), /192\.0\.2\.2/);
  await page.click("#dns-m-dsl");
  const text = await page.inputValue("#dns-raw-txt");
  assert.equal(text.match(/fallback: backup/g).length, 2);
  assert.match(text, /upstream\(backup\)/);
  assert.doesNotMatch(text, /old/);
});

test("a late or failed DNS parse keeps the user's DSL draft", async t => {
  const page = await panel(t);
  await page.click('[data-tab="system"]');
  await page.click("#dns-m-dsl");
  const draft = "upstream { new: 'udp://192.0.2.2:53' }";
  await delayedClick(page, "#dns-m-vis", "dns/parse-dsl", () => page.fill("#dns-raw-txt", draft),
    { ok: true, dns: { upstreams: [{ tag: "old", url: "udp://192.0.2.1:53" }] } });
  assert.equal(await page.inputValue("#dns-raw-txt"), draft);
  await delayedClick(page, "#dns-parse-back", "dns/parse-dsl", async () => {}, { ok: false, error: "bad" });
  assert.equal(await page.inputValue("#dns-raw-txt"), draft);
});

test("a cancelled quick switch restores the multiple-source label", async t => {
  const groups = [{ ...state.groups[0], filter: { subIds: ["s", "__manual"] } }];
  const page = await panel(t, { groups });
  const saves = await recordSaves(page);
  await page.click('[data-tab="groups"]');
  await page.fill("#g-desc", "Unapplied");
  await page.click('[data-tab="overview"]');
  const current = page.locator("[data-grp-source] option:checked");
  assert.equal(await current.textContent(), "多个来源");
  page.once("dialog", dialog => dialog.dismiss());
  await page.selectOption("[data-grp-source]", "s");
  await page.waitForSelector("[data-grp-source] option:disabled:checked", { state: "attached" });
  assert.equal(await current.textContent(), "多个来源");
  assert.equal(saves.length, 0);
});

test("mobile routing keeps long expressions and all controls within the panel in glass mode", async t => {
  const rules = [{ name: "代理规则", conditions: [{ field: "domain", value: "keyword:" + "a".repeat(150) }], outbound: "proxy" }];
  const page = await panel(t, { routing: { ...state.routing, rules } });
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.click("#btn-theme");
  await page.click("#btn-glass");
  await page.click('[data-tab="rules"]');
  assert.equal(await page.getAttribute('[aria-current="page"]', "data-tab"), "rules");
  for (const width of [320, 390, 768, 1151]) {
    await page.setViewportSize({ width, height: 780 });
    assert.ok(await page.locator(".routing-table").evaluate(table => {
      const wrap = table.parentElement;
      const box = wrap.getBoundingClientRect();
      return wrap.scrollWidth === wrap.clientWidth && [...table.querySelectorAll("button,select,.toggle,.rule-expression")].every(el => {
        const r = el.getBoundingClientRect();
        return r.width > 0 && r.left >= box.left && r.right <= box.right + 1;
      });
    }), "routing overflow at " + width);
  }
});

test("DNS rule form edits, orders and deletes local rules without applying the draft", async t => {
  const upstreams = ["local", "backup"].map(tag => ({tag, url: "udp://192.0.2.1:53"}));
  const dns = {upstreams, requestRules: [{id:"first", enabled:true, expr:"qname(geosite:cn)", target:"local"}]};
  const page = await panel(t, { dns });
  const saves = await recordSaves(page);
  await page.click('[data-tab="system"]');
  await page.fill("#dns-bind", "127.0.0.1:5353");
  await page.click('[data-dns-add="request"]');
  await page.fill("#dns-rule-expr", "qname(test) -> backup");
  await page.click("#dns-rule-save");
  assert.ok(await page.isVisible("#dns-rule-expr:invalid"));
  await page.fill("#dns-rule-expr", "qname(suffix:example.test)");
  await page.selectOption("#dns-rule-target", "reject");
  await page.fill("#dns-rule-comment", "测试例外");
  await page.click("#dns-rule-save");
  await page.click('[data-dns-rows="request"] [data-dns-up="1"]');
  await page.click('[data-dreq-tog="0"] + .toggle-slider');
  await page.click('[data-dns-add="response"]');
  await page.fill("#dns-rule-expr", "upstream(local)");
  await page.selectOption("#dns-rule-target","accept");
  await page.click("#dns-rule-save");
  await page.selectOption("#dns-resp-fb", "backup");
  await page.click('[data-dns-rows="request"] [data-dns-edit="0"]');
  await page.fill("#dns-rule-expr","qname(canceled)");
  await page.keyboard.press("Escape");
  assert.equal(await page.inputValue("#dns-bind"), "127.0.0.1:5353");
  await page.click('[data-dns-rows="request"] [data-dns-edit="1"]');
  await page.click("#dns-rule-remove");
  await page.click("#dns-rule-confirm");
  await page.click("#dns-m-dsl");
  const text = await page.inputValue("#dns-raw-txt");
  assert.match(text, /# 测试例外\s+# \[Disabled\] qname\(suffix:example\.test\) -> reject/);
  assert.doesNotMatch(text, /canceled|geosite:cn/);
  assert.match(text, /upstream\(local\) -> accept\s+fallback: backup/);
  assert.equal(saves.length,0);
});

test("routing editor rejects empty conditions instead of silently dropping them", async t => {
  const page = await panel(t);
  await page.click('[data-tab="rules"]');
  await page.click("#rt-add");
  await page.click("#m-r-addc");
  await page.fill('[data-c-v="1"]', "  ");
  await page.click("#m-s");
  assert.ok(await page.isVisible('[data-c-v="1"]:invalid'));
  await page.fill('[data-c-v="1"]', "443");
  await page.click("#m-s");
  assert.match(await page.textContent(".rule-expression"), /dport\(443\)/);
});

test("subscription refresh preserves a focused group rename, caret and later save", async t => {
  const page = await panel(t, { routing: { ...state.routing, fallback: "proxy" } });
  const saves = await recordSaves(page);
  await page.click('[data-tab="proxies"]');
  await delayedClick(page, "[data-sub-sync]", "subscriptions/parse", async () => {
    await page.click('[data-tab="groups"]');
    await page.fill("#g-name", "renamed");
    await page.locator("#g-name").evaluate(input => input.setSelectionRange(2, 4));
  }, { ok: true, addedCount: 1, state: { ...state, revision: "2" } });
  assert.ok(await page.isVisible("#g-name:focus"));
  assert.equal(await page.inputValue("#g-name"), "renamed");
  assert.deepEqual(await page.locator("#g-name").evaluate(el => [el.selectionStart, el.selectionEnd]), [2, 4]);
  await page.keyboard.press("Control+s");
  await page.locator('#apply-status[data-phase="success"]').waitFor();
  assert.equal(saves[0].groups[0].name, "renamed");
  assert.equal(saves[0].routing.fallback, "renamed");
  assert.equal(saves[0].revision, "2");
});

test("invalid intermediate group names cannot strand routing DSL references", async t => {
  const routing = { ...state.routing, mode: "dsl", rawDsl: "domain(example.test) -> proxy\nfallback: proxy" };
  const page = await panel(t, { routing });
  const saves = await recordSaves(page);
  await page.click('[data-tab="groups"]');
  for (const invalid of ["AI Group", "1bad", "-bad", "中", "a.b"]) {
    await page.fill("#g-name", invalid);
    await page.click("#g-desc");
    assert.equal(await page.textContent(".group-nav-item.active .mono"), "proxy");
    await page.click("#btn-save-apply");
    assert.ok(await page.isVisible("#g-name:invalid:focus"));
  }
  assert.equal(saves.length, 0);
  await page.fill("#g-name", "AI_Group-1");
  await page.click('[data-tab="rules"]');
  assert.equal(await page.inputValue("#rt-dsl-area"), "domain(example.test) -> AI_Group-1\nfallback: AI_Group-1");
});

test("removing a subscription keeps ID and legacy tag constraints until explicitly removed", async t => {
  const groups = [{ ...state.groups[0], filter: { subIds: ["s"], subTags: ["test"] } }];
  const nodes = [...state.nodes, { ...state.nodes[0], id: "other", tag: "other", name: "Other", subId: "" }];
  const page = await panel(t, { groups, nodes });
  assert.equal(await page.locator('[data-pick-id="other"]').count(), 0);
  await page.click('[data-tab="proxies"]');
  await page.click("[data-sub-del]");
  await page.click('[data-tab="overview"]');
  assert.equal(await page.locator("[data-pick-id]").count(), 0);
  await page.click('[data-tab="groups"]');
  await page.click('[data-g-remove-filter="subIds"]');
  assert.match(await page.textContent("#group-matches"), /0 个节点/);
  await page.click('[data-g-remove-filter="subTags"]');
  assert.match(await page.textContent("#group-matches"), /1 个节点/);
});

test("a removed manual selection remains restricted and an inactive pin never falls back to another node", async t => {
  const groups = [
    { ...state.groups[0], filter: { manualNodeTags: ["demo"] } },
    { ...state.groups[0], name: "pinned", policy: "fixed", pinnedNodeId: "n", pinnedNodeTag: "demo" }
  ];
  const nodes = [...state.nodes, { ...state.nodes[0], id: "other", tag: "other", name: "Other" }];
  const page = await panel(t, { groups, nodes });
  await page.click('[data-tab="proxies"]');
  await page.click('[data-nd-del="n"]');
  await page.click('[data-tab="overview"]');
  assert.equal(await page.locator('[data-fold-group="proxy"] [data-pick-id]').count(), 0);
  assert.match(await page.textContent('[data-fold-group="pinned"] .outbound-current'), /固定节点不可用/);
  assert.equal(await page.getAttribute('[data-fold-group="pinned"] [data-pick-id="other"]', "aria-pressed"), "false");
  await page.click('[data-tab="groups"]');
  await page.click('[data-g-remove-filter="manualNodeTags"]');
  assert.match(await page.textContent("#group-matches"), /1 个节点/);
  await page.click('[data-g-nav="1"]');
  assert.equal(await page.inputValue("#g-pol"), "fixed");
  assert.equal(await page.textContent("#group-preview"), "filter: name(regex: '^$')");
  await page.selectOption("#g-pol", "min_moving_avg");
  assert.match(await page.textContent("#group-matches"), /1 个节点/);
});

test("explicit pin identity survives disabling a node and ambiguous legacy tags never select arbitrarily", async t => {
  const groups = [
    { ...state.groups[0], policy: "fixed", pinnedNodeId: "n", pinnedNodeTag: "demo" },
    { ...state.groups[0], name: "legacy", policy: "fixed", pinnedNodeTag: "demo" },
    { ...state.groups[0], name: "position", policy: "fixed", fixedIndex: 1 }
  ];
  const nodes = [...state.nodes, { ...state.nodes[0], id: "other", name: "Other" }];
  const page = await panel(t, { groups, nodes });
  const selected = group => page.locator('[data-fold-group="' + group + '"] [data-pick-id][aria-pressed="true"]');
  assert.equal(await selected("legacy").count(), 0);
  assert.equal(await selected("position").getAttribute("data-pick-id"), "other");
  assert.equal(await selected("proxy").getAttribute("data-pick-id"), "n");
  for (const enabled of [false, true]) {
    await page.click('[data-tab="proxies"]');
    await page.click('[data-nd-tog="n"] + .toggle-slider');
    await page.click('[data-tab="overview"]');
    if (enabled) assert.equal(await selected("proxy").getAttribute("data-pick-id"), "n");
    else assert.equal(await selected("proxy").count(), 0);
  }
});

test("converting a pinned group to raw mode keeps its underlying candidate filter", async t => {
  const groups = [{ ...state.groups[0], policy: "fixed", pinnedNodeId: "n", filter: { subIds: ["s"] } }];
  const nodes = [
    ...state.nodes,
    { ...state.nodes[0], id: "b", tag: "backup", name: "Backup" },
    { ...state.nodes[0], id: "m", tag: "manual", name: "Manual", subId: "" },
  ];
  const page = await panel(t, { groups, nodes });
  await page.click('[data-tab="groups"]');
  await page.click("#g-mode-raw");
  assert.equal(await page.inputValue("#g-raw"), "filter: name(demo, backup)");
  assert.equal(await page.textContent("#group-preview"), "filter: name(demo)");
  await page.selectOption("#g-pol", "min_moving_avg");
  assert.equal(await page.textContent("#group-preview"), "filter: name(demo, backup)");
});

test("a failed config preview never offers stale generated text for applying and allows retry", async t => {
  const page = await panel(t);
  await page.click('[data-tab="system"]');
  await page.click('[data-sys-tab="configfile"]');
  await page.waitForSelector("#cfg-raw-editor");
  await page.click('[data-sys-tab="netdns"]');
  await page.fill("#dns-bind","127.0.0.1:5353");
  const url = origin + "/api/v1/config/render";
  await page.route(url, route => route.fulfill({ status: 500, json: { error: "未能生成配置" } }), { times: 1 });
  await page.click('[data-sys-tab="configfile"]');
  await page.waitForSelector("#cfg-retry");
  assert.equal(await page.locator("#cfg-raw-editor, #cfg-btn-apply-raw").count(), 0);
  await page.click("#cfg-retry");
  await page.waitForSelector("#cfg-raw-editor");
  let prompt;
  page.once("dialog", dialog => { prompt = dialog.message(); return dialog.dismiss(); });
  await page.click("#cfg-btn-snap");
  assert.match(prompt, /不含本页的草稿/);
  await page.click('[data-sys-tab="netdns"]');
  assert.equal(await page.inputValue("#dns-bind"),"127.0.0.1:5353");
});

test("narrow screens keep rule fields, delete actions, and snapshots within reach", async t => {
  const groups = [...state.groups, { ...state.groups[0], name: "secondary_".repeat(6) }];
  const routing = { ...state.routing, fallback:"proxy" };
  const snapshots = [{ id:"s1", name: "backup_".repeat(10), createdAt: "2026-12-01T00:00:00Z" }];
  const page = await panel(t, {groups,routing,snapshots});
  await page.setViewportSize({width:320, height:680});
  await page.emulateMedia({ reducedMotion: "reduce" });
  const tab = async id => {
    await page.click("#btn-mobile-menu");
    await page.click(`[data-tab="${id}"]`);
  };
  const fits = selector => page.locator(selector).evaluateAll(items =>
    items.length && items.every(el => el.clientWidth > 0 && el.scrollWidth <= el.clientWidth + 1));
  await tab("rules");
  await page.click("#rt-add");
  await page.click("#m-r-addc");
  assert.ok(await fits("#modal-body, #modal-footer, .rule-condition"));
  assert.ok((await page.locator('[data-c-v="1"]').boundingBox()).width > 180);
  await page.keyboard.press("Escape");
  await tab("groups");
  await page.click("#g-del");
  assert.ok(await fits("#modal-body, #modal-footer, .group-migrations"));
  await page.click("#m-del-cancel");
  await tab("system");
  await page.click('[data-sys-tab="configfile"]');
  await page.waitForSelector("[data-snap-rev]");
  assert.ok(await fits(".table-wrap, .snapshots-table"));
});

test("recent traffic can be replayed against saved and draft rules without applying either", async t => {
  const page = await panel(t);
  const saves = await recordSaves(page);
  const traces = [];
  await page.route(origin + "/api/v1/clients", route => route.fulfill({json:{
    ok:true, clients:[{ip:"192.168.1.9",hostname:"Desktop",recentConns:[{
      sourcePort:52103,target:"docs.example.test:443",targetIP:"192.0.2.2",network:"tcp4",outbound:"proxy"
    }]}]
  }}));
  await page.route(origin + "/api/v1/routing/trace", route => {
    traces.push(route.request().postDataJSON());
    return route.fulfill({json:{ok:true,trace:{outbound:"direct",rows:[
      {result:"matched",line:23,expression:"domain(suffix:example.test) -> direct",outbound:"direct"}
    ]}}});
  });
  await page.click('[data-tab="analysis"]');
  await page.click('[data-window="15"]');
  await page.click("[data-replay]");
  assert.equal(await page.inputValue('[name="sourcePort"]'),"52103");
  assert.equal(await page.inputValue('[name="destination"]'),"192.0.2.2");
  await page.click('[form="route-eval"]');
  await page.waitForSelector(".trace-row");
  assert.equal(traces[0].input.domain,"docs.example.test");
  assert.equal(traces[0].revision,state.revision);
  assert.equal(traces[0].state,undefined);
  await page.fill('[name="domain"]',"other.test");
  assert.equal(await page.locator(".trace-row").count(),0);
  await page.click("#modal-close");
  await page.click('[data-tab="rules"]');
  await page.click("#rt-dsl");
  await page.fill("#rt-dsl-area","fallback: block");
  await page.click("#rt-trace");
  await page.fill('[name="domain"]',"draft.test");
  await page.click('[form="route-eval"]');
  await page.waitForSelector(".trace-row");
  assert.equal(traces[1].state.routing.rawDsl,"fallback: block");
  assert.equal(traces[1].state.auth,undefined);
  assert.equal(saves.length,0);
});

test("health advice is opt-in and a measured healthy pick uses the existing pinned selection", async t=>{
  const page=await panel(t);
  const saves=await recordSaves(page);
  await page.route(origin + "/api/v1/nodes/probe", route=>route.fulfill({json:{
    results:[{id:"n",alive:true,status:"ok",latencyMs:24,method:"http",checkedAt:new Date().toISOString()}]
  }}));
  await page.click("[data-insights]");
  assert.equal(await page.locator("[data-rank-pick]").count(),0);
  await page.click("#rank-probe");
  await page.waitForSelector("[data-rank-pick]");
  assert.equal(saves.length,0);
  await page.click("[data-rank-pick]");
  await page.waitForSelector('[data-pick-id="n"][aria-pressed="true"]');
  assert.equal(saves[0].groups[0].pinnedNodeId,"n");
});

test("DNS tools remain offline in preview",async t=>{
  const page=await panel(t);
  await page.click('[data-tab="system"]');
  await page.click("#dns-query");
  assert.equal(await page.locator('[form="dns-lookup"]').isDisabled(),true);
});

test("diagnostic DNS records lead to a populated trace and can be cleared", async t => {
  const page = await panel(t, {}, {stats:{mockMode:false, running:true}});
  await page.route(origin + "/api/v1/dns/query", route => {
    const request = route.request().postDataJSON();
    return route.fulfill({json:{...request,ok:true,answers:["2001:db8::2"],elapsedMs:15}});
  });
  await page.click('[data-tab="system"]');
  await page.click("#dns-query");
  await page.fill('[name="domain"]',"docs.example.test");
  await page.selectOption('[name="type"]',"AAAA");
  await page.click('[form="dns-lookup"]');
  await page.click("[data-dns-to-trace]");
  assert.equal(await page.inputValue('[name="domain"]'), "docs.example.test");
  assert.equal(await page.inputValue('[name="destination"]'), "2001:db8::2");
  await page.click("#modal-close");
  await page.click("#dns-query");
  await page.click("#dns-history-clear");
  assert.equal(await page.locator("#dns-results .trace-row").count(),0);
});

test("optional Honk summary is fetched on demand with missing data distinct from zero", async t => {
  const page = await panel(t, {}, {honkAvailable:true});
  let reads = 0;
  await page.route(origin + "/api/v1/clients", route => route.fulfill({json:{ok:true,clients:[]}}));
  await page.route(origin + "/api/v1/honk/summary", route => {
    reads++;
    return route.fulfill({json:{ok:true,summary:{version:"dev",runtime:{
      lifecycle:{state:"running"},process:{cpu_percent:null},traffic:{connections:{total:0},rates:{}}
    },groups:[{name:"<test>",policy:{kind:"score"},member_count:6}],missing:["内存"]}}});
  });
  await page.click('[data-tab="analysis"]');
  assert.equal(reads,0);
  await page.click("#honk-status button");
  await page.waitForSelector("#honk-status summary");
  assert.equal(reads,1);
  assert.match(await page.innerText("#honk-status"),/CPU\s*—/);
  await page.click("#honk-status summary");
  assert.match(await page.innerText("#honk-status"),/<test>/);
});

test("usage charts show real group counters, missing hours and keep selection after reordering", async t => {
  const page = await panel(t);
  const usage = {ok:true,source:"pppoe-wan",mode:"full",day:{
    date:"2026-12-31",known:true,partial:false,hour:10,upload:25,download:75,yesterdayAtTime:80,
    hours:Array.from({length:24},(_,i)=>({known:i<10,upload:i===5?25:0,download:i===5?75:0}))
  },core:{since:"2026-12-01T12:00:00Z",directStatus:"active",outbounds:[
    {name:"direct",upload:0,download:47,failures:0},
    {name:"<edge>",upload:3,download:50,failures:4}
  ]}};
  await page.route(origin+"/api/v1/usage", r=>r.fulfill({json:usage}));
  await page.route(origin+"/api/v1/clients", r=>r.fulfill({json:{ok:true,clients:[]}}));
  await page.click('[data-tab="analysis"]');
  await page.waitForSelector(".usage-row");
  assert.equal(await page.locator(".usage-bar").count(),24);
  assert.match(await page.innerText(".usage-legend"),/<edge>\s*4 次失败/);
  assert.match(await page.innerText(".usage-summary"),/代理 53% · 直连 47%/);
  assert.match(await page.innerText(".usage-totals"),/\+25.0%/);
  await page.locator('[data-hour="5"]').click();
  assert.match(await page.innerText(".usage-key"),/05:00.*下载 75 B.*上传 25 B/);
  await page.locator(".usage-row").first().click();
  usage.core.outbounds[0].download=800;
  usage.core.directStatus="partial";
  await page.locator("#usage-panels").evaluate(el=>el.refreshUsage(true));
  assert.match(await page.innerText(".usage-ring"),/<edge>/);
  assert.match(await page.innerText(".usage-key"),/05:00/);
  await page.mouse.move(0,0);
  await page.locator(".usage-row").last().click();
  assert.match(await page.innerText(".usage-summary"),/不完整/);
  await page.locator('[data-hour="15"]').click();
  assert.match(await page.innerText(".usage-key"),/尚未到达/);
});

test("outbound monitoring only changes after explicit save and never triggers a reload", async t => {
  const page = await panel(t, {}, {stats:{mockMode:false,coreInstalled:true,running:true}});
  const requests = [];
  await page.route(origin+"/api/v1/usage", r=>r.fulfill({json:{...replies.usage,mock:false,mode:""}}));
  await page.route(origin+"/api/v1/clients", r=>r.fulfill({json:{ok:true,clients:[]}}));
  await page.route(origin+"/api/v1/state", r=>{
    const body = r.request().postDataJSON();
    requests.push(body);
    return r.fulfill({json:{ok:true,state:{...body.state,usageMode:body.usageMode}}});
  });
  await page.click('[data-tab="analysis"]');
  await page.click("[data-usage-settings]");
  assert.equal(await page.isDisabled("#usage-save"),true);
  await page.check('input[name="usage-mode"][value="full"]');
  assert.equal(requests.length,0);
  await page.click("#usage-save");
  await page.waitForSelector("#modal-overlay.hidden",{state:"attached"});
  assert.equal(requests.length,1);
  assert.equal(requests[0].usageMode,"full");
  assert.equal(requests[0].apply,false);
});

// Drive the same refresh hook as the 2.5 s telemetry loop, without real-time sleeps.
async function usagePolling(t) {
  const page = await panel(t);
  const reply = {
    ...replies.usage, mock: false, mode: "relay",
    core: { since: "2026-12-01T12:00:00Z", directStatus: "disabled",
      outbounds: [{ name: "proxy", upload: 10, download: 30, failures: 0 }] }
  };
  let requests = 0;
  await page.route(origin + "/api/v1/clients", route => route.fulfill({ json: { ok: true, clients: [] } }));
  await page.route(origin + "/api/v1/usage", route => {
    requests++;
    return route.fulfill({ json: reply });
  });
  await page.evaluate(() => {
    window.pollTime = 0;
    performance.now = () => window.pollTime;
  });
  await page.click('[data-tab="analysis"]');
  await page.waitForSelector(".usage-row");
  const advance = async seconds => {
    await page.locator("#usage-panels").evaluate(async (el, secs) => {
      for (let i = 0; i < secs; i += 2.5) {
        window.pollTime += 2500;
        await el.refreshUsage();
      }
    }, seconds);
    return requests;
  };
  return { page, reply, advance, requests: () => requests };
}

test("idle outlets keep the selected row mounted and resume quickly when WAN traffic returns", async t => {
  const { page, reply, advance } = await usagePolling(t);
  const row = await page.locator(".usage-row").elementHandle();
  await row.click();
  assert.equal(await advance(15), 2);
  assert.equal(await advance(27.5), 2);
  assert.equal(await advance(2.5), 3);
  assert.equal(await advance(57.5), 3);
  assert.equal(await advance(2.5), 4);
  // At steady state ten idle minutes need ten requests instead of forty.
  assert.equal(await advance(600), 14);
  assert.ok(await row.evaluate(el => el.isConnected && el.getAttribute("aria-pressed") === "true"));
  await page.evaluate(async () => { (await import("/js/store.js")).store.stats.downloadBps = 1200; });
  reply.core.outbounds[0].download++;
  assert.equal(await advance(15), 15);
  reply.core.outbounds[0].failures++;
  assert.equal(await advance(15), 16);
  assert.match(await page.innerText(".usage-legend"), /1 次失败/);
  reply.core.combined = true;
  assert.equal(await advance(15), 17);
  assert.match(await page.innerText(".outlet-card"), /精简出口统计/);
  reply.core.directStatus = "partial";
  reply.core.since = "2026-12-02T12:00:00Z";
  assert.equal(await advance(15), 18);
  assert.match(await page.innerText(".outlet-card"), /2026-12-02/);
});

test("usage requests pause in hidden and off-screen views and stop after navigation", async t => {
  const { page, advance, requests } = await usagePolling(t);
  await page.evaluate(() => Object.defineProperty(document, "hidden", { configurable: true, value: true }));
  assert.equal(await advance(90), 1);
  await page.evaluate(() => { delete document.hidden; });
  assert.equal(await advance(2.5), 2);
  await page.locator("#usage-panels").evaluate(el => el.style.transform = "translateY(250vh)");
  assert.equal(await advance(90), 2);
  await page.locator("#usage-panels").evaluate(el => el.style.transform = "");
  assert.equal(await advance(2.5), 3);
  const old = await page.locator("#usage-panels").elementHandle();
  await page.click('[data-tab="overview"]');
  await old.evaluate(el => el.refreshUsage(true));
  assert.ok(await old.evaluate(el => !el.isConnected));
  assert.equal(requests(), 3);
});

test("usage backs off on core and HTTP failures without blocking a manual retry", async t => {
  const { page, reply, advance } = await usagePolling(t);
  const core = reply.core;
  delete reply.core;
  reply.coreError = "正在等待 dae";
  assert.equal(await advance(15), 2);
  assert.match(await page.innerText(".usage-empty"), /正在等待 dae/);
  assert.equal(await advance(27.5), 2);
  assert.equal(await advance(2.5), 3);
  assert.equal(await advance(57.5), 3);
  delete reply.coreError;
  reply.ok = false;
  assert.equal(await advance(2.5), 4);
  assert.equal(await advance(15), 4);
  reply.ok = true;
  reply.core = core;
  await page.click(".usage-failed button");
  await page.waitForSelector(".usage-row");
  assert.equal(await advance(15), 6);
});
