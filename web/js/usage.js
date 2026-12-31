import { apiFetch, escapeHTML as esc, formatBytes, store, toast } from "./store.js";
import { icon } from "./icons.js";

const colors = ["#4b99a4", "#9380b9", "#e7a037", "#6889ce", "#da7980", "#7ca57c"];
const bytes = (n) =>
  formatBytes(n)
    .replace(/\.00 /, " ")
    .replace(/(\.\d)0 /, "$1 ");
const pct = (n) => (n > 0 && n < 0.5 ? "<1%" : Math.round(n) + "%");
const hh = (i) => String(i).padStart(2, "0") + ":00";
const stamp = (s) => s?.match(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d/)?.[0].replace("T", " ") || "—";
const amount = (row) => row.upload + row.download;
const details = (row) => `下载 ${bytes(row.download)} · 上传 ${bytes(row.upload)}`;

export function breakdown(core) {
  const rows = core.outbounds.map((r) => ({ ...r, value: amount(r) })).sort((a, b) => b.value - a.value);
  const total = rows.reduce((sum, row) => sum + row.value, 0);
  let offset = 0,
    index = 0;
  for (const row of rows) {
    row.color = row.name === "direct" ? "var(--usage-down)" : colors[index++ % colors.length];
    row.share = total ? (100 * row.value) / total : 0;
    row.offset = offset;
    offset += row.share;
  }
  const direct = rows.find((r) => r.name === "direct");
  return {
    rows,
    total,
    directShare: direct && total && core.directStatus === "active" ? direct.share : null,
  };
}

export function compareDay(day) {
  const prev = day.yesterdayAtTime;
  if (!day.known || day.partial || prev == null) return "—";
  const delta = amount(day) - prev;
  if (!delta) return "持平";
  const diff = Math.abs(delta);
  return (delta > 0 ? "+" : "−") + (prev > 0 ? ((diff / prev) * 100).toFixed(1) + "%" : bytes(diff));
}

function usageSettings(actions) {
  if (store.dirty || store.applying) return toast("请先保存当前草稿，再修改出口统计设置。", "error");
  const mode = store.state.usageMode || "";
  const options = [
    ["", "关闭", "保留 WAN 用量统计，不启用额外监听。"],
    ["relay", "仅用户态转发", "适合低配设备。统计经过 dae 转发的字节和错误，内核直连流量不计入。"],
    ["full", "转发与内核直连", "额外启用 eBPF 直连统计，每个数据包会增加少量处理。直连字节为估算下限。"],
  ];
  actions.openModal({
    title: "出口统计设置",
    bodyHTML: `<div class="usage-options">${options
      .map(
        ([v, label, hint]) => `
      <label><input type="radio" name="usage-mode" value="${v}" ${mode === v ? "checked" : ""}>
      <span><strong>${label}</strong><small>${hint}</small></span></label>`,
      )
      .join("")}
      <p class="diag-note">启用后将为 dae 配置仅限本机的 127.0.0.1:19527 接口。面板自动生成私有令牌，关闭配置写入权限。需要支持 Native API 的 dae 版本。</p>
      <p class="diag-note">保存后请在「概览」停止并重新启动 dae，期间连接会中断。热重载无法切换统计模式。</p>
      <p class="usage-warning" role="alert"></p></div>`,
    footerHTML: `<button id="usage-cancel" class="btn">取消</button><button id="usage-save" class="btn btn-primary" disabled>保存设置</button>`,
    onMount(box) {
      const save = box.querySelector("#usage-save");
      const selected = () => box.querySelector('[name="usage-mode"]:checked').value;
      box.querySelector(".usage-options").onchange = () => {
        save.disabled = selected() === mode;
      };
      box.querySelector("#usage-cancel").onclick = () => actions.closeModal();
      save.onclick = async () => {
        if (store.dirty || store.applying) return;
        save.disabled = true;
        if (await actions.saveUsage(selected())) {
          if (save.isConnected) actions.closeModal();
        } else {
          save.disabled = false;
          const warning = box.querySelector(".usage-warning");
          if (warning) warning.textContent = "设置未保存，请检查内核版本及日志。";
        }
      };
    },
  });
}

