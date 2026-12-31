import { apiFetch, escapeHTML as esc, formatSpeed, store } from "./store.js";
import { openDnsQuery, openRouteLab } from "./diagnostics.js";
import { icon } from "./icons.js";

const points = [];
let minutes = 5;
const series = [
  ["downloadBps", "下载速率", formatSpeed, "var(--primary)"],
  ["uploadBps", "上传速率", formatSpeed, "var(--ok-text)"],
  ["memoryMb", "内核内存", (v) => v.toFixed(1) + " MB", "#9968e7"],
  ["activeConns", "活跃连接", String, "#d5851b"],
];

export function sampleRuntime(stats, now = Date.now()) {
  const point = { time: now };
  for (const [k] of series) point[k] = Number.isFinite(stats[k]) && stats[k] >= 0 ? stats[k] : null;
  if (points.at(-1)?.time > now - 1000) points.pop();
  points.push(point);
  while (points.length > 1500 || points[0].time < now - 3600000) points.shift();
  const target = document.getElementById("runtime-charts");
  if (target) drawCharts(target);
}

function plot(rows, start, end, key, color) {
  const max = Math.max(1, ...rows.map((row) => row[key]));
  let path = "",
    last = 0,
    dots = "";
  for (const row of rows) {
    const x = (2 + ((row.time - start) / (end - start)) * 336).toFixed(2);
    const y = (72 - (65 * row[key]) / max).toFixed(2);
    path += `${last && row.time - last < 8000 ? "L" : "M"}${x},${y}`;
    if (!last || row.time - last >= 8000 || row === rows.at(-1))
      dots += `<circle cx="${x}" cy="${y}" r="2.5"/>`;
    last = row.time;
  }
  return `<svg viewBox="0 0 340 78" preserveAspectRatio="none" aria-hidden="true">
    <path d="M0 8H340M0 40H340M0 72H340" stroke="var(--border)" stroke-dasharray="3 3"/>
    <path d="${path}" stroke="${color}" vector-effect="non-scaling-stroke" stroke-width="2.2" fill="none" stroke-linejoin="round"/>
    <g fill="${color}">${dots}</g></svg>`;
}

const clock = (t) => new Date(t).toLocaleTimeString("zh-CN", { hour12: false });
function drawCharts(target) {
  const end = points.at(-1)?.time || Date.now();
  const start = end - minutes * 60000;
  const windowRows = points.filter((p) => p.time >= start);
  target.innerHTML = series
    .map(([k, name, format, color]) => {
      const rows = windowRows.filter((r) => r[k] !== null);
      const peak = rows.length ? format(Math.max(...rows.map((r) => r[k]))) : "—";
      const value = windowRows.at(-1)?.[k];
      return `<article class="panel trend-card">
      <div class="diag-heading"><span style="color:${color}">${name}</span><span class="text-muted">峰值 ${peak}</span></div>
      <strong class="mono">${value == null ? "—" : format(value)}</strong>
      ${plot(rows, start, end, k, color)}
      <div class="diag-heading"><span class="text-muted mono">${clock(start)}</span>
      <span class="text-muted mono">${clock(end)}</span></div></article>`;
    })
    .join("");
  document.getElementById("sample-note").textContent =
    `${store.stats.mockMode ? "预览数据 · " : ""}当前页面采集 ${windowRows.length} 次，空白处没有样本。`;
}

export function recentFlows(devices, meta) {
  return devices
    .flatMap((d) => {
      const entry = meta[d.mac ? "mac:" + d.mac.toLowerCase() : "ip:" + d.ip];
      if (entry?.hidden) return [];
      return (d.recentConns || []).map((c) => ({
        ...c,
        source: c.sourceIP || d.ip,
        mac: d.mac,
        label: entry?.alias || d.hostname || d.ip,
        node: c.dialerName || c.dialer || "",
        protocol: c.network?.toLowerCase().startsWith("udp")
          ? "udp"
          : c.network?.toLowerCase().startsWith("tcp")
            ? "tcp"
            : "",
      }));
    })
    .sort((a, b) => (Date.parse(b.time) || 0) - (Date.parse(a.time) || 0));
}

