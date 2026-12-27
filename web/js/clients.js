import { icon } from "./icons.js";
import { activeNodes, store, apiFetch, escapeHTML, formatBytes, formatSpeed, toast } from "./store.js";
import { matchNodesForGroup, afterNetworkExemptions, renderRuleExprText } from "./presets.js";

const labels = { default: "全局规则", direct: "直连", block: "禁止联网" };
const ipSort = new Intl.Collator("en", { numeric: true });
let pending = false;

// Only manage exact, single-device rules. Leave ranges, lists and compound rules alone.
function deviceKey(rule) {
  const match = renderRuleExprText(rule).trim().match(/^(mac|sip)\(\s*['"]?([\da-f:.]+)(?:\/(32|128))?['"]?\s*\)$/i);
  if (!match) return "";
  const [, field, address, prefix] = match;
  if (prefix && (field !== "sip" || prefix !== (address.includes(":") ? "128" : "32"))) return "";
  return field + ":" + address.toLowerCase();
}

function matches(rule, device) {
  const key = deviceKey(rule);
  return key === "sip:" + device.ip || (device.mac && key === "mac:" + device.mac.toLowerCase());
}

function policy(rule) {
  if (!rule) return "default";
  if (rule.outbound === "must_direct") return "direct";
  return ["direct", "block"].includes(rule.outbound) ? rule.outbound : "group:" + rule.outbound;
}

export function setClientPolicy(device, choice, state) {
  const rt = state.routing;
  if (rt.mode === "dsl") return "请先切回分流规则的表格视图，或手动编辑 DSL";
  if (choice === "block" && !window.confirm("确定禁止该设备联网？保存并应用后将阻止该设备联网，并尝试清理它已有的连接。")) return false;
  let outbound = choice;
  if (choice === "proxy") {
    const enabled = state.groups.filter(g => g.enabled && g.name);
    outbound = enabled.find(g => g.name === "proxy")?.name || enabled[0]?.name;
    if (!outbound) return "请先启用一个代理策略组";
  }
  if (!Object.hasOwn(labels, choice)) {
    if (choice !== "proxy") outbound = choice.replace(/^group:/, "");
    if (!state.groups.some(g => g.enabled && g.name === outbound && outbound)) return "该策略组已停用或不存在";
  }
  const existing = rt.rules.find(r => r.enabled !== false && matches(r, device));
  rt.rules = rt.rules.filter(r => r.enabled === false || !matches(r, device));
  if (choice === "default") return;
  const pos = afterNetworkExemptions(rt.rules);
  const hostname = state.clientMeta?.[metaKey(device)]?.alias || device.alias || device.hostname?.trim();
  const address = device.mac || device.ip;
  rt.rules.splice(pos, 0, {
    id: existing?.id || "client-" + address.replace(/[:.]/g, "-") + "-" + Date.now(),
    name: "终端设备 " + (hostname ? hostname + " (" + address + ")" : address), category: "custom", enabled: true, outbound,
    conditions: [{ field: device.mac ? "mac" : "sip", value: "'" + address + "'", negate: false }],
  });
}

function policyMap(rules) {
  const map = new Map();
  rules.forEach((rule, index) => {
    const key = deviceKey(rule);
    if (key && rule.enabled !== false && !map.has(key)) map.set(key, { index, value: policy(rule) });
  });
  return map;
}

let savedPolicies = new Map();
export function rememberClientPolicies(state) {
  savedPolicies = policyMap(state.routing?.rules || []);
}

function assigned(map, d) {
  const mac = d.mac && map.get("mac:" + d.mac.toLowerCase());
  const ip = map.get("sip:" + d.ip);
  return (mac && (!ip || mac.index < ip.index) ? mac : ip)?.value || "default";
}

function groupOptions(groups) {
  return groups.filter(g => g.enabled && g.name).map(g =>
    `<option value="group:${escapeHTML(g.name)}" title="${escapeHTML(g.description)}">代理组 · ${escapeHTML(g.name)}</option>`
  ).join("");
}

function pill(value) {
  const key = value === "must_direct" ? "direct" : value;
  const kind = Object.hasOwn(labels, key) ? key : "group";
  const title = kind === "group" ? key.replace(/^group:/, "") : labels[key];
  return `<span class="route-pill route-${kind}">${escapeHTML(title)}</span>`;
}

function describeGroup(group, nodes) {
  const pinned = nodes.find(n => group.pinnedNodeId ? n.id === group.pinnedNodeId :
    group.pinnedNodeTag && n.tag === group.pinnedNodeTag);
  const candidates = matchNodesForGroup(group, nodes);
  if (group.policy === "fixed") {
    const fixed = pinned || (!group.pinnedNodeId && !group.pinnedNodeTag && candidates[group.fixedIndex || 0]);
    return "固定节点 · " + (fixed?.name || fixed?.tag || "暂无可用节点");
  }
  const mode = group.policy === "random" ? "随机" : "自动测速";
  return `${mode} (${group.policy} · ${candidates.length} 节点)`;
}

function policyCell(d, value, options, descriptions) {
  const rt = store.state.routing;
  if (rt.mode === "dsl") return "DSL 管理";
  const group = value.startsWith("group:") ? value.slice(6) : "";
  const invalid = group && !descriptions.has(group);
  const detail = group ? descriptions.get(group) || "已停用/无效" :
    value === "default" ? "按全局规则 · 兜底 " + rt.fallback : "";
  const dirty = assigned(savedPolicies, d) !== value;
  return `<div class="route-head">${pill(value)}${dirty ? '<span class="route-pending">待应用</span>' : ""}</div>
    <select class="select select-sm" aria-label="${escapeHTML(d.ip)} 分流策略" data-ip="${escapeHTML(d.ip)}" data-mac="${escapeHTML(d.mac)}">
      <optgroup label="基础策略"><option value="default">默认分流（按全局规则）</option>
      <option value="direct">强制直连 (direct)</option><option value="block">禁止联网 (block)</option></optgroup>
      <optgroup label="指定代理线路">${options}${invalid ? `<option disabled value="${escapeHTML(value)}">${escapeHTML(group)}（已停用/无效）</option>` : ""}</optgroup>
    </select>${detail ? `<small>${escapeHTML(detail)}</small>` : ""}`;
}

function routeSummary(d) {
  if (store.clientTelemetry === "log_level_too_low") return `日志为 ${escapeHTML(store.clientLogLevel)}，未采集实时节点`;
  if (store.clientTelemetry === "no_log") return "无法读取内核日志";
  const hits = d.routes || [];
  if (!hits.length) return "等待新连接…";
  const latest = hits[0];
  const totals = { proxy: 0, direct: 0, block: 0 };
  for (const r of hits) {
    if (r.outbound === "block") totals.block += r.hits;
    else if (["direct", "must_direct"].includes(r.outbound)) totals.direct += r.hits;
    else totals.proxy += r.hits;
  }
  const node = dialer(latest);
  return `<div class="route-head">${pill(latest.outbound)}${node ? " → " + escapeHTML(node) : ""}</div>
    <small>代理 ${totals.proxy} · 直连 ${totals.direct} · 拦截 ${totals.block}</small>`;
}

function dialer(conn) {
  return ["direct", "must_direct", "block"].includes(conn.outbound) ? "" : conn.dialerName || conn.dialer || "";
}

function metaKey(d) {
  return d.mac ? "mac:" + d.mac.toLowerCase() : "ip:" + d.ip;
}

function displayName(d) {
  return store.state.clientMeta[metaKey(d)]?.alias || d.hostname || d.ip;
}

function discovery(d) {
  return d.routed ? "经由本机" : "仅 ARP 发现 · 未指网关";
}

function notifyClient(message, type = "success") {
  const status = document.querySelector("#clients-view dialog[open] [data-meta-status]");
  if (status) status.textContent = message;
  toast(message, type);
}

let metaPending = false;
async function saveMeta(patch, dialog) {
  if (metaPending) return false;
  metaPending = true;
  try {
    if (dialog) dialog.querySelector("[data-meta-status]").textContent = "";
    const data = await apiFetch("/api/v1/clients/meta", { method: "POST", body: JSON.stringify(patch) });
    if (!data.ok) throw new Error(data.error || "保存终端信息失败");
    store.state.clientMeta = data.clientMeta;
    draw();
    return true;
  } catch (err) {
    if (dialog?.open) dialog.querySelector("[data-meta-status]").textContent = err.message;
    else notifyClient(err.message, "error");
    return false;
  } finally {
    metaPending = false;
  }
}

function openRename(root, d) {
  const dialog = root.querySelector("#client-rename");
  const input = dialog.querySelector("input");
  const key = metaKey(d);
  dialog.querySelector("[data-meta-status]").textContent = "";
  input.value = store.state.clientMeta[key]?.alias || "";
  input.placeholder = d.hostname || d.ip;
  const form = dialog.querySelector("form");
  form.onsubmit = async event => {
    event.preventDefault();
    const submit = form.querySelector("[type=submit]");
    if (submit.disabled) return;
    submit.disabled = true;
    const saved = await saveMeta({key, alias: input.value}, dialog);
    submit.disabled = false;
    if (saved) { dialog.close(); notifyClient("设备名称已保存"); }
  };
  dialog.showModal();
  input.select();
}

async function toggleHidden(d, dialog) {
  const key = metaKey(d);
  const hidden = !store.state.clientMeta[key]?.hidden;
  const hasRule = assigned(savedPolicies, d) !== "default" ||
    assigned(policyMap(store.state.routing.rules), d) !== "default";
  if (await saveMeta({key, hidden}, dialog)) {
    const message = hidden ? (hasRule ? "已隐藏，该设备的分流规则仍继续生效" : "已隐藏设备") : "已恢复设备";
    notifyClient(message);
  }
}

function renderHidden(root) {
  const entries = Object.entries(store.state.clientMeta).filter(([, m]) => m.hidden);
  const btn = root.querySelector("#client-hidden-count");
  btn.textContent = `已隐藏 (${entries.length})`;
  btn.classList.toggle("has-hidden", entries.length > 0);
  const dialog = root.querySelector("#client-hidden");
  if (!dialog.open) return;
  const devices = new Map(store.clients.map(d => [metaKey(d), d]));
  dialog.querySelector("[data-restore-all]").disabled = !entries.length;
  updateCell(dialog.querySelector(".hidden-list"), entries.map(([key, meta]) => `<div>
    <span><b>${escapeHTML(meta.alias || devices.get(key)?.hostname || key.slice(key.indexOf(":")+1))}</b><small>${escapeHTML(key)}</small></span>
    <button class="btn" data-restore="${escapeHTML(key)}">恢复</button></div>`).join("") || "暂无隐藏设备");
}

function exitType(outbound) {
  if (outbound === "block") return "block";
  if (["direct", "must_direct"].includes(outbound)) return "direct";
  return "proxy";
}

function renderDrawer(root, policies, options, descriptions) {
  const drawer = root.querySelector("#client-drawer");
  if (!drawer.open) return;
  const prev = drawer.device;
  const current = store.clients.find(d => d.ip === prev.ip && metaKey(d) === metaKey(prev));
  const d = current || prev;
  drawer.device = d;
  const name = displayName(d);
  drawer.querySelector("h2").textContent = name;
  drawer.querySelector("[data-address]").textContent = [name !== d.hostname && d.hostname, d.ip, d.mac, d.interface, current ? discovery(d) : "本轮未发现"].filter(Boolean).join(" · ");
  drawer.querySelector("[data-hide]").textContent = store.state.clientMeta[metaKey(d)]?.hidden ? "恢复显示" : "隐藏";
  const value = assigned(policies, d);
  const cell = drawer.querySelector("[data-policy]");
  if (!cell.contains(document.activeElement)) {
    updateCell(cell, policyCell(d, value, options, descriptions));
    const select = cell.querySelector("select");
    if (select) select.value = value;
  }
  drawer.querySelector("[data-device-name]").textContent = name;
  const routes = d.routes || [];
  const total = routes.reduce((n,r) => n + r.hits, 0);
  const low = store.clientTelemetry === "log_level_too_low";
  updateCell(drawer.querySelector("[data-exits]"), routes.map(r => {
    const pct = Math.round(100 * r.hits / total);
    return `<div class="client-exit"><span>${pill(r.outbound)} ${escapeHTML(dialer(r))}</span><span>${r.hits} 次 · ${pct}%</span>
      <progress value="${r.hits}" max="${total}" aria-label="出口命中占比"></progress></div>`;
  }).join("") || (low ? "请在「系统与日志」将内核日志级别设为 info，以采集实时连接路由。" : "尚无近期出口记录"));
  const kind = drawer.querySelector("[data-kind]").value;
  const query = drawer.querySelector("[data-target]").value.trim().toLowerCase();
  const connections = (d.recentConns || []).slice(0,30).filter(c =>
    (kind === "all" || kind === exitType(c.outbound)) && c.target.toLowerCase().includes(query));
  updateCell(drawer.querySelector(".conn-list"), connections.length ? `<div class="conn-head"><strong>时间</strong><strong>目标域名 / IP:端口</strong><strong>协议</strong><strong>命中线路</strong><strong>实际出口节点</strong></div>` +
    connections.map(c => `<div><time title="${escapeHTML(c.time)}">${escapeHTML(c.time?.match(/\d\d:\d\d:\d\d/)?.[0] || "—")}</time>
      <b>${escapeHTML(c.target)}</b><span>${escapeHTML(c.network)}</span><span>${pill(c.outbound)}</span><span>${escapeHTML(dialer(c) || "—")}</span></div>`).join("") :
    (kind !== "all" || query ? "没有匹配的连接" : "暂无连接记录"));
}

// Search and route filters refine the table only. The badge and totals follow the selected scope.
export function clientScope(clients, state, scope) {
  const policies = policyMap(state.routing.rules);
  let skipped = 0;
  const visible = clients.filter(d => {
    if (state.clientMeta?.[metaKey(d)]?.hidden) return false;
    if (scope !== "routed" || d.routed || assigned(policies, d) !== "default") return true;
    skipped++;
    return false;
  });
  const online = visible.filter(d => d.online).length;
  const sum = field => visible.reduce((total, d) => total + (d[field] ?? 0), 0);
  return { visible, policies, skipped, online, activeConns: sum("activeConns"),
    downloadBps: sum("downloadBps"), uploadBps: sum("uploadBps") };
}

// Reuse rows by identity. While a native picker is open, update measurements
// without moving its row, replacing its options or changing its selected item.
function draw() {
  const root = document.getElementById("clients-view");
  if (!root) return;
  const { clients, clientFilter, state } = store;
  const { visible, policies, skipped, online, activeConns, downloadBps, uploadBps } =
    clientScope(clients, state, clientFilter.scope);
  document.getElementById("badge-clients").textContent = online;
  const metrics = [online, activeConns, formatSpeed(downloadBps), formatSpeed(uploadBps)];
  root.querySelectorAll(".client-summary strong").forEach((el, i) => { el.textContent = metrics[i]; });
  root.querySelector(".client-notice").textContent = [
    store.clientWarning,
    skipped ? "已隐藏 " + skipped + " 台仅 ARP 发现且无专属策略的设备，可切换到「全部局域网设备」查看。" : "",
    state.routing.mode === "dsl" ? "当前使用 DSL，请切回分流规则的表格视图，或手动编辑 DSL。" : "",
    store.clientTelemetry === "log_level_too_low" ? "当前内核日志级别不会记录逐连接分流，仅展示静态分配策略。可在「系统与日志」中改为 info 或 debug。" : "",
  ].filter(Boolean).join(" · ");

  const body = root.querySelector("tbody");
  const focused = body.contains(document.activeElement) && document.activeElement.matches("select");
  const { route, sort } = clientFilter;
  const keyword = clientFilter.keyword.trim().toLowerCase();
  renderHidden(root);
  const options = groupOptions(state.groups);
  const descriptions = new Map();
  const nodes = activeNodes(state);
  // Only describe groups assigned to a device, even with a large node pool.
  const groups = new Map(state.groups.filter(g => g.enabled).map(g => [g.name, g]));
  function describeAssigned(d) {
    const value = assigned(policies, d);
    const name = value.slice(6);
    if (value.startsWith("group:") && groups.has(name) && !descriptions.has(name)) {
      descriptions.set(name, describeGroup(groups.get(name), nodes));
    }
    return value;
  }
  const drawer = root.querySelector("#client-drawer");
  if (drawer.open) {
    describeAssigned(drawer.device);
    renderDrawer(root, policies, options, descriptions);
  }
  const rows = visible.filter(d => {
    const value = assigned(policies, d);
    return (route === "all" || route === value || (route === "groups" && value.startsWith("group:"))) &&
      [displayName(d), d.hostname, d.ip, d.mac].some(x => x.toLowerCase().includes(keyword));
  });
  rows.sort((a, b) => (sort === "ip" ? 0 : b[sort] - a[sort]) || ipSort.compare(a.ip, b.ip));
  if (!rows.length && !focused) {
    body.innerHTML = `<tr><td colspan="5">${clients.length ? "没有匹配的设备" : store.clientsLoaded ? "未发现局域网设备" : "正在读取终端信息…"}</td></tr>`;
    return;
  }
  const existing = new Map(Array.from(body.rows, r => [r.dataset.key, r]));
  let cursor = body.firstElementChild;
  function useRow(key) {
    let row = existing.get(key);
    existing.delete(key);
    if (!row) {
      if (focused) return null;
      row = document.createElement("tr");
      row.dataset.key = key;
      row.className = "client-row";
      for (let i = 0; i < 5; i++) row.insertCell();
    }
    if (!focused && row !== cursor) body.insertBefore(row, cursor);
    cursor = row.nextElementSibling;
    return row;
  }
  for (const d of rows) {
    const key = d.ip + "/" + d.mac;
    const row = useRow(key);
    if (!row) continue;
    row.device = d;
    const name = displayName(d);
    const cells = row.cells;
    updateCell(cells[0], `<b>${escapeHTML(name)}</b>${d.hostname && d.hostname !== name ? "<small>" + escapeHTML(d.hostname) + "</small>" : ""}
      ${!d.routed ? '<small class="route-pill">仅 ARP 发现 · 未指网关</small>' : ""}
      <small><span class="${d.online ? "client-online" : ""}">${d.online ? "在线" : "未确认在线"}</span> ${escapeHTML(d.interface)}</small>
      <small class="mono">${escapeHTML(d.ip)}<br>${escapeHTML(d.mac || "未知 MAC")}</small><div class="client-actions"><button data-rename>改名</button><button data-hide>隐藏</button></div>`);
    updateCell(cells[1], `<b>${d.activeConns} 连接</b>↓ ${formatSpeed(d.downloadBps)}<small>↑ ${formatSpeed(d.uploadBps)}</small>`);
    updateCell(cells[2], `↓ ${formatBytes(d.totalDownload)}<small>↑ ${formatBytes(d.totalUpload)}</small>`);
    const value = describeAssigned(d);
    if (!cells[3].contains(document.activeElement)) {
      updateCell(cells[3], policyCell(d, value, options, descriptions));
      const select = cells[3].querySelector("select");
      if (select && select.value !== value) select.value = value;
    }
    updateCell(cells[4], routeSummary(d) + '<button type="button" data-details>查看路由</button>');
  }
  if (!focused) for (const row of existing.values()) row.remove();
}

function updateCell(cell, html) {
  if (cell.renderedHTML !== html) {
    cell.innerHTML = html;
    cell.renderedHTML = html;
  }
}
export async function refreshClients() {
  if (pending || store.activeTab !== "clients") return;
  pending = true;
  try {
    const data = await apiFetch("/api/v1/clients", { cache: "no-store" });
    if (store.activeTab !== "clients") return;
    if (!data.ok || !Array.isArray(data.clients)) throw new Error(data.error || "终端数据无效");
    store.clients = data.clients;
    store.clientTelemetry = data.routeTelemetry || "waiting";
    store.clientLogLevel = data.logLevel || "";
    store.clientsLoaded = true;
    store.clientWarning = data.warning || "";
  } catch (err) {
    store.clientTelemetry = "no_log";
    store.clientWarning = "终端数据刷新失败：" + err.message;
  } finally {
    pending = false;
    if (store.activeTab === "clients") draw();
  }
}

export function renderClients(root, checkDirtyState) {
  root.innerHTML = `<section id="clients-view">
    <div class="section-top"><h1 class="section-title">终端设备</h1></div>
    <div class="client-summary">${[["在线终端", "devices"], ["活跃连接", "traffic"], ["实时下载", "down"], ["实时上传", "up"]].map(([label, symbol]) =>
      `<div class="panel"><span class="metric-heading text-sec">${icon(symbol)}${label}</span><strong>—</strong></div>`).join("")}</div>
    <div class="panel">
      <div class="panel-head">
        <input class="input" type="search" placeholder="搜索设备名、IP 或 MAC" aria-label="搜索终端">
        <select class="select" aria-label="范围筛选" id="client-scope">
          <option value="routed">仅看经由本机</option><option value="all">全部局域网设备</option></select>
        <button class="btn" id="client-hidden-count">已隐藏 (0)</button>
        <select class="select" aria-label="线路筛选" id="client-route-filter">
          <option value="all">全部线路</option><option value="groups">所有代理组</option>
          <option value="default">默认分流</option><option value="direct">强制直连</option><option value="block">禁止联网</option>
          ${groupOptions(store.state.groups)}
        </select>
        <select class="select" aria-label="终端排序" id="client-sort">
          <option value="downloadBps">下载速率从高到低</option>
          <option value="activeConns">活跃连接从多到少</option>
          <option value="ip">IP 地址升序</option>
        </select>
      </div>
      <div class="client-notice" role="status"></div>
      <div class="table-wrap"><table class="data-table"><thead><tr>
        <th>设备 / 地址</th><th>连接与速率</th><th>累计流量</th><th>分配策略</th><th>实时去向</th>
      </tr></thead><tbody></tbody></table></div>
    </div>
    <p class="section-sub">在线状态根据 ARP 和连接表估算。流量按本页采样期间可见的连接统计，设备规则优先使用 MAC，缺少 MAC 时使用 IP。</p>
    <dialog id="client-drawer" aria-labelledby="client-drawer-name">
      <header><div><h2 id="client-drawer-name"></h2><small data-address></small></div><button class="btn" data-close autofocus>关闭</button></header>
      <div class="client-actions"><button class="btn" data-rename>改名</button><button class="btn" data-hide>隐藏</button></div>
      <small data-meta-status role="status"></small>
      <section><h3>分流路径</h3>
        <div class="client-path"><span data-device-name></span><strong>↓ 分配策略</strong><div data-policy></div>
          <strong>↓ 近期实际出口分布</strong><div data-exits></div></div></section>
      <section><h3>最近连接</h3><div class="client-actions">
        <select class="select" data-kind aria-label="出口类型"><option value="all">全部出口</option><option value="proxy">代理</option><option value="direct">直连</option><option value="block">拦截</option></select>
        <input class="input" type="search" data-target placeholder="搜索目标域名或 IP" aria-label="搜索连接目标"></div>
        <div class="conn-list"></div></section>
    </dialog>
    <dialog id="client-rename" aria-labelledby="client-rename-title"><form>
      <h3 id="client-rename-title">修改设备名称</h3><label>备注名<input class="input" autofocus></label>
      <small data-meta-status role="alert"></small>
      <small>最多 64 个字符，留空恢复默认名称。</small>
      <div class="client-actions"><button type="button" class="btn" data-close>取消</button><button class="btn btn-primary" type="submit">保存名称</button></div>
    </form></dialog>
    <dialog id="client-hidden" aria-labelledby="client-hidden-title"><header><h3 id="client-hidden-title">已隐藏设备</h3><button class="btn" data-close>关闭</button></header>
      <small data-meta-status role="alert"></small><div class="hidden-list"></div><button class="btn" data-restore-all>全部恢复</button></dialog>
  </section>`;
  const search = root.querySelector("input");
  search.value = store.clientFilter.keyword;
  search.oninput = () => { store.clientFilter.keyword = search.value; draw(); };
  const route = root.querySelector("#client-route-filter");
  route.value = store.clientFilter.route;
  if (!route.value) route.value = store.clientFilter.route = "all";
  route.onchange = () => { store.clientFilter.route = route.value; draw(); };
  const sort = root.querySelector("#client-sort");
  sort.value = store.clientFilter.sort;
  sort.onchange = () => { store.clientFilter.sort = sort.value; draw(); };
  const body = root.querySelector("tbody");
  const scope = root.querySelector("#client-scope");
  scope.value = store.clientFilter.scope;
  scope.onchange = () => {
    store.clientFilter.scope = scope.value;
    try { localStorage.setItem("daestudio_client_scope", scope.value); } catch { /* session scope */ }
    draw();
  };
  const drawer = root.querySelector("#client-drawer");
  const hiddenList = root.querySelector("#client-hidden");
  root.querySelector("#client-hidden-count").onclick = () => { hiddenList.querySelector("[data-meta-status]").textContent = ""; hiddenList.showModal(); draw(); };
  root.querySelectorAll("[data-close]").forEach(btn => { btn.onclick = () => btn.closest("dialog").close(); });
  hiddenList.onclick = async event => {
    const button = event.target.closest("[data-restore],[data-restore-all]");
    if (!button) return;
    const key = button.dataset.restore;
    if (await saveMeta(key ? {key, hidden: false} : {restoreAll: true}, hiddenList)) {
      notifyClient(key ? "设备已恢复显示" : "已全部恢复显示");
    }
  };
  root.querySelectorAll("#client-drawer [data-kind], #client-drawer [data-target]").forEach(el => {
    el.addEventListener(el.matches("select") ? "change" : "input", draw);
  });
  drawer.querySelector("[data-rename]").onclick = () => openRename(root, drawer.device);
  drawer.querySelector("[data-hide]").onclick = () => toggleHidden(drawer.device, drawer);
  body.onclick = event => {
    const d = event.target.closest(".client-row")?.device;
    if (!d || event.target.closest("select,option")) return;
    const btn = event.target.closest("button");
    if (btn?.hasAttribute("data-rename")) return openRename(root, d);
    if (btn?.hasAttribute("data-hide")) return toggleHidden(d);
    drawer.device = d;
    drawer.querySelector("[data-meta-status]").textContent = "";
    drawer.querySelector("[data-kind]").value = "all";
    drawer.querySelector("[data-target]").value = "";
    drawer.showModal();
    draw();
  };
  const drawerPolicy = drawer.querySelector("[data-policy]");
  for (const container of [body, drawerPolicy]) {
    container.onkeydown = event => {
      if (event.key !== "Escape" || !event.target.matches("select")) return;
      event.preventDefault();
      event.stopPropagation();
      event.target.blur();
    };
    container.onfocusout = event => {
      if (event.target.matches("select")) setTimeout(() => { if (container.isConnected) draw(); }, 0);
    };
  }
  drawerPolicy.onchange = body.onchange = event => {
    const select = event.target;
    const device = store.clients.find(d => d.ip === select.dataset.ip && d.mac === select.dataset.mac);
    const error = device ? setClientPolicy(device, select.value, store.state) : "设备信息已变化，请重新选择";
    select.blur();
    if (error === false) return draw();
    if (error) notifyClient(error, "error");
    else {
      checkDirtyState();
      notifyClient(store.dirty ? "已修改设备分流，请点击右上角「保存并应用」生效" : "已恢复原配置");
    }
    draw();
  };
  draw();
  refreshClients();
}