function outletView(data, breakdownData) {
  const { core, mode, coreError } = data;
  const settings =
    ["preview", "external"].includes(mode) || data.mock
      ? ""
      : `<button class="btn btn-sm" data-usage-settings>${mode ? "统计设置" : "启用统计"}</button>`;
  const head = `<div class="diag-heading"><h2 class="panel-title">出口流量</h2>${settings}</div>`;
  if (!core) {
    const hint =
      mode === "external"
        ? "请检查本机 dae 的监听地址和令牌。"
        : mode
          ? "若刚保存设置，请在概览停止并重新启动 dae。"
          : "启用后可查看各策略组的累计流量、占比及失败次数。WAN 用量独立统计。";
    return (
      head +
      `<div class="usage-empty">${icon("route")}<b>${esc(coreError || "出口统计未启用")}</b><span>${hint}</span></div>`
    );
  }
  const { rows, total, directShare } = breakdownData;
  const status = {
    disabled: "仅含用户态转发，未计内核直连",
    partial: "直连统计不完整",
    unavailable: "无法确认直连统计状态",
  };
  const ratio =
    directShare === null
      ? status[core.directStatus] || "暂无可比较流量"
      : `代理 ${esc(pct(100 - directShare))} · 直连 ${esc(pct(directShare))}`;
  const legend = rows
    .map((row, i) => {
      const title = esc(row.name + " · " + details(row) + " · " + row.failures + " 次失败");
      return `<button class="usage-row" data-outlet="${i}" data-name="${esc(row.name)}" title="${title}" aria-label="${title}" aria-pressed="false">
      <i style="background:${row.color}"></i><span>${esc(row.name)}${row.failures ? `<small>${row.failures} 次失败</small>` : ""}</span>
      <b>${bytes(row.value)}</b><span>${total ? esc(pct(row.share)) : "—"}</span></button>`;
    })
    .join("");
  const arcs = rows
    .map((r, i) =>
      r.value
        ? `<circle data-arc="${i}" cx="60" cy="60" r="52" pathLength="100" stroke="${r.color}"
    stroke-dasharray="${r.share} ${100 - r.share}" stroke-dashoffset="${-r.offset}"/>`
        : "",
    )
    .join("");
  return (
    head +
    `<div class="usage-distribution">
      <div class="usage-ring"><svg viewBox="0 0 120 120" fill="none" stroke-width="11" aria-hidden="true">
        <circle cx="60" cy="60" r="52" stroke="var(--bg-subtle)"/>${arcs}</svg>
        <span><small>累计流量</small><strong>${bytes(total)}</strong></span></div>
      <div class="usage-legend">${legend || "暂无出口数据"}</div>
    </div>
    <div class="usage-summary" data-outlet-summary>${ratio}</div>
    <div class="usage-foot">自 ${esc(stamp(core.since))} 起 · ${core.combined ? "精简出口统计" : "dae 出口计数"}${directShare !== null ? "，含直连估算" : ""}</div>`
  );
}

