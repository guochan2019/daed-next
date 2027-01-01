import { apiFetch, escapeHTML as esc, store } from "./store.js";
import { icon } from "./icons.js";

const history = [];
const routeLabels = { unknown: "待确认", matched: "条件匹配", fallback: "默认出口", miss: "未匹配" };

function showTrace(trace) {
  const rows = trace.rows;
  const last = rows.at(-1);
  const candidates = [
    ...new Set(rows.filter((r) => r.result !== "miss").map((r) => r.outbound || "未知出口")),
  ];
  const summary = trace.uncertain
    ? `<strong>候选出口 · ${esc(candidates.slice(0, 6).join(" / "))}${candidates.length > 6 ? "…" : ""}</strong>
       <p>前序规则尚未排除。请补充源地址、目标 IP 或检查本机 Geo 数据。</p>`
    : `<strong>预计出口 · ${esc(trace.outbound)}</strong><p>配置第 ${esc(last.line)} 行 · ${routeLabels[last.result]}，共检查 ${rows.length} 条。</p>`;
  return `<div class="diag-callout ${trace.uncertain ? "diag-warn" : ""}">${summary}</div>
    <div class="diag-heading">匹配过程 <span class="text-muted">按生成的 config.dae 行号</span></div>
    <div class="trace-rows"></div>`;
}

function renderRows(container, rows) {
  let shown = 0;
  function more() {
    const part = rows.slice(shown, shown + 60);
    shown += part.length;
    container.insertAdjacentHTML(
      "beforeend",
      part
        .map(
          (row) => `<div class="trace-row">
      <div><span class="tag ${row.result === "unknown" ? "tag-warn" : row.result === "miss" ? "" : "tag-ok"}">${routeLabels[row.result]}</span>
      <span class="text-muted">L${esc(row.line)} · ${esc(row.reason || "默认出口")}</span></div>
      <code>${esc(row.expression)}</code></div>`,
        )
        .join(""),
    );
    if (shown < rows.length) {
      const btn = document.createElement("button");
      btn.className = "btn btn-sm";
      btn.textContent = `继续查看 · 余 ${rows.length - shown} 条`;
      btn.onclick = () => {
        btn.remove();
        more();
      };
      container.append(btn);
    }
  }
  more();
}

export function openRouteLab({
  openModal,
  closeModal,
  domain = "",
  destination = "",
  source = "",
  sourcePort = "",
  mac = "",
  port = 443,
  protocol = "tcp",
}) {
  openModal({
    title: "分流模拟",
    bodyHTML: `<form id="route-eval" class="diag-form">
      <p class="diag-note">使用当前分流表单或 DSL 草稿和本机 Geo 数据。只做离线推演，不会连接目标。域名与目标 IP 至少填写一项。</p>
      <div class="diag-grid">
        <label>域名<input class="input mono" name="domain" value="${esc(domain)}" placeholder="example.com" maxlength="254" autocomplete="off"></label>
        <label>目标 IP<input class="input mono" name="destination" value="${esc(destination)}" placeholder="IPv4 或 IPv6" maxlength="45" autocomplete="off"></label>
        <label>传输协议<select class="select" name="protocol"><option value="tcp">TCP</option><option value="udp">UDP</option></select></label>
        <label>目标端口<input class="input mono" name="port" type="number" min="1" max="65535" value="${esc(port)}" required></label>
      </div>
      <details class="diag-more" ${source ? "open" : ""}><summary>源设备和进程（可选）</summary>
        <div class="diag-grid">
          <label>源 IP<input name="source" class="input mono" value="${esc(source)}" placeholder="192.168.1.10" maxlength="45"></label>
          <label>源端口<input class="input mono" name="sourcePort" type="number" min="1" max="65535"></label>
          <label>设备 MAC<input class="input mono" name="mac" value="${esc(mac)}" placeholder="00:11:22:33:44:55" maxlength="17"></label>
          <label>本机进程<input class="input mono" name="process" maxlength="128" placeholder="留空表示转发流量"></label>
        </div>
      </details>
    </form><div id="route-result" class="diag-results" aria-live="polite"></div>`,
    footerHTML: `<button class="btn" id="route-dismiss">关闭</button><button class="btn btn-primary" type="submit" form="route-eval">${icon("route")}开始模拟</button>`,
    onMount(box) {
      const form = box.querySelector("#route-eval");
      const result = box.querySelector("#route-result");
      const run = box.querySelector('[form="route-eval"]');
      let revision = 0;
      box.querySelector("#route-dismiss").onclick = closeModal;
      form.elements.protocol.value = protocol;
      form.elements.sourcePort.value = sourcePort;
      form.elements.domain.focus();
      form.oninput = () => {
        revision++;
        result.replaceChildren();
      };
      form.onsubmit = async (event) => {
        event.preventDefault();
        if (run.disabled) return;
        const input = Object.fromEntries([...new FormData(form)].map(([k, v]) => [k, v.trim()]));
        input.port = Number(input.port);
        input.sourcePort = Number(input.sourcePort);
        const current = ++revision;
        result.textContent = "正在检查规则…";
        run.disabled = true;
        try {
          const { snapshots, auth, ...state } = store.state;
          const payload =
            !store.dirty && state.revision ? { revision: state.revision, input } : { state, input };
          const data = await apiFetch("/api/v1/routing/trace", {
            method: "POST",
            body: JSON.stringify(payload),
          });
          if (!data.ok || !data.trace?.rows?.length) throw new Error(data.error || "未返回有效的模拟结果");
          if (current !== revision || !form.isConnected || box.parentElement.classList.contains("hidden")) return;
          result.innerHTML = showTrace(data.trace);
          renderRows(result.querySelector(".trace-rows"), data.trace.rows);
          result.firstElementChild.scrollIntoView({ block: "nearest" });
        } catch (err) {
          if (current === revision) result.textContent = err.message;
        } finally {
          run.disabled = false;
        }
      };
    },
  });
}

