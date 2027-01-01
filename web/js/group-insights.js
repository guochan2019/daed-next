import { activeNodes, escapeHTML as esc, store } from "./store.js";
import { matchNodesForGroup } from "./presets.js";

const history = new Map();
const ttl = 10 * 60 * 1000;
const kinds = { http: "代理 HTTP", tcp: "入口 TCP", tls: "入口 TLS", quic: "入口 QUIC", udp: "入口 UDP" };
const ok = (sample) =>
  sample.status === "ok" &&
  sample.alive &&
  Object.hasOwn(kinds, sample.method) &&
  Number.isFinite(sample.latencyMs) &&
  sample.latencyMs >= 0;

export function observeNodeHealth(state, measurement) {
  const live = new Set();
  for (const node of activeNodes(state)) {
    live.add(node.id);
    const old = history.get(node.id);
    if (old && old.uri !== node.uri) history.delete(node.id);
    const sample = measurement(node);
    const at = Date.parse(sample?.checkedAt);
    if (!Number.isFinite(at)) continue;
    const data = history.get(node.id) || { uri: node.uri, rows: [] };
    if (data.rows.at(-1)?.at > at) continue;
    if (data.rows.at(-1)?.at === at) data.rows.pop();
    data.rows.push({ at, method: sample.method, ms: sample.latencyMs, success: ok(sample) });
    if (data.rows.length > 10) data.rows.shift();
    history.set(node.id, data);
  }
  for (const key of history.keys()) if (!live.has(key)) history.delete(key);
}

export function isFreshProbe(r, now = Date.now()) {
  const age = now - Date.parse(r?.checkedAt);
  return age >= -30000 && age <= ttl && ok(r);
}

export function rankCandidates(nodes, now = Date.now()) {
  return nodes
    .map((node) => {
      const data = history.get(node.id);
      const rows = data?.uri === node.uri ? data?.rows || [] : [];
      const last = rows.at(-1);
      const method = last?.method;
      const recent = rows.filter((r) => r.method === method && now - r.at <= ttl && r.at <= now + 30000);
      const good = recent.filter((r) => r.success);
      const mean = good.length ? good.reduce((a, b) => a + b.ms, 0) / good.length : null;
      const jitter = good.length ? good.reduce((a, b) => a + Math.abs(b.ms - mean), 0) / good.length : null;
      const reason = !last
        ? "未测速"
        : !recent.includes(last)
          ? "样本已过期"
          : !last.success
            ? "最近探测异常"
            : "";
      const cost = reason ? Infinity : mean + jitter + 1000 * (1 - good.length / recent.length);
      return {
        node,
        method,
        reason,
        cost,
        mean,
        jitter,
        success: good.length,
        count: recent.length,
        endpoint: node.address && node.port ? node.address.toLowerCase() + ":" + node.port : null,
      };
    })
    .sort(
      (a, b) =>
        Number(Boolean(a.reason)) - Number(Boolean(b.reason)) ||
        Number(b.method === "http") - Number(a.method === "http") ||
        a.cost - b.cost ||
        b.count - a.count,
    );
}

export function getRecommendations(ranked) {
  const best = ranked.find((row) => !row.reason);
  const backup =
    best?.endpoint && ranked.find((r) => !r.reason && r.endpoint && r.endpoint !== best.endpoint);
  return { best, backup };
}

export function openGroupInsights({ state, groupIndex, openModal, closeModal, onSelect, onProbe }) {
  const group = state.groups[groupIndex];
  const candidates = matchNodesForGroup(group, activeNodes(state));
  let unsupported = (group.mode === "raw" && group.rawFilterDsl?.trim()) || group.mode === "uci";
  for (const filter of [group.filter?.includeRegex, group.filter?.excludeRegex]) {
    if (filter)
      try {
        new RegExp(filter, "i");
      } catch {
        unsupported = true;
      }
  }
  openModal({
    title: "健康优选 · " + group.name,
    bodyHTML: `<div class="diag-results" id="group-rank"></div>`,
    footerHTML: `<button class="btn" id="rank-close">关闭</button>
      ${unsupported ? "" : `<button class="btn btn-primary" id="rank-probe" ${!candidates.length || store.probing ? "disabled" : ""}>本组测速</button>`}`,
    onMount(box) {
      const root = box.querySelector("#group-rank");
      const probe = box.querySelector("#rank-probe");
      box.querySelector("#rank-close").onclick = closeModal;
      if (unsupported) {
        root.textContent = "此组使用自定义筛选或无效正则，无法确认候选范围。请在策略组管理中核对筛选条件。";
        return;
      }
      function draw() {
        const ranked = rankCandidates(candidates);
        const { best, backup } = getRecommendations(ranked);
        root.innerHTML = `<div class="diag-callout">
          <strong>${best ? "建议优先 · " + esc(best.node.name) : "暂无可推荐节点"}</strong>
          <p>${backup ? "不同入口的候补 · " + esc(backup.node.name) : best ? "暂无其他已确认的健康入口" : "先进行本组测速，最近一次失败或已过期的节点不参与推荐。"}</p></div>
          <div class="diag-heading">候选健康度 <span class="text-muted">可用 ${ranked.filter((r) => !r.reason).length} / ${ranked.length}</span></div>
          <p class="diag-note">优先代理 HTTP 结果。入口测试仅反映到节点的连通性。选择后会固定该节点，不会自动切换。</p>
          <details class="diag-more"><summary>如何排序</summary><p class="diag-note">取本页近 10 分钟内最多 10 次同类测速，以平均延迟、平均绝对偏差和失败率 × 1000 毫秒之和升序排列。候补排除相同地址与端口。仅一次测量时，稳定性仍待观察。</p></details>
          <div class="rank-list"></div>`;
        const list = root.querySelector(".rank-list");
        let offset = 0;
        function next() {
          for (const item of ranked.slice(offset, offset + 30)) {
            const { node, reason, method, success, count, mean, jitter } = item;
            const row = document.createElement("div");
            row.className = "rank-entry";
            const detail =
              reason ||
              `${kinds[method]} · 均值 ${Math.round(mean)} ms · 成功 ${success}/${count}${success > 1 ? " · 波动 " + Math.round(jitter) + " ms" : ""}`;
            row.innerHTML = `<div><strong>${esc(node.name)}</strong>
              ${item === best ? '<span class="tag tag-ok">优先</span>' : item === backup ? '<span class="tag tag-primary">候补</span>' : ""}
              <p class="diag-note">${esc(detail)}</p></div>`;
            if (!reason) {
              const btn = document.createElement("button");
              btn.className = "btn btn-sm";
              btn.disabled = group.policy === "fixed" && group.pinnedNodeId === node.id;
              btn.textContent = btn.disabled ? "已固定" : "选用";
              btn.dataset.rankPick = node.id;
              btn.onclick = () => {
                closeModal();
                onSelect(node.id);
              };
              row.append(btn);
            }
            list.append(row);
          }
          offset += 30;
          if (offset < ranked.length) {
            const more = document.createElement("button");
            more.className = "btn btn-sm";
            more.textContent = "查看更多";
            more.onclick = () => {
              more.remove();
              next();
            };
            list.append(more);
          }
        }
        next();
      }
      draw();
      if (probe)
        probe.onclick = async () => {
          probe.disabled = true;
          probe.textContent = "测速中…";
          root.querySelectorAll("button").forEach((btn) => (btn.disabled = true));
          try {
            await onProbe(candidates.map((n) => n.id));
          } finally {
            if (root.isConnected) {
              probe.disabled = false;
              probe.textContent = "本组测速";
              draw();
            }
          }
        };
    },
  });
}