function dayView({ day, source }) {
  const high = Math.max(1, ...day.hours.map(amount));
  const bars = day.hours
    .map((row, i) => {
      const title = hh(i) + " · " + (row.known ? details(row) : i > day.hour ? "尚未到达" : "未采集");
      const height = (n) => ((100 * n) / high).toFixed(4) + "%";
      return `<button class="usage-bar ${!row.known && i <= day.hour ? "usage-gap" : ""}" data-hour="${i}"
      title="${title}" aria-label="${title}" aria-pressed="false">
      ${row.known ? `<i style="height:${height(row.upload)}"></i><i style="height:${height(row.download)}"></i>` : ""}
      </button>`;
    })
    .join("");
  const comparison =
    day.yesterdayAtTime == null || day.partial || !day.known
      ? "昨日或今日缺少完整的同期采样"
      : `昨日同期 ${bytes(day.yesterdayAtTime)}`;
  const last = day.updatedAt ? stamp(day.updatedAt).slice(11, 16) : "";
  const note = !source
    ? "未检测到 WAN 接口"
    : !day.known
      ? "等待下一次采样"
      : day.partial
        ? "仅含已采集时段"
        : "路由器本地时间";
  return `<div class="diag-heading"><h2 class="panel-title">今日用量</h2>
      <span class="text-muted">${esc(day.date)}</span></div>
    <div class="usage-totals"><strong>${day.known ? bytes(amount(day)) : "—"}</strong>
      <span title="${comparison}">较昨日同期 <b>${compareDay(day)}</b></span></div>
    <div class="usage-key" data-hour-summary>${day.known ? "<i></i>下载 " + bytes(day.download) + "<i></i>上传 " + bytes(day.upload) : "下载 / 上传"}</div>
    <div class="usage-bars" role="group" aria-label="今日 24 小时流量">${bars}</div>
    <div class="usage-ticks"><span>00:00</span><span>12:00</span><span>23:00</span></div>
    <div class="usage-foot">${esc([source, last, note].filter(Boolean).join(" · "))}</div>`;
}

// Share three handlers across all rows instead of capturing each button
// and its siblings in a new closure at every refresh.
function select(container, apply) {
  let pinned = null;
  const hover = (ev) => {
    const button = ev.target.closest("button");
    if (button && !button.contains(ev.relatedTarget)) apply(button);
  };
  container.onmouseover = hover;
  container.onmouseout = (ev) => {
    const button = ev.target.closest("button");
    if (button && !button.contains(ev.relatedTarget)) apply(pinned);
  };
  container.onclick = (ev) => {
    const button = ev.target.closest("button");
    if (!button) return;
    pinned?.setAttribute("aria-pressed", "false");
    pinned = pinned === button ? null : button;
    pinned?.setAttribute("aria-pressed", "true");
    apply(pinned);
  };
}

function bindDay(card) {
  const key = card.querySelector("[data-hour-summary]");
  const dayText = key.innerHTML;
  select(card.querySelector(".usage-bars"), (button) => {
    if (button) key.textContent = button.title;
    else key.innerHTML = dayText;
    key.classList.toggle("is-hour", !!button);
  });
}

function bindOutlets(card, summary, actions) {
  const settings = card.querySelector("[data-usage-settings]");
  if (settings) settings.onclick = () => usageSettings(actions);
  if (!summary) return;
  const caption = card.querySelector("[data-outlet-summary]");
  const ratio = caption.textContent;
  const label = card.querySelector(".usage-ring span");
  const arcs = card.querySelectorAll("[data-arc]");
  select(card.querySelector(".usage-legend"), (button) => {
    const index = button?.dataset.outlet;
    for (const arc of arcs) arc.style.opacity = !button || arc.dataset.arc === index ? "1" : "0.2";
    const row = button && summary.rows[index];
    caption.textContent = row ? details(row) : ratio;
    label.querySelector("small").textContent = row ? row.name : "累计流量";
    label.querySelector("strong").textContent = bytes(row ? row.value : summary.total);
  });
}

function replaceCard(card, html, bind) {
  const selected = card.querySelector('[aria-pressed="true"]');
  const focused = card.contains(document.activeElement) ? document.activeElement : null;
  const scrollTop = card.querySelector(".usage-legend")?.scrollTop || 0;
  card.innerHTML = html;
  bind();
  // Match by name even if live counts reordered the outlets. Do not keep
  // references to the old DOM beyond this update.
  if (selected || focused) {
    const match = (button, old) =>
      old.dataset.name != null
        ? old.dataset.name === button.dataset.name
        : old.dataset.hour != null
          ? old.dataset.hour === button.dataset.hour
          : old.hasAttribute("data-usage-settings") && button.hasAttribute("data-usage-settings");
    for (const button of card.querySelectorAll("button")) {
      if (selected && match(button, selected)) button.click();
      if (focused && match(button, focused)) button.focus({ preventScroll: true });
    }
  }
  const legend = card.querySelector(".usage-legend");
  if (legend) legend.scrollTop = scrollTop;
}

