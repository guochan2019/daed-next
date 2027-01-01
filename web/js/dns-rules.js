import { escapeHTML as esc } from "./store.js";
import { icon } from "./icons.js";
import { dnsFallback, dnsExpressionError } from "./dns.js";

function targets(dns, kind, selected) {
  const builtins = kind === "request" ? ["asis", "reject"] : ["accept", "reject"];
  const choices = new Set([...dns.upstreams.map(up => up.tag), ...builtins]);
  // Keep a nonstandard target visible when opening an imported rule.
  if (selected) choices.add(selected);
  return [...choices].map(value =>
    `<option value="${esc(value)}" ${value === selected ? "selected" : ""}>${esc(value)}</option>`
  ).join("");
}

// Update the affected list only. The network form, credentials and other DNS
// controls retain their draft values and focus during a rule edit.
export function mountDnsRules(root, dns, { openModal, closeModal, changed, managedAAAA }) {
  if (!root) return;
  const responseFallback = dns.responseFallback?.trim() || "accept";
  root.innerHTML = `
    <div data-dns-rows="request"></div>
    <div data-dns-rows="response"></div>
    <label class="dns-response-default">响应兜底
      <select class="select select-sm mono" id="dns-resp-fb">${targets(dns, "response", responseFallback)}</select>
    </label>`;
  root.querySelector("#dns-resp-fb").onchange = e => {
    dns.responseFallback = e.target.value;
    changed();
  };

  for (const kind of ["request", "response"]) {
    const request = kind === "request";
    const key = kind + "Rules";
    const label = request ? "请求" : "响应";
    const list = root.querySelector(`[data-dns-rows="${kind}"]`);
    const rows = dns[key] || [];

    function draw(focusIndex) {
      list.innerHTML = `
        <div class="dns-heading">
          <h3 class="field-label">DNS ${label}规则 <span class="tag">${rows.length}</span></h3>
          <button type="button" class="btn btn-sm" data-dns-add="${kind}" aria-label="新增 DNS ${label}规则">${icon("plus")}新增</button>
        </div>
        ${request && managedAAAA ? `<div class="field-hint" title="${esc(managedAAAA)}">IPv6 策略会自动过滤境外 AAAA 请求，可在「日志与体检」调整。</div>` : ""}
        <div class="dns-rules">
          ${rows.map((r, i) => `
            <div class="dns-rule">
              <label class="toggle">
                <input type="checkbox" data-${request ? "dreq" : "dresp"}-tog="${i}" aria-label="启用第 ${i+1} 条 DNS ${label}规则" ${r.enabled !== false ? "checked" : ""}>
                <span class="toggle-slider"></span>
              </label>
              <div class="dns-rule-info">
                ${r.comment ? `<div class="dns-rule-title">${esc(r.comment)}</div>` : ""}
                <code>${esc(r.expr)} <span aria-hidden="true">→</span> <b>${esc(r.target)}</b></code>
              </div>
              <div class="dns-rule-actions">
                <button class="btn btn-sm btn-subtle" data-dns-up="${i}" aria-label="上移第 ${i+1} 条 DNS ${label}规则" ${i === 0 ? "disabled" : ""}>↑</button>
                <button class="btn btn-sm btn-subtle" data-dns-down="${i}" aria-label="下移第 ${i+1} 条 DNS ${label}规则" ${i === rows.length-1 ? "disabled" : ""}>↓</button>
                <button class="btn btn-sm" data-dns-edit="${i}" aria-label="编辑第 ${i+1} 条 DNS ${label}规则">编辑</button>
              </div>
            </div>`).join("") || `<p class="field-hint">暂无自定义${label}规则，使用${label}兜底。</p>`}
        </div>`;
      if (focusIndex !== undefined) {
        const index = Math.min(focusIndex, rows.length - 1);
        list.querySelector(index < 0 ? "[data-dns-add]" : `[data-dns-edit="${index}"]`)?.focus({preventScroll:true});
      }
    }

    function commit(index) {
      dns[key] = rows;
      changed();
      draw(index);
    }

    function edit(index) {
      const old = rows[index];
      const defaultTarget = request ? dnsFallback(dns) : "accept";
      openModal({
        title: `${old ? "编辑" : "新增"} DNS ${label}规则`,
        bodyHTML: `
          <label class="field">匹配表达式
            <textarea class="textarea mono" id="dns-rule-expr" required spellcheck="false" rows="3"
              placeholder="${request ? "qname(geosite:cn)" : "ip(geoip:private)"}">${esc(old?.expr)}</textarea>
            <span class="field-hint">只填写条件，多项条件用 &amp;&amp; 连接。${old ? "" : "新规则添加到列表末尾。"}</span>
          </label>
          <label class="field">${request ? "目标上游或动作" : "处理动作或重查上游"}
            <select class="select mono" id="dns-rule-target">${targets(dns, kind, old?.target || defaultTarget)}</select>
          </label>
          <label class="field">备注（可选）<input class="input" id="dns-rule-comment" value="${esc(old?.comment)}"></label>`,
        footerHTML: `
          ${old ? '<button class="btn btn-danger-text" id="dns-rule-remove">删除</button>' : ""}
          <button class="btn" id="dns-rule-cancel">取消</button>
          <button class="btn btn-primary" id="dns-rule-save">确定</button>`,
        onMount(box) {
          const field = box.querySelector("#dns-rule-expr");
          field.focus();
          field.oninput = () => field.setCustomValidity("");
          box.querySelector("#dns-rule-cancel").onclick = () => closeModal();
          box.querySelector("#dns-rule-save").onclick = () => {
            const expr = field.value.trim();
            field.setCustomValidity(dnsExpressionError(expr, dns.upstreams));
            if (!field.reportValidity()) return;
            const target = box.querySelector("#dns-rule-target").value;
            const comment = box.querySelector("#dns-rule-comment").value.trim();
            rows[index] = { ...(old || {id: `dns-${kind}-${Date.now()}`, enabled: true}), expr, target, comment };
            closeModal();
            commit(index);
          };
          if (old) box.querySelector("#dns-rule-remove").onclick = () => {
            const footer = box.querySelector("#modal-footer");
            const buttons = Array.from(footer.childNodes);
            footer.innerHTML = `<span>删除第 ${index + 1} 条规则？</span>
              <button class="btn" id="dns-rule-back">返回</button>
              <button class="btn btn-primary" id="dns-rule-confirm">确认删除</button>`;
            const back = footer.querySelector("#dns-rule-back");
            back.focus();
            back.onclick = () => {
              footer.replaceChildren(...buttons);
              field.focus();
            };
            footer.querySelector("#dns-rule-confirm").onclick = () => {
              rows.splice(index, 1);
              closeModal();
              commit(index);
            };
          };
        },
      });
    }
    list.onchange = event => {
      const input = event.target;
      rows[Number(input.dataset.dreqTog ?? input.dataset.drespTog)].enabled = input.checked;
      changed();
    };
    list.onclick = event => {
      const button = event.target.closest("button");
      if (!button || button.disabled) return;
      const { dnsAdd, dnsEdit, dnsUp, dnsDown } = button.dataset;
      if (dnsAdd) return edit(rows.length);
      if (dnsEdit !== undefined) return edit(Number(dnsEdit));
      const index = Number(dnsUp ?? dnsDown);
      const next = index + (dnsUp !== undefined ? -1 : 1);
      [rows[index], rows[next]] = [rows[next], rows[index]];
      commit(next);
    };
    draw();
  }
}