export function replayInput(row) {
  const match = /^(?:\[([^\]]+)\]|([^:]+)):(\d+)$/.exec(row.target);
  if (!match || !row.protocol) return null;
  const host = match[1] || match[2];
  const address = host.includes(":") || /^[\d.]+$/.test(host);
  return {
    source: row.source,
    sourcePort: row.sourcePort,
    mac: row.mac,
    domain: address ? "" : host,
    destination: address ? host : row.targetIP || "",
    port: Number(match[3]),
    protocol: row.protocol,
  };
}

function renderFlowList(panel, actions) {
  const list = panel.querySelector(".flow-list");
  const notice = panel.querySelector("[role=status]");
  const search = panel.querySelector("input");
  const protocol = panel.querySelector("select");
  const route = panel.querySelector("[data-exit]");
  const refresh = panel.querySelector("#flow-refresh");
  let rows = [];
  let size = 30;
  const update = () => {
    const term = search.value.trim().toLowerCase();
    const visible = rows.filter(
      (r) =>
        (!protocol.value || r.protocol === protocol.value) &&
        (!route.value || r.outbound === route.value) &&
        [r.label, r.source, r.target, r.node, r.outbound, r.mac].join(" ").toLowerCase().includes(term),
    );
    panel.querySelector("#flow-total").textContent = visible.length;
    list.innerHTML =
      visible
        .slice(0, size)
        .map(
          (r, i) => `<div class="flow-row">
      <div><b>${esc(r.label)}</b><span>${esc(r.source)}</span></div>
      <div><b class="mono">${esc(r.target)}</b><span>${esc(r.network)} · ${esc(r.time?.match(/\d\d:\d\d:\d\d/)?.[0] || "—")}</span></div>
      <div><b>${esc(r.outbound)}</b><span>${esc(r.node || "—")}</span></div>
      <button class="btn btn-sm" data-replay="${i}" ${replayInput(r) ? "" : 'disabled title="缺少协议或端口"'}>模拟分流</button>
    </div>`,
        )
        .join("") || `<p class="empty-box">${rows.length ? "没有匹配的记录" : "暂无近期连接记录"}</p>`;
    list.querySelectorAll("[data-replay]").forEach(
      (btn) =>
        (btn.onclick = () => {
          openRouteLab({ ...actions, ...replayInput(visible[btn.dataset.replay]) });
        }),
    );
    if (visible.length > size) {
      const more = document.createElement("button");
      more.className = "btn btn-sm";
      more.textContent = "查看更多记录";
      more.onclick = () => {
        size += 30;
        update();
      };
      list.append(more);
    }
  };
  const reset = () => {
    size = 30;
    update();
  };
  search.oninput = reset;
  protocol.onchange = route.onchange = reset;
  refresh.onclick = async () => {
    refresh.disabled = true;
    notice.textContent = "正在读取最近的转发记录…";
    try {
      const response = await apiFetch("/api/v1/clients", { cache: "no-store" });
      if (!panel.isConnected) return;
      if (!response.ok || !Array.isArray(response.clients))
        throw new Error(response.error || "无法读取连接记录");
      rows = recentFlows(response.clients, store.state.clientMeta || {});
      const exits = [...new Set(rows.map((r) => r.outbound))];
      const prev = route.value;
      route.replaceChildren(new Option("全部出口", ""), ...exits.map((v) => new Option(v, v)));
      if (exits.includes(prev)) route.value = prev;
      reset();
      notice.textContent =
        response.warning ||
        (response.routeTelemetry === "log_level_too_low"
          ? "请在「系统与日志」将日志级别设为 info 或 debug，之后的新连接会记录出口。"
          : response.routeTelemetry === "no_log"
            ? "无法读取内核日志"
            : `${clock(Date.now())} 更新 · 每台设备最多 30 条。模拟使用当前草稿，结果可能与历史出口不同。`);
    } catch (err) {
      notice.textContent = err.message + (rows.length ? "，列表保留上次结果。" : "");
    } finally {
      refresh.disabled = false;
    }
  };
  refresh.click();
}

