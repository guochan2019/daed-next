import { store, apiFetch, escapeHTML as esc, toast, formatBytes } from "./store.js";
import { insertRoutingPreset } from "./presets.js";

const formats = {auto:"自动识别", clash:"Clash 规则集", domain:"纯域名列表", ipcidr:"纯 IP/CIDR 列表"};
const periods = {0:"仅手动", 6:"每 6 小时", 12:"每 12 小时", 24:"每天", 168:"每周"};
const endpoint = "/api/v1/rulesets";
let busy = false;

function conditions(set) {
  const rows = [];
  if (set.domainCount) rows.push({field:"domain",value:`ext:"daestudio-site.dat:${set.tag}"`});
  if (set.ipCount) rows.push({field:"dip",value:`ext:"daestudio-ip.dat:${set.tag}"`});
  return rows;
}

function options(values, selected) {
  return Object.entries(values).map(([key,label])=>`<option value="${esc(key)}" ${String(selected)===key?"selected":""}>${esc(label)}</option>`).join("");
}

async function copyReferences(set) {
  const rows = conditions(set);
  if (set.domainCount) rows.push({...rows[0], field:"qname"});
  const text = rows.map(c=>`${c.field}(${c.value})`).join("\n");
  if (navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(text);
  } else {
    const input = document.createElement("textarea");
    input.value = text;
    document.body.append(input);
    input.select();
    try { if (!document.execCommand("copy")) throw new Error("浏览器未允许复制"); }
    finally { input.remove(); }
  }
  toast("已复制引用语法","success");
}