function sameOutlets(a, b) {
  if (!a || !b) return a === b;
  if (a.since !== b.since || a.combined !== b.combined || a.directStatus !== b.directStatus || a.outbounds.length !== b.outbounds.length)
    return false;
  return a.outbounds.every((row, i) => {
    const prev = b.outbounds[i];
    return (
      row.name === prev.name &&
      row.upload === prev.upload &&
      row.download === prev.download &&
      row.failures === prev.failures
    );
  });
}

const activeInterval = 15000;
const maxInterval = 60000;

// Piggyback on the visible page's existing stats loop, with no background
// timer. An old request cannot update a page that has been navigated away.
export function mountUsage(root, actions) {
  let pending = false,
    interval = activeInterval,
    lastRead = -Infinity,
    lastTick = 0,
    hadTraffic = false,
    lastCore,
    lastDay = "",
    lastStatus = "";
  root.refreshUsage = async (force = false) => {
    if (!root.isConnected || pending || document.hidden) return;
    const now = performance.now();
    // Wake an idle card when WAN traffic resumes or the telemetry loop
    // returns from a background tab. Never let WAN traffic defeat retry limits.
    const traffic = store.stats.uploadBps > 0 || store.stats.downloadBps > 0;
    if (lastCore && ((traffic && !hadTraffic) || now - lastTick > activeInterval)) interval = activeInterval;
    lastTick = now;
    hadTraffic = traffic;
    if (!force && now - lastRead < interval) return;
    // Load once for stable layout, then skip polls while both cards are off screen.
    if (!force && Number.isFinite(lastRead)) {
      const { top, bottom } = root.getBoundingClientRect();
      if (bottom <= 0 || top >= window.innerHeight) return;
    }
    pending = true;
    lastRead = now;
    try {
      const data = await apiFetch("/api/v1/usage", { cache: "no-store", timeoutMs: 5000 });
      if (!data.ok || data.day?.hours?.length !== 24) throw new Error(data.error || "流量数据暂不可用");
      if (!root.isConnected) return;
      if (!root.querySelector(".day-card")) {
        root.innerHTML =
          '<section class="panel panel-pad outlet-card"></section><section class="panel panel-pad day-card"></section>';
        lastDay = lastStatus = "";
      }
      const status = [data.mode, data.mock, data.coreError].join("|");
      const changed = status !== lastStatus || !sameOutlets(data.core, lastCore);
      if (force || changed) {
        const card = root.querySelector(".outlet-card");
        const summary = data.core ? breakdown(data.core) : null;
        replaceCard(card, outletView(data, summary), () => bindOutlets(card, summary, actions));
        lastStatus = status;
        lastCore = data.core;
      }
      // WAN samples normally change only once a minute. Leave the hourly
      // bars mounted while fetching more frequent outlet updates.
      const { day, source } = data;
      const sample = [day.date, day.hour, day.updatedAt, day.partial, source].join("|");
      if (force || !day.updatedAt || sample !== lastDay) {
        const card = root.querySelector(".day-card");
        replaceCard(card, dayView(data), () => bindDay(card));
        lastDay = sample;
      }
      if (data.core && changed) interval = activeInterval;
      else if (!data.mode && !data.core) interval = maxInterval;
      else interval = Math.min(maxInterval, interval * 2);
    } catch (err) {
      lastCore = undefined;
      interval = Math.min(maxInterval, interval * 2);
      if (root.isConnected) {
        root.innerHTML = `<div class="panel panel-pad usage-failed" role="status">${esc(err.message)}<button class="btn btn-sm">重试</button></div>`;
        root.querySelector("button").onclick = () => root.refreshUsage(true);
      }
    } finally {
      pending = false;
    }
  };
  root.refreshUsage();
}
