import { dnsFallback } from "./dns.js";

export const REGION_OPTIONS = [
  { code: "HK", label: "香港", regex: "HK|Hong\\s*Kong|香港|港" },
  { code: "TW", label: "台湾", regex: "TW|Taiwan|台湾|台|新北|台北|彰化" },
  { code: "JP", label: "日本", regex: "JP|Japan|日本|东京|大阪|埼玉" },
  { code: "SG", label: "新加坡", regex: "SG|Singapore|新加坡|狮城" },
  { code: "US", label: "美国", regex: "US|United\\s*States|美国|美|硅谷|洛杉矶|西雅图|圣何塞" },
  { code: "KR", label: "韩国", regex: "KR|Korea|韩国|首尔|韩" },
  { code: "DE", label: "德国", regex: "DE|Germany|德国|法兰克福" },
  { code: "UK", label: "英国", regex: "UK|GB|Britain|英国|伦敦" },
];

export const ROUTING_FIELDS = [
  { value: "domain", label: "域名 (domain)" },
  { value: "dip", label: "目标 IP (dip)" },
  { value: "sip", label: "源 IP (sip)" },
  { value: "dport", label: "目标端口 (dport)" },
  { value: "sport", label: "源端口 (sport)" },
  { value: "l4proto", label: "协议 tcp/udp (l4proto)" },
  { value: "pname", label: "本机进程名 (pname)" },
  { value: "mac", label: "设备 MAC (mac)" },
];

