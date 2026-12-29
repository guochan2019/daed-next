// The standalone panel also runs outside LuCI. Build the same DOM in both hosts.
function E(tag, attrs, children = []) {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs)) el.setAttribute(key, value);
  el.append(...children);
  return el;
}

const key = "daestudio_node_list_collapsed";
let collapsed = false;
let expanded = false;
let observer;
try { expanded = localStorage.getItem("daestudio_nodes_show_all") === "1"; } catch {}
try { collapsed = localStorage.getItem(key) === "1"; } catch {}

export function expandNodeList() {
  if (collapsed) setCollapsed(false);
  expanded = true;
}

function setCollapsed(value) {
  collapsed = value;
  try { localStorage.setItem(key, value ? "1" : "0"); } catch {}
}

export function renderNodeCards(root, nodes, probeBadge, bindActions) {
  const grid = root.querySelector("#nd-grid");
  const toggle = root.querySelector("#nd-collapse");
  const more = root.querySelector("#nd-more");
  grid.replaceChildren();
  let rendered = 0;
  const sync = () => {
    grid.hidden = collapsed;
    toggle.textContent = collapsed ? "▸ 展开列表" : "▾ 收起列表";
    toggle.setAttribute("aria-expanded", String(!collapsed));
    more.hidden = true;
    if (!grid.isConnected) return;
    if (collapsed) {
      grid.replaceChildren();
      rendered = 0;
      return;
    }
    if (!nodes.length) {
      if (!grid.firstChild) grid.append(E("div", {class: "empty-box"}, ["未找到匹配的节点"]));
      return;
    }
    const columns = parseInt(getComputedStyle(grid).getPropertyValue("--nd-columns"), 10) || 1;
    const limit = columns * 2;
    more.hidden = nodes.length <= limit;
    more.textContent = expanded ? "只看两行" : "展开全部（" + nodes.length + "）";
    more.setAttribute("aria-expanded", String(expanded));
    const count = expanded ? nodes.length : Math.min(limit, nodes.length);
    while (rendered > count) {
      grid.lastChild.remove();
      rendered--;
    }
    if (rendered === count) return;
    const batch = document.createDocumentFragment();
    for (; rendered < count; rendered++) batch.append(makeCard(nodes[rendered]));
    bindActions(batch);
    grid.append(batch);
  };
  toggle.onclick = () => { setCollapsed(!collapsed); sync(); };
  more.onclick = () => {
    expanded = !expanded;
    try { localStorage.setItem("daestudio_nodes_show_all", expanded ? "1" : "0"); } catch {}
    sync();
  };
  function makeCard(node) {
    const name = node.name || node.tag;
    const address = String(node.address || "");
    const endpoint = (address.includes(":") && !address.startsWith("[") ? "[" + address + "]" : address) + ":" + node.port;
    const check = E("input", {type: "checkbox", "data-nd-tog": node.id, "aria-label": "启用 " + name});
    check.checked = node.enabled !== false;
    const latency = E("span", {class: "nd-badge"});
    latency.innerHTML = probeBadge(node);
    const buttons = [["probe","测速"], ["edit","编辑"], ["copy","复制"], ["del","删除"]].map(([id,label]) =>
      E("button", {type:"button", class:"btn btn-sm " + (id === "del" ? "btn-danger-text" : "btn-subtle"), ["data-nd-" + id]:node.id}, [label]));
    return E("article", {class:"nd-card" + (check.checked ? "" : " row-disabled")}, [
      E("div", {class:"nd-line"}, [
        E("label", {class:"toggle"}, [check, E("span", {class:"toggle-slider"})]),
        E("strong", {class:"nd-name", title:name + " · " + node.tag}, [name]),
        E("span", {class:"tag tag-primary proto-" + String(node.protocol || "").toLowerCase().replace(/[^a-z0-9]/g, "")}, [(node.protocol || "").toUpperCase()]),
        latency
      ]),
      E("div", {class:"nd-line nd-meta"}, [
        E("span", {class:"tag nd-clip", title:node.subTag || "手动添加"}, [node.subTag || "手动添加"]),
        E("span", {class:"mono nd-address", title:endpoint}, [endpoint])
      ]),
      E("div", {class:"nd-actions"}, buttons)
    ]);
  }
  sync();
  observer?.disconnect();
  observer = new ResizeObserver((_, current) => {
    if (grid.isConnected) sync();
    else current.disconnect();
  });
  observer.observe(grid);
}
