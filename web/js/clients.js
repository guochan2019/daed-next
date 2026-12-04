import { store, apiFetch, escapeHTML, formatBytes, formatSpeed, toast } from "./store.js";
import { afterNetworkExemptions, renderRuleExprText } from "./presets.js";

const labels = { default: "默认分流", direct: "强制直连", proxy: "强制代理", block: "禁止联网" };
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
  return ["direct", "block"].includes(rule.outbound) ? rule.outbound : "proxy";
}

export function setClientPolicy(device, choice, state) {
  const rt = state.routing;
  if (rt.mode === "dsl") return "请先切回分流规则的表格视图，或手动编辑 DSL";
  if (choice === "block" && !window.confirm("确定禁止该设备联网？保存并应用后，该设备的外网连接将被阻断。")) return false;
  let outbound = choice;
  if (choice === "proxy") {
    const enabled = state.groups.filter(g => g.enabled && g.name);
    outbound = enabled.find(g => g.name === "proxy")?.name || enabled[0]?.name;
    if (!outbound) return "请先启用一个代理策略组";
  }
  const existing = rt.rules.find(r => r.enabled !== false && matches(r, device));
  rt.rules = rt.rules.filter(r => r.enabled === false || !matches(r, device));
  if (choice === "default") return;
  const pos = afterNetworkExemptions(rt.rules);
  const hostname = device.hostname?.trim();
  const address = device.mac || device.ip;
  rt.rules.splice(pos, 0, {
    id: existing?.id || "client-" + address.replace(/[:.]/g, "-") + "-" + Date.now(),
    name: "终端设备 " + (hostname ? hostname + " (" + address + ")" : address), category: "custom", enabled: true, outbound,
    conditions: [{ field: device.mac ? "mac" : "sip", value: "'" + address + "'", negate: false }],
  });
}

function draw() {
  const root = document.getElementById("clients-view");
  if (!root) return;
  const { clients, clientFilter, state } = store;
  const online = clients.filter(d => d.online).length;
  const sum = field => clients.reduce((total, d) => total + d[field], 0);
  document.getElementById("badge-clients").textContent = online;
  const metrics = [online, sum("activeConns"), formatSpeed(sum("downloadBps")), formatSpeed(sum("uploadBps"))];
  root.querySelectorAll(".client-summary strong").forEach((el, i) => { el.textContent = metrics[i]; });
  const dsl = state.routing.mode === "dsl";
  root.querySelector(".client-notice").textContent = [
    store.clientWarning, dsl ? "当前使用 DSL，请切回分流规则的表格视图，或手动编辑 DSL。" : "",
  ].filter(Boolean).join(" · ");

  const body = root.querySelector("tbody");
  const focused = body.contains(document.activeElement) ? document.activeElement : null;
  const keyword = clientFilter.keyword.trim().toLowerCase();
  const rows = clients.filter(d => [d.hostname, d.ip, d.mac].some(x => x.toLowerCase().includes(keyword)));
  rows.sort((a, b) => {
    const field = clientFilter.sort;
    return (field === "ip" ? 0 : b[field] - a[field]) || ipSort.compare(a.ip, b.ip);
  });
  const policies = new Map();
  state.routing.rules.forEach((rule, index) => {
    const key = deviceKey(rule);
    if (key && rule.enabled !== false && !policies.has(key)) policies.set(key, index);
  });
  const html = rows.map(d => {
    const index = Math.min(policies.get("mac:" + d.mac.toLowerCase()) ?? Infinity, policies.get("sip:" + d.ip) ?? Infinity);
    const rule = state.routing.rules[index];
    const active = policy(rule);
    const options = Object.entries(labels).map(([value, label]) =>
      `<option value="${value}" ${active === value ? "selected" : ""}>${label}</option>`).join("");
    return `<tr>
      <td><b>${escapeHTML(d.hostname || "未命名设备")}</b>
        <small><span class="${d.online ? "client-online" : ""}">${d.online ? "在线" : "未确认在线"}</span> ${escapeHTML(d.interface)}</small></td>
      <td class="mono">${escapeHTML(d.ip)}<small>${escapeHTML(d.mac || "未知 MAC")}</small></td>
      <td>${d.activeConns}</td>
      <td>↓ ${formatSpeed(d.downloadBps)}<small>↑ ${formatSpeed(d.uploadBps)}</small></td>
      <td>↓ ${formatBytes(d.totalDownload)}<small>↑ ${formatBytes(d.totalUpload)}</small></td>
      <td>${dsl ? "DSL 管理" : `<select class="select select-sm" aria-label="${escapeHTML(d.ip)} 分流策略" data-ip="${escapeHTML(d.ip)}" data-mac="${escapeHTML(d.mac)}">${options}</select>
        ${active === "proxy" ? `<small>${escapeHTML(rule.outbound)}</small>` : ""}`}</td>
    </tr>`;
  }).join("") || `<tr><td colspan="6">${clients.length ? "没有匹配的设备" : store.clientsLoaded ? "未发现局域网设备" : "正在读取终端信息…"}</td></tr>`;
  if (!focused) {
    body.innerHTML = html;
    return;
  }
  // Keep the native select open while live counters change underneath it.
  const fresh = document.createElement("tbody");
  fresh.innerHTML = html;
  const byIP = new Map(Array.from(fresh.rows, row => [row.querySelector("select")?.dataset.ip, row]));
  for (const row of body.rows) {
    const updated = byIP.get(row.querySelector("select")?.dataset.ip);
    if (!updated) continue;
    for (let i = 0; i < 5; i++) row.cells[i].replaceChildren(...updated.cells[i].childNodes);
  }

}