export function mountRuleSets(root, {openModal, closeModal, changed}) {
  let files = [];
  let readOnly = false;
  let notice = "";
  function draw() {
    const list = store.state.ruleSets || [];
    root.innerHTML = `<header class="panel-head"><h2>远程规则集（自动转本地 .dat）</h2>
      <div class="toolbar"><button class="btn btn-sm" data-action="add">新增规则集</button>
      <button class="btn btn-sm" data-action="all" ${list.some(s=>s.enabled)?"":"disabled"}>全部更新</button></div></header>
      <div class="panel-pad">${notice ? `<p class="panel-desc" role="status">${esc(notice)}</p>` : ""}${list.length ? list.map(row).join("") : '<p class="text-muted">尚未添加远程规则集</p>'}
      <small class="text-muted">${files.map(f=>`${esc(f.name)} · ${f.exists?formatBytes(f.sizeBytes):"未生成"}`).join("　")}</small></div>`;
    root.toggleAttribute("inert", busy);
    root.setAttribute("aria-busy", String(busy));
    if (readOnly) root.querySelectorAll('button:not([data-action="copy"]):not([data-action="insert"])').forEach(b => b.disabled = true);
    if (busy) root.querySelectorAll("button").forEach(b=>b.disabled=true);
    function row(s,i) {
      const usable = s.enabled && (s.domainCount || s.ipCount);
      return `<article class="rs-row" data-index="${i}"><div class="rs-info"><strong>${esc(s.name || s.tag)}</strong>
        <code>${esc(s.tag)}</code> · ${s.enabled?"启用":"停用"}
        <span class="rs-url mono" title="${esc(s.url)}">${esc(s.url)}</span>
        <small>${esc(formats[s.format])} · ${esc(periods[s.autoUpdateHours])} · ${s.domainCount.toLocaleString()} 域名 · ${s.ipCount.toLocaleString()} IP 段${s.skippedCount?` · 跳过 ${s.skippedCount} 条`:""}</small>
        <small class="text-muted">${esc(s.lastMessage || "等待首次更新")}${s.lastUpdatedAt?" · 上次成功 "+esc(new Date(s.lastUpdatedAt).toLocaleString()):""}</small></div>
        <div class="toolbar"><button class="btn btn-sm" data-action="edit">编辑</button>
        <button class="btn btn-sm" data-action="update" ${s.enabled?"":"disabled"}>更新</button>
        <button class="btn btn-sm" data-action="insert" ${usable?"":"disabled"}>一键插入分流规则</button>
        <button class="btn btn-sm" data-action="copy" ${usable?"":"disabled"}>复制引用语法</button>
        <button class="btn btn-sm btn-danger-text" data-action="delete">删除</button></div></article>`;
    }
  }

  async function refresh() {
    const revision=store.state.revision;
    const data = await apiFetch(endpoint);
    if (!root.isConnected || revision!==store.state.revision) return;
    if (!data.ok) throw new Error(data.error);
    store.state.ruleSets = data.ruleSets;
    files = data.files;
    readOnly = !!data.readOnly;
    notice = data.warning || "";
    draw();
  }

  async function post(action, payload, saveButton) {
    if (busy) return;
    busy = true;
    draw();
    const hint=document.createElement("p");
    hint.className="panel-pad"; hint.setAttribute("role","status");
    hint.textContent=action==="update" || payload.updateNow ? "正在拉取并编译规则集…" : "正在保存规则集…";
    root.prepend(hint);
    if (saveButton) saveButton.disabled = true;
    try {
      const sources = action==="update" && !payload.id ? (store.state.ruleSets || []).filter(s=>s.enabled).length : 1;
      const data = await apiFetch(endpoint+"/"+action, {method:"POST",body:JSON.stringify(payload),timeoutMs:135000 + sources*45000});
      if (!data.ok) throw new Error(data.error);
      store.state.ruleSets = data.ruleSets;
      files = data.files;
      if (saveButton?.isConnected) closeModal();
      const updated = data.ruleSets.filter(s=>s.enabled && (action==="save"?s.tag===payload.tag:!payload.id || payload.id===s.id));
      toast(action==="update" || payload.updateNow ? `已更新 ${updated.length} 个规则集` : action==="delete"?"规则集已删除":"规则集已保存","success");
    } catch (e) {
      toast(e.message,"error");
      await refresh().catch(()=>{});
    } finally {
      busy = false;
      if (saveButton) saveButton.disabled = false;
      if (root.isConnected) draw();
      else document.querySelector("[data-rulesets]")?.dispatchEvent(new Event("rulesets-refresh"));
    }
  }

  function edit(set) {
    openModal({title:set?"编辑规则集":"新增规则集", bodyHTML:`<form id="rs-form" class="form-grid">
      <label class="field">标签<input class="input mono" name="tag" required maxlength="32" pattern="[a-z][a-z0-9_\\-]{0,31}" placeholder="my_ai" value="${esc(set?.tag)}"></label>
      <label class="field">备注名<input class="input" name="name" maxlength="80" value="${esc(set?.name)}"></label>
      <label class="field full">远程 URL<input class="input" type="url" name="url" required placeholder="https://" value="${esc(set?.url)}"></label>
      <label class="field">规则格式<select class="select" name="format">${options(formats,set?.format||"auto")}</select></label>
      <label class="field">更新周期<select class="select" name="period">${options(periods,set?.autoUpdateHours||0)}</select></label>
      <label><input type="checkbox" name="enabled" ${set?.enabled!==false?"checked":""}> 启用</label>
      <label><input type="checkbox" name="updateNow" ${!set?"checked":""}> 保存后立即拉取编译</label></form>`,
      footerHTML:'<button class="btn" data-cancel>取消</button><button class="btn btn-primary" form="rs-form" type="submit">保存规则集</button>',
      onMount(box) {
        box.querySelector("[data-cancel]").onclick=()=>closeModal();
        const form=box.querySelector("form");
        const f=form.elements;
        const sync=()=>{f.updateNow.disabled=!f.enabled.checked};
        sync();f.enabled.onchange=sync;
        form.onsubmit=e=>{
          e.preventDefault();
          post("save",{id:set?.id||"", tag:f.tag.value.trim(), name:f.namedItem("name").value.trim(),url:f.url.value.trim(),
            format:f.format.value,autoUpdateHours:Number(f.period.value),enabled:f.enabled.checked,updateNow:f.enabled.checked && f.updateNow.checked},e.submitter);
        };
      }});
  }

  function insert(set) {
    const names=[...new Set(["direct","block",...store.state.groups.filter(g=>g.enabled && g.name).map(g=>g.name)])];
    openModal({title:"插入分流规则",bodyHTML:`<label class="field">出站策略<select id="rs-out" class="select">${options(Object.fromEntries(names.map(n=>[n,n])),names.includes("proxy")?"proxy":"direct")}</select></label>`,
      footerHTML:'<button class="btn btn-primary" data-insert>插入规则</button>',
      onMount(box){box.querySelector("[data-insert]").onclick=()=>{
        const rules=conditions(set).map(c=>({name:set.name||set.tag,category:"custom",enabled:true,conditions:[c],outbound:box.querySelector("#rs-out").value}));
        const res=insertRoutingPreset({id:"rs-"+set.tag,title:set.name||set.tag,rules},store.state.routing,store.state.groups);
        if(res.error)return toast(res.error,"error");
        closeModal();
        if(res.changed)changed();
        toast(res.changed?"规则已插入，点击「保存并应用」生效":res.message);
      }}});
  }
  root.onclick=e=>{
    const button=e.target.closest("button[data-action]");
    if (!button || busy) return;
    const s=store.state.ruleSets?.[Number(button.closest("[data-index]")?.dataset.index)];
    switch(button.dataset.action){
      case "add":return edit();
      case "all":return post("update",{id:""});
      case "edit":return edit(s);
      case "update":return post("update",{id:s.id});
      case "delete":if(window.confirm("删除规则集 "+s.tag+"？"))post("delete",{id:s.id});return;
      case "insert":return insert(s);
      case "copy":return copyReferences(s).catch(e=>toast(e.message,"error"));
    }
  };
  const reload=()=>refresh().catch(e=>toast(e.message,"error"));
  root.addEventListener("rulesets-refresh",reload);
  draw();reload();
}