export const ROUTING_PRESETS = [
  {
    id: "ai-suite",
    title: "AI 服务分流 (OpenAI / Claude / Gemini)",
    ensureGroup: {
      id: "grp-ai-auto",
      name: "ai_service",
      description: "AI 服务策略组（排除香港节点）",
      enabled: true,
      policy: "min_moving_avg",
      mode: "smart",
      filter: {
        subTags: [],
        regions: ["US", "JP", "SG", "TW"],
        includeKeywords: [],
        excludeKeywords: ["HK", "香港", "剩余流量"],
        includeRegex: "",
        excludeRegex: "",
        manualNodeTags: [],
      },
    },
    rules: [
      {
        name: "AI 大模型分流",
        category: "ai",
        enabled: true,
        conditions: [
          {
            negate: false,
            field: "domain",
            value: "geosite:openai, geosite:anthropic, geosite:google-gemini, suffix:claude.ai, suffix:cursor.sh",
          },
        ],
        outbound: "ai_service",
      },
    ],
  },
  {
    id: "media-unlock",
    title: "国际流媒体分流 (Netflix / YouTube / Disney+)",
    ensureGroup: {
      id: "grp-stream-auto",
      name: "streaming",
      description: "流媒体解锁策略组",
      enabled: true,
      policy: "min",
      mode: "smart",
      filter: {
        subTags: [],
        regions: ["HK", "TW", "JP", "SG"],
        includeKeywords: [],
        excludeKeywords: ["剩余流量", "到期"],
        includeRegex: "",
        excludeRegex: "",
        manualNodeTags: [],
      },
    },
    rules: [
      {
        name: "国际流媒体分流",
        category: "media",
        enabled: true,
        conditions: [
          {
            negate: false,
            field: "domain",
            value: "geosite:netflix, geosite:disney, geosite:youtube, geosite:spotify, geosite:bahamut",
          },
        ],
        outbound: "streaming",
      },
    ],
  },
  {
    id: "steam-direct",
    title: "Steam 下载国内直连",
    rules: [
      {
        name: "Steam 下载 CDN 直连",
        category: "direct",
        enabled: true,
        conditions: [{ negate: false, field: "domain", value: "geosite:steam@cn, suffix:steamcontent.com" }],
        outbound: "direct",
      },
    ],
  },
  {
    id: "block-quic",
    title: "阻断海外 UDP 443 (防 QUIC 限速)",
    rules: [
      {
        name: "阻断海外 QUIC",
        category: "block",
        enabled: true,
        conditions: [
          { negate: false, field: "l4proto", value: "udp" },
          { negate: false, field: "dport", value: "443" },
          { negate: true, field: "dip", value: "geoip:cn" },
        ],
        outbound: "block",
      },
    ],
  },
  {
    id: "tiktok",
    title: "TikTok 专用分流（自动建组，排除香港节点）",
    ensureGroup: {
      id: "grp-tiktok-auto",
      name: "tiktok",
      description: "TikTok 专用策略组（排除香港节点）",
      enabled: true,
      policy: "min_moving_avg",
      mode: "smart",
      filter: {
        subTags: [],
        regions: ["US", "JP", "SG", "TW"],
        includeKeywords: [],
        excludeKeywords: ["HK", "香港", "剩余流量", "到期"],
        includeRegex: "",
        excludeRegex: "",
        manualNodeTags: [],
      },
    },
    rules: [
      {
        name: "TikTok 专用分流",
        category: "custom",
        enabled: true,
        conditions: [
          { negate: false, field: "domain", value: "geosite:tiktok" }
        ],
        outbound: "tiktok"
      }
    ]
  },
  {
    id: "telegram",
    title: "Telegram 完整分流（域名与 IP）",
    rules: [
      {
        name: "Telegram 域名代理",
        category: "custom",
        enabled: true,
        conditions: [
          { negate: false, field: "domain", value: "geosite:telegram" }
        ],
        outbound: "proxy"
      },
      {
        name: "Telegram IP 代理",
        category: "custom",
        enabled: true,
        conditions: [
          { negate: false, field: "dip", value: "geoip:telegram" }
        ],
        outbound: "proxy"
      }
    ]
  },
  {
    id: "developer",
    title: "GitHub 与开发者服务代理",
    rules: [
      {
        name: "GitHub 与开发者服务代理",
        category: "custom",
        enabled: true,
        conditions: [
          { negate: false, field: "domain", value: "geosite:github, suffix:githubusercontent.com, suffix:docker.io, suffix:npmjs.org, suffix:pypi.org" }
        ],
        outbound: "proxy"
      }
    ]
  },
  {
    id: "social",
    title: "海外社交平台代理 (X / Discord / Reddit / Instagram)",
    rules: [
      {
        name: "海外社交平台代理",
        category: "custom",
        enabled: true,
        conditions: [
          { negate: false, field: "domain", value: "geosite:twitter, geosite:discord, geosite:reddit, geosite:instagram" }
        ],
        outbound: "proxy"
      }
    ]
  },
  {
    id: "apple-cn",
    title: "Apple / iCloud 国内 CDN 直连",
    rules: [
      {
        name: "Apple / iCloud 国内 CDN 直连",
        category: "direct",
        enabled: true,
        conditions: [
          { negate: false, field: "domain", value: "geosite:apple-cn, geosite:icloud@cn" }
        ],
        outbound: "direct"
      }
    ]
  },
  {
    id: "games-cn",
    title: "微软 / Xbox / 国内游戏直连",
    rules: [
      {
        name: "微软 / Xbox / 国内游戏直连",
        category: "direct",
        enabled: true,
        conditions: [
          { negate: false, field: "domain", value: "geosite:microsoft@cn, geosite:category-games@cn" }
        ],
        outbound: "direct"
      }
    ]
  },
  {
    id: "cloud-cn",
    title: "国内网盘与阿里系直连（阻断阿里 QUIC）",
    rules: [
      {
        name: "阻断阿里 QUIC",
        category: "block",
        enabled: true,
        conditions: [
          { negate: false, field: "l4proto", value: "udp" },
          { negate: false, field: "dport", value: "443" },
          { negate: false, field: "domain", value: "geosite:alibaba" }
        ],
        outbound: "block"
      },
      {
        name: "国内网盘与阿里系直连",
        category: "direct",
        enabled: true,
        conditions: [
          { negate: false, field: "domain", value: "geosite:alibaba, suffix:115.com, suffix:115cdn.com, suffix:115cdn.net, suffix:quark.cn, suffix:pan.baidu.com" }
        ],
        outbound: "direct"
      }
    ]
  },
  {
    id: "bt-pt",
    title: "BT / PT 下载直连（节省代理流量）",
    rules: [
      {
        name: "本机 BT / PT 下载进程直连",
        category: "direct",
        enabled: true,
        conditions: [
          { negate: false, field: "pname", value: "transmission-daemon, qbittorrent, qbittorrent-nox, aria2c" }
        ],
        outbound: "direct"
      },
      {
        name: "BT / PT 下载端口直连",
        category: "direct",
        enabled: true,
        conditions: [
          { negate: false, field: "dport", value: "6881-6889" }
        ],
        outbound: "direct"
      }
    ]
  },
];