export function openDnsQuery({ openModal, closeModal, domain = "" }) {
  const mock = store.stats.mockMode;
  openModal({
    title: "DNS 查询",
    bodyHTML: `<form id="dns-lookup" class="diag-form">
      <p class="diag-note">${mock ? "本地预览已关闭真实 DNS 查询。请在运行面板的设备上使用。" : "在面板所在设备查询，使用系统解析器或已保存的 dae 本机监听。查询记录仅保留在当前页面，最多 12 条。"}</p>
      <label>查询域名<input class="input mono" name="domain" required placeholder="example.com" value="${esc(domain)}" maxlength="254" autocomplete="off"></label>
      <div class="diag-grid">
        <label>解析器<select class="select" name="resolver"><option value="system">系统解析器</option><option value="dae">dae 本机监听</option></select></label>
        <label>记录类型<select class="select" name="type"><option value="A">A · IPv4</option><option value="AAAA">AAAA · IPv6</option></select></label>
      </div>
    </form><div class="diag-results" id="dns-results" aria-live="polite"></div>`,
    footerHTML: `<button class="btn btn-subtle" id="dns-history-clear">清空记录</button>
      <button class="btn" id="dns-dismiss">关闭</button><button class="btn btn-primary" form="dns-lookup" ${mock ? "disabled" : ""}>查询</button>`,
    onMount(box) {
      const form = box.querySelector("form");
      const results = box.querySelector("#dns-results");
      const clear = box.querySelector("#dns-history-clear");
      const run = box.querySelector('[form="dns-lookup"]');
      box.querySelector("#dns-dismiss").onclick = closeModal;
      form.elements.domain.focus();
      const render = () => {
        clear.disabled = !history.length || run.disabled;
        results.innerHTML = history
          .map(
            (r, i) => `<div class="trace-row">
          <div><b>${esc(r.domain)}</b><span class="tag">${esc(r.type)}</span>
            <span class="text-muted">${r.resolver === "dae" ? "dae" : "系统"} · ${esc(r.time)}${r.elapsedMs != null ? " · " + esc(r.elapsedMs) + " ms" : ""}</span></div>
          ${r.error ? `<span class="text-sec">${esc(r.error)}</span>` : ""}
          ${(r.answers || []).map((ip, j) => `<div><code>${esc(ip)}</code><button class="btn btn-sm" data-dns-to-trace="${i}" data-ip="${j}">模拟分流</button></div>`).join("")}
        </div>`,
          )
          .join("");
        results.querySelectorAll("[data-dns-to-trace]").forEach(
          (btn) =>
            (btn.onclick = () => {
              const item = history[btn.dataset.dnsToTrace];
              openRouteLab({
                openModal,
                closeModal,
                domain: item.domain,
                destination: item.answers[btn.dataset.ip],
              });
            }),
        );
      };
      clear.onclick = () => {
        history.length = 0;
        render();
      };
      render();
      form.onsubmit = async (event) => {
        event.preventDefault();
        if (mock || run.disabled) return;
        const req = Object.fromEntries(new FormData(form));
        run.disabled = clear.disabled = true;
        run.textContent = "查询中…";
        try {
          const data = await apiFetch("/api/v1/dns/query", {
            method: "POST",
            timeoutMs: 7000,
            body: JSON.stringify(req),
          });
          if (!form.isConnected || box.parentElement.classList.contains("hidden")) return;
          if (!data.ok && !data.domain) throw new Error(data.error || "解析器不可用");
          history.unshift({ ...data, time: new Date().toLocaleTimeString() });
          history.length = Math.min(12, history.length);
          render();
        } catch (err) {
          render();
          const msg = document.createElement("p");
          msg.textContent = err.message;
          results.prepend(msg);
        } finally {
          run.disabled = false;
          run.textContent = "查询";
          clear.disabled = !history.length;
        }
      };
    },
  });
}
