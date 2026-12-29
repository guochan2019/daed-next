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
};
let browser;
before(async () => { browser = await chromium.launch({ channel: "chrome" }); });
after(async () => browser?.close());

async function panel(t, overrides = {}) {
  const page = await browser.newPage({ serviceWorkers: "block" });
  const bootstrap = { state: { ...state, ...overrides }, stats: { mockMode: true } };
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