export function renderAnalysis(root, actions) {
  root.innerHTML = `<div class="section-top">
    <div><h1 class="section-title">运行分析</h1><p class="section-sub" id="sample-note"></p></div>
    <div class="toolbar">
      <button class="btn btn-sm" id="analysis-dns">${icon("traffic")}DNS 查询</button>
      <button class="btn btn-sm" id="analysis-trace">${icon("route")}分流模拟</button>
      <div class="seg-tabs">${[1, 5, 15, 60].map((n) => `<button class="seg-tab ${minutes === n ? "active" : ""}" aria-pressed="${minutes === n}" data-window="${n}">${n === 60 ? "1 小时" : n + " 分钟"}</button>`).join("")}</div>
    </div></div>
    <div id="runtime-charts"></div>
    ${store.honkAvailable ? '<div id="honk-status" class="panel panel-pad"></div>' : ""}
    <section class="panel panel-pad" id="recent-flows">
      <div class="diag-heading"><h2 class="panel-title">近期连接 <span class="tag" id="flow-total">—</span></h2>
        <button class="btn btn-sm" id="flow-refresh">${icon("reload")}刷新</button></div>
      <div class="flow-filters">
        <input class="input" type="search" aria-label="搜索近期连接" placeholder="搜索设备、目标或节点">
        <select class="select" aria-label="连接协议"><option value="">全部协议</option><option value="tcp">TCP</option><option value="udp">UDP</option></select>
        <select class="select" aria-label="筛选出口" data-exit><option value="">全部出口</option></select>
      </div>
      <p class="diag-note" role="status"></p><div class="flow-list"></div>
    </section>`;
  const charts = root.querySelector("#runtime-charts");
  drawCharts(charts);
  root.querySelectorAll("[data-window]").forEach(
    (btn) =>
      (btn.onclick = () => {
        minutes = Number(btn.dataset.window);
        root.querySelectorAll("[data-window]").forEach((el) => {
          el.classList.toggle("active", el === btn);
          el.setAttribute("aria-pressed", String(el === btn));
        });
        drawCharts(charts);
      }),
  );
  root.querySelector("#analysis-dns").onclick = () => openDnsQuery(actions);
  root.querySelector("#analysis-trace").onclick = () => openRouteLab(actions);
  renderFlowList(root.querySelector("#recent-flows"), actions);
  if (store.honkAvailable) showHonk(root.querySelector("#honk-status"));
}

function showHonk(panel) {
  panel.innerHTML = `<div class="diag-heading"><h2 class="panel-title">Honk <span class="tag tag-primary">只读</span></h2>
    <button class="btn btn-sm">${icon("reload")}读取状态</button></div>
    <p class="diag-note" role="status">从本机 Honk Native API 读取独立实例。上方图表和下方历史连接仍来自 dae。</p>
    <div class="honk-data"></div>`;
  const message = panel.querySelector("p");
  const body = panel.querySelector(".honk-data");
  const btn = panel.querySelector("button");
  btn.onclick = async () => {
    btn.disabled = true;
    body.replaceChildren();
    message.textContent = "正在读取本机实例…";
    try {
      const data = await apiFetch("/api/v1/honk/summary", { cache: "no-store" });
      if (!data.ok || !data.summary) throw new Error(data.error || "未返回运行信息");
      const s = data.summary,
        rt = s.runtime;
      const fmt = (n, format = String) => (n == null ? "—" : format(n));
      const metrics = [
        ["连接数", fmt(rt.traffic.connections.total)],
        ["下载速率", fmt(rt.traffic.rates.download_bytes_per_second, formatSpeed)],
        ["上传速率", fmt(rt.traffic.rates.upload_bytes_per_second, formatSpeed)],
        ["CPU", fmt(rt.process.cpu_percent, (n) => n.toFixed(1) + "%")],
        ["内存", fmt(s.memoryBytes, (n) => (n / 1048576).toFixed(1) + " MB")],
        ["DNS 缓存", fmt(s.cacheSize) + " / " + fmt(s.cacheLimit)],
      ];
      message.textContent = `Honk ${s.version} · ${rt.lifecycle.state} · ${clock(Date.now())} 读取${s.missing?.length ? " · 暂不可用 " + s.missing.join("、") : ""}`;
      body.innerHTML = `<div class="metric-meta">${metrics.map(([label, value]) => `<span class="meta-chip">${label} <strong>${esc(value)}</strong></span>`).join("")}</div>
        ${
          s.groups?.length
            ? `<details class="diag-more"><summary>查看 ${s.groups.length} 个策略组</summary>
        ${s.groups.map((g) => `<div class="rank-entry"><b>${esc(g.name)}</b><span>${esc(g.policy.kind)} · ${esc(g.member_count)} 个成员</span></div>`).join("")}</details>`
            : ""
        }`;
    } catch (err) {
      message.textContent = err.message;
    } finally {
      btn.disabled = false;
    }
  };
}