export async function refreshClients() {
  if (pending || store.activeTab !== "clients") return;
  pending = true;
  try {
    const data = await apiFetch("/api/v1/clients", { cache: "no-store" });
    if (store.activeTab !== "clients") return;
    store.clients = data.clients;
    store.clientsLoaded = true;
    store.clientWarning = data.warning || "";
  } catch (err) {
    store.clientWarning = "终端数据刷新失败：" + err.message;
  } finally {
    pending = false;
    if (store.activeTab === "clients") draw();
  }
}

export function renderClients(root, checkDirtyState) {
  root.innerHTML = `<section id="clients-view">
    <div class="section-top"><h1 class="section-title">终端设备</h1></div>
    <div class="client-summary">${["在线终端", "活跃连接", "实时下载 ↓", "实时上传 ↑"].map(label =>
      `<div class="panel"><span class="text-sec">${label}</span><strong>—</strong></div>`).join("")}</div>
    <div class="panel">
      <div class="panel-head">
        <input class="input" type="search" placeholder="搜索设备名、IP 或 MAC" aria-label="搜索终端">
        <select class="select" aria-label="终端排序">
          <option value="downloadBps">下载速率从高到低</option>
          <option value="activeConns">活跃连接从多到少</option>
          <option value="ip">IP 地址升序</option>
        </select>
      </div>
      <div class="client-notice" role="status"></div>
      <div class="table-wrap"><table class="data-table"><thead><tr>
        <th>设备名称</th><th>IP / MAC 地址</th><th>活跃连接</th><th>实时速率</th><th>累计流量</th><th>分流策略</th>
      </tr></thead><tbody></tbody></table></div>
    </div>
    <p class="section-sub">在线状态根据 ARP 和连接表估算。流量按本页采样期间可见的连接统计，设备规则优先使用 MAC，缺少 MAC 时使用 IP。</p>
  </section>`;
  const search = root.querySelector("input");
  search.value = store.clientFilter.keyword;
  search.oninput = () => { store.clientFilter.keyword = search.value; draw(); };
  const sort = root.querySelector("select");
  sort.value = store.clientFilter.sort;
  sort.onchange = () => { store.clientFilter.sort = sort.value; draw(); };
  const body = root.querySelector("tbody");
  body.onkeydown = event => {
    if (event.key === "Escape") event.target.blur();
  };
  body.onfocusout = () => queueMicrotask(() => { if (body.isConnected) draw(); });
  body.onchange = event => {
    const select = event.target;
    const device = store.clients.find(d => d.ip === select.dataset.ip && d.mac === select.dataset.mac);
    const error = device ? setClientPolicy(device, select.value, store.state) : "设备信息已变化，请重新选择";
    select.blur();
    if (error === false) return draw();
    if (error) toast(error, "error");
    else {
      checkDirtyState();
      toast(store.dirty ? "已修改设备分流，请点击右上角「保存并应用」生效" : "已恢复原配置", "success");
    }
    draw();
  };
  draw();
  refreshClients();
}