// https://core.telegram.org/resources/cidr.txt — fallback for the standard v2fly database.
const telegramNetworks = [
  "91.108.56.0/22", "91.108.4.0/22", "91.108.8.0/22", "91.108.16.0/22",
  "91.108.12.0/22", "149.154.160.0/20", "91.105.192.0/23", "91.108.20.0/22",
  "185.76.151.0/24", "'2001:b28:f23d::/48'", "'2001:b28:f23f::/48'",
  "'2001:67c:4e8::/48'", "'2001:b28:f23c::/48'", "'2a0a:f280::/32'",
].join(", ");

export function isNetworkExemption(expr, outbound) {
  if (outbound === undefined) [expr, outbound] = expr.split("->");
  outbound = outbound?.split("#")[0].trim();
  if (outbound === "must_direct") return true;
  if (outbound !== "direct") return false;
  const compact = expr.replace(/\s+/g, "");
  return /^(?:pname\(|l4proto\(udp\)&&dport\(123\)|dip\(geoip:private[,)]|domain\(geosite:private[,)])/.test(compact);
}

export function afterNetworkExemptions(rules) {
  let pos = 0;
  rules.forEach((rule, i) => {
    if (rule.enabled !== false && isNetworkExemption(renderRuleExprText(rule), rule.outbound)) pos = i + 1;
  });
  return pos;
}

const quotedOrComment = /'(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*"|#.*/g;
function dslCode(line) {
  return line.replace(quotedOrComment, token => token.startsWith("#") ? "" : token).trim();
}

// Match the top-level routing block, ignoring DNS routing and quoted braces.
function routingSection(lines) {
  let depth = 0, start = 0;
  for (const [i, line] of lines.entries()) {
    const code = line.replace(quotedOrComment, "").trim();
    if (!depth && /^routing\s*\{$/.test(code)) {
      start = i + 1;
      break;
    }
    for (const brace of code.match(/[{}]/g) || []) depth += brace === "{" ? 1 : -1;
  }
  const rules = [];
  let fallbackIndex = -1;
  for (let i = start; i < lines.length; i++) {
    const line = dslCode(lines[i]);
    if (line === "}") break;
    if (/^fallback\s*:/.test(line)) {
      fallbackIndex = i;
      break;
    }
    // Retain empty lines to keep insertion offsets in the original source.
    rules.push(line);
  }
  return { start, rules, fallbackIndex };
}

export function insertRoutingPreset(preset, routing, groups, geo) {
  const group = preset.ensureGroup;
  const createGroup = group && !groups.some(g => g.name === group.name);
  const enabled = groups.filter(g => g.enabled === true && g.name?.trim()).map(g => g.name);
  if (createGroup) enabled.push(group.name);
  const valid = new Set(["direct", "must_direct", "block", ...enabled]);
  const rules = JSON.parse(JSON.stringify(preset.rules));
  const notes = new Set();
  const replacements = new Map();
  for (const rule of rules) {
    if (!valid.has(rule.outbound)) {
      if (!enabled.length) return { error: "请先启用一个代理策略组" };
      notes.add(`${rule.outbound} 不可用，已改用 ${enabled[0]}`);
      replacements.set(rule.outbound, enabled[0]);
      rule.outbound = enabled[0];
    }
    for (const condition of rule.conditions) {
      if (!geo?.hasTelegramIP && condition.value === "geoip:telegram") {
        condition.value = telegramNetworks;
        notes.add("已使用 Telegram 官方 IP 网段");
      }
      if (!geo?.hasAppleCN && condition.value.includes("geosite:apple-cn")) {
        condition.value = condition.value.replace("geosite:apple-cn", "geosite:apple@cn");
      }
    }
  }

  const dsl = routing.mode === "dsl";
  const lines = [];
  if (dsl) {
    const source = routing.rawDsl?.trim() ? routing.rawDsl : renderRoutingDSLFromRules(routing.rules, routing.fallback);
    lines.push(...source.split("\n"));
  }
  const normalize = line => line.trim().replace(/\s*([,()]|&&|->)\s*/g, "$1");
  const key = rule => normalize(renderRuleExprText(rule) + " -> " + rule.outbound);
  const section = dsl ? routingSection(lines) : null;
  const existing = new Set(dsl
    ? section.rules.map(normalize)
    : routing.rules.filter(r => r.enabled !== false).map(key));
  const additions = rules.filter(rule => !existing.has(key(rule)));
  const fallbackIndex = section?.fallbackIndex;
  const fallback = dsl ? lines[fallbackIndex]?.match(/:\s*([\w-]+)/)?.[1] : routing.fallback;
  const replacement = replacements.get(fallback);
  if (!additions.length && !createGroup && !replacement) return { message: "规则已存在，已跳过" };

  if (createGroup) {
    const copy = JSON.parse(JSON.stringify(group));
    if (groups.some(g => g.id === copy.id)) copy.id += "-" + Date.now();
    groups.push(copy);
  }
  if (replacement) {
    routing.fallback = replacement;
    if (dsl) lines[fallbackIndex] = lines[fallbackIndex].replace(/(:\s*)[\w-]+/, "$1" + replacement);
  }
  if (dsl) {
    let pos = section.start;
    section.rules.forEach((line, i) => {
      if (isNetworkExemption(line)) pos = section.start + i + 1;
    });
    const indent = lines[section.start]?.match(/^[ \t]*/)[0] || "";
    const block = additions.map(rule => indent + renderRuleExprText(rule) + " -> " + rule.outbound);
    lines.splice(pos, 0, ...block);
    routing.rawDsl = lines.join("\n");
  } else {
    // Keep the built-in network exceptions ahead of presets, and presets ahead of CN catch-alls.
    let pos = afterNetworkExemptions(routing.rules);
    for (const rule of additions) {
      const disabled = routing.rules.findIndex(r => r.enabled === false && key(r) === key(rule));
      if (disabled >= 0) {
        const [old] = routing.rules.splice(disabled, 1);
        if (disabled < pos) pos--;
        routing.rules.splice(pos++, 0, { ...old, enabled: true });
      } else {
        routing.rules.splice(pos, 0, { ...rule, id: `rt-${preset.id}-${Date.now()}-${pos}` });
        pos++;
      }
    }
  }
  return { changed: true, message: [`已添加「${preset.title}」`, ...notes].join("，") };
}

export function parseDurationSeconds(raw) {
  if (typeof raw !== "string") return 0;
  const text = raw.trim();
  const units = { h: 3600, m: 60, s: 1, ms: 0.001 };
  const part = /(\d+(?:\.\d+)?)(ms|h|m|s)/y;
  let seconds = 0;
  while (part.lastIndex < text.length) {
    const match = part.exec(text);
    if (!match) return 0;
    seconds += Number(match[1]) * units[match[2]];
  }
  return Number.isFinite(seconds) ? seconds : 0;
}

// Match the compiler's selectedNode: an explicit ID takes precedence over a
// legacy tag. Missing or ambiguous pins must not select the first candidate.
export function fixedNodeForGroup(group, pool, candidates = []) {
  if (group.policy !== "fixed") return null;
  if (!group.pinnedNodeId && !group.pinnedNodeTag) return candidates[group.fixedIndex || 0] ?? null;
  let selected = null;
  for (const n of pool) {
    if (n.enabled === false || (group.pinnedNodeId ? n.id !== group.pinnedNodeId : n.tag !== group.pinnedNodeTag)) continue;
    if (selected) return null;
    selected = n;
  }
  return selected;
}

export function estimateHealthCheckLoad(state, pool = []) {
  const globalInterval = state.global?.checkInterval || "300s";
  const groups = [];
  let totalChecks = 0;
  let minIntervalSec = 0;
  for (const [index, group] of (state.groups || []).entries()) {
    if (group.enabled === false) continue;
    const interval = group.checkInterval || globalInterval;
    const seconds = parseDurationSeconds(interval);
    if (seconds > 0 && (!minIntervalSec || seconds < minIntervalSec)) minIntervalSec = seconds;

    // Mirror selectedNode: an ID takes precedence over a legacy tag.
    const pinned = group.policy === "fixed" && (group.pinnedNodeId || group.pinnedNodeTag);
    const custom = group.mode === "raw" && group.rawFilterDsl?.trim();
    let count = null;
    if (pinned) {
      if (fixedNodeForGroup(group, pool)) count = 1;
    } else if (!custom) {
      count = matchNodesForGroup(group, pool).length;
    }
    totalChecks += count ?? 0;
    groups.push({ index, name: group.name, count, interval, seconds, fixed: Boolean(pinned && count === 1) });
  }
  const short = minIntervalSec > 0 && minIntervalSec < 120;
  let riskLevel = "low";
  if ((short && totalChecks >= 15) || (totalChecks >= 60 && minIntervalSec <= 300)) {
    riskLevel = "high";
  } else if (short || totalChecks >= 30 || groups.some(g => g.count >= 20)) {
    riskLevel = "medium";
  }
  return { groups, totalChecks, globalInterval, minIntervalSec, riskLevel };
}

// Evaluates candidate nodes matching a Group's pool (ignoring pinnedNodeTag so all selectable candidates show in Overview)
export function matchNodesForGroup(group, allNodes) {
  const enabledNodes = (allNodes || []).filter((n) => n.enabled !== false);
  if (!group) return [];
  if (group.mode === "raw" && group.rawFilterDsl?.trim()) {
    const lines = group.rawFilterDsl.split("\n").map(dslCode).filter(Boolean);
    if (lines.length !== 1) return enabledNodes;
    const expression = lines[0].replace(/^filter:\s*/, "");
    if (expression === "name(regex: '^$')") return [];
    // Only evaluate exact alias lists generated by renderGroupFilter. Leave
    // arbitrary dae filters to the core rather than partially matching them.
    const lists = [];
    for (const term of expression.split("&&")) {
      const match = term.trim().match(/^name\(\s*([\w-]+(?:\s*,\s*[\w-]+)*)\s*\)$/);
      if (!match) return enabledNodes;
      lists.push(new Set(match[1].split(",").map(alias => alias.trim())));
    }
    const aliases = computeNodeAliases(enabledNodes);
    return enabledNodes.filter((_, i) => lists.every(list => list.has(aliases[i])));
  }

  const f = group.filter || {};
  const manualSet = new Set(f.manualNodeTags || []);
  const subSet = new Set(f.subTags || []);
  const subIds = new Set(f.subIds || []);
  const regions = new Set((f.regions || []).map((r) => r.toUpperCase()));
  const incKws = (f.includeKeywords || []).filter(Boolean).map((k) => k.toLowerCase());
  const excKws = (f.excludeKeywords || []).filter(Boolean).map((k) => k.toLowerCase());

  let incRe = null;
  let excRe = null;
  try { if (f.includeRegex) incRe = new RegExp(f.includeRegex, "i"); } catch (_) {}
  try { if (f.excludeRegex) excRe = new RegExp(f.excludeRegex, "i"); } catch (_) {}

  const hasDynamic =
    subIds.size > 0 || subSet.size > 0 || regions.size > 0 || incKws.length > 0 || excKws.length > 0 || Boolean(incRe) || Boolean(excRe);

  return enabledNodes.filter((n) => {
    if (manualSet.has(n.tag)) return true;
    if (!hasDynamic && manualSet.size > 0) return false;
    if (subIds.size > 0 && !subIds.has(n.subId || "__manual")) return false;
    if (subSet.size > 0 && !subSet.has(n.subTag)) return false;
    if (regions.size > 0) {
      const nr = (n.region || "").toUpperCase();
      let ok = regions.has(nr);
      if (!ok) {
        for (const r of regions) {
          const opt = REGION_OPTIONS.find((o) => o.code === r);
          if (opt && new RegExp(opt.regex, "i").test(n.name)) { ok = true; break; }
        }
      }
      if (!ok) return false;
    }
    const low = (n.name || "").toLowerCase();
    for (const kw of incKws) if (!low.includes(kw)) return false;
    for (const kw of excKws) if (low.includes(kw)) return false;
    if (incRe && !incRe.test(n.name)) return false;
    if (excRe && excRe.test(n.name)) return false;
    return true;
  });
}

function computeNodeAliases(nodes = []) {
  const used = new Set();
  return nodes.map((node) => {
    const raw = String(node.tag || "").trim();
    let base = Array.from(raw)
      .map((ch, i) =>
        /[A-Za-z_]/.test(ch) || (i > 0 && /[0-9-]/.test(ch))
          ? ch
          : i === 0 && /[0-9]/.test(ch)
          ? "n_" + ch
          : "_"
      )
      .join("");
    if (!base) base = "node";
    let alias = base;
    for (let n = 2; used.has(alias); n++) {
      alias = `${base}_${n}`;
    }
    used.add(alias);
    return alias;
  });
}

export function buildGroupFilterPreview(group, activeNodes = [], subs = []) {
  if (!group) return "";
  const aliases = computeNodeAliases(activeNodes);
  if (group.policy === "fixed" && (group.pinnedNodeId || group.pinnedNodeTag)) {
    const selected = fixedNodeForGroup(group, activeNodes);
    return selected ? `filter: name(${aliases[activeNodes.indexOf(selected)]})` : "filter: name(regex: '^$')";
  }
  if (group.mode === "raw" && group.rawFilterDsl?.trim()) return group.rawFilterDsl;
  const selected = new Set(matchNodesForGroup(group, activeNodes));
  const names = activeNodes.flatMap((n,i)=>selected.has(n)?[aliases[i]]:[]);
  if (!names.length) return "filter: name(regex: '^$')";
  if (names.length === activeNodes.length) return "# 匹配全部启用节点";
  let clause="name("+names.join(", ")+")";
  if (group.filter?.subIds?.length) {
    const sourceNodes=new Set(matchNodesForGroup({filter:{subIds:group.filter.subIds,manualNodeTags:group.filter.manualNodeTags}},activeNodes));
    if(sourceNodes.size>names.length && sourceNodes.size<activeNodes.length) {
      const sources=activeNodes.flatMap((n,i)=>sourceNodes.has(n)?[aliases[i]]:[]);
      const others=new Set(matchNodesForGroup({...group,filter:{...group.filter,subIds:[]}},activeNodes));
      clause="name("+sources.join(", ")+") && name("+activeNodes.flatMap((n,i)=>others.has(n)?[aliases[i]]:[]).join(", ")+")";
    }
  }
  return "filter: "+clause;

}

export function renderRuleExprText(rule) {
  if (rule.rawExpr && (!rule.conditions || rule.conditions.length === 0)) {
    return rule.rawExpr;
  }
  return (rule.conditions || [])
    .filter((c) => c.field && c.value)
    .map((c) => `${c.negate ? "!" : ""}${c.field}(${c.value})`)
    .join(" && ");
}

export function renderRoutingDSLFromRules(rules, fallback) {
  const lines = [];
  for (const r of rules || []) {
    const expr = renderRuleExprText(r);
    if (!expr) continue;
    if (r.name) lines.push(`# ${r.name}`);
    lines.push(r.enabled !== false ? `${expr} -> ${r.outbound || "direct"}` : `# [Disabled] ${expr} -> ${r.outbound || "direct"}`);
  }
  lines.push("");
  lines.push(`fallback: ${fallback || "direct"}`);
  return lines.join("\n");
}

export function countRoutingRules(routing) {
  if (!routing) return 0;
  if (routing.mode === "dsl" && routing.rawDsl?.trim()) {
    let count = 0;
    for (const line of routing.rawDsl.split("\n")) {
      const trimmed = line.trim();
      if (!trimmed) continue;
      if (trimmed.startsWith("#") && !/^#\s*\[Disabled\]/i.test(trimmed)) continue;
      if (/^(#\s*\[Disabled\]\s*)?(.+?)\s*->\s*([A-Za-z0-9_-]+)\s*(?:#.*)?$/.test(trimmed)) {
        count++;
      }
    }
    return count;
  }
  return (routing.rules || []).length;
}

export function renderDNSDSLFromVisual(dns) {
  if (!dns) return "";
  const escSq = (s) => String(s || "").replace(/'/g, "\\'");
  const lines = [];
  if (dns.bind?.trim()) {
    lines.push(`bind: '${escSq(dns.bind.trim())}'`);
  }
  if (dns.ipVersionPrefer === 4 || dns.ipVersionPrefer === 6) {
    lines.push(`ipversion_prefer: ${dns.ipVersionPrefer}`);
  }
  if (lines.length > 0) lines.push("");

  const upstreams = dns.upstreams || [];
  lines.push("upstream {");
  for (const u of upstreams) {
    if (!u.tag?.trim() || !u.url?.trim()) continue;
    if (u.note?.trim()) lines.push(`  # ${u.note.trim()}`);
    lines.push(`  ${u.tag.trim()}: '${escSq(u.url.trim())}'`);
  }
  lines.push("}");
  lines.push("");
  lines.push("routing {");
  lines.push("  request {");
  for (const r of dns.requestRules || []) {
    if (!r.expr?.trim() || !r.target?.trim()) continue;
    if (r.comment?.trim()) lines.push(`    # ${r.comment.trim()}`);
    lines.push(
      r.enabled !== false
        ? `    ${r.expr.trim()} -> ${r.target.trim()}`
        : `    # [Disabled] ${r.expr.trim()} -> ${r.target.trim()}`
    );
  }
  const reqFb = dnsFallback(dns);
  lines.push(`    fallback: ${reqFb}`);
  lines.push("  }");

  const respRules = dns.responseRules || [];
  const respFb = dns.responseFallback?.trim() || "accept";
  if (respRules.length > 0 || respFb !== "accept") {
    lines.push("  response {");
    for (const r of respRules) {
      if (!r.expr?.trim() || !r.target?.trim()) continue;
      if (r.comment?.trim()) lines.push(`    # ${r.comment.trim()}`);
      lines.push(
        r.enabled !== false
          ? `    ${r.expr.trim()} -> ${r.target.trim()}`
          : `    # [Disabled] ${r.expr.trim()} -> ${r.target.trim()}`
      );
    }
    lines.push(`    fallback: ${respFb}`);
    lines.push("  }");
  }
  lines.push("}");
  return lines.join("\n");
}

export function defaultSubscriptionTag(subscriptions, saved = []) {
  const used = new Set([...subscriptions, ...saved].map(item => item.tag));
  let tag = "sub_main";
  for (let i = 2; used.has(tag); i++) tag = "sub_" + i;
  return tag;
}

export function subscriptionTagError(tag, id, subscriptions) {
  if (!/^[A-Za-z0-9_]+$/.test(tag)) return "订阅标识仅支持英文、数字与下划线";
  const dup = subscriptions.find(item => item.id !== id && item.tag === tag);
  return dup ? `订阅标识「${tag}」已被「${dup.name || dup.tag}」占用，请修改内部标识 Tag` : "";
}
