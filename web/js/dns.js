// An omitted fallback follows the compiler: last upstream, or asis with none.
export function dnsFallback(dns) {
  return dns.requestFallback?.trim() || dns.upstreams?.at(-1)?.tag || "asis";
}

export function nextUpstreamTag(upstreams) {
  const taken = new Set(upstreams.map(up => up.tag));
  let n = upstreams.length + 1;
  while (taken.has("dns_" + n)) n++;
  return "dns_" + n;
}

export function dnsFormError(dns) {
  if (dns.mode === "dsl") return "";
  const tags = new Set();
  for (const up of dns.upstreams || []) {
    const tag = up.tag?.trim();
    if (!tag || !up.url?.trim()) return `请补全 DNS 上游「${tag || "未命名"}」的标识和地址`;
    if (tags.has(tag)) return `DNS 上游标识「${tag}」重复，请删除多余项或在源码中修改`;
    tags.add(tag);
  }
  return "";
}

// Skip quoted literals and only consider complete upstream() parameters.
const upstreamCalls = /'(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*"|\bupstream\s*\(([^()]*)\)/g;

// Plan a removal without modifying the draft. Count affected rules once, even
// when the same upstream occurs in both the condition and the destination.
export function removeUpstream(dns, index, replacement) {
  const tag = dns.upstreams[index].tag;
  const upstreams = dns.upstreams.filter((_, i) => i !== index);
  const next = { ...dns, upstreams };
  let affected = 0;
  if (upstreams.some(up => up.tag === tag)) return { next, affected };
  if (!upstreams.some(up => up.tag === replacement)) throw new Error("请选择有效的替代上游");
  if (dnsFallback(dns) === tag) {
    next.requestFallback = replacement;
    affected++;
  }
  if (dns.responseFallback?.trim() === tag) {
    next.responseFallback = replacement;
    affected++;
  }
  function migrate(rule) {
    const target = rule.target?.trim() === tag ? replacement : rule.target;
    const expr = rule.expr?.replace(upstreamCalls,
      (call, args) => {
        if (args === undefined) return call;
        const updated = args.split(",").map(arg => {
          const value = arg.trim();
          if (![tag, "'" + tag + "'", '"' + tag + '"'].includes(value)) return arg;
          return arg.replace(tag, () => replacement);
        }).join(",");
        return call.slice(0, call.indexOf("(") + 1) + updated + ")";
      });
    if (target === rule.target && expr === rule.expr) return rule;
    affected++;
    return { ...rule, expr, target };
  }
  next.requestRules = (dns.requestRules || []).map(migrate);
  next.responseRules = (dns.responseRules || []).map(migrate);
  return { next, affected };
}

// Check common form mistakes. The core remains the authority for DSL syntax.
export function dnsExpressionError(expr, upstreams) {
  if (!expr.trim()) return "请填写匹配表达式";
  const bare = expr.replace(/'(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*"/g, "value");
  if (/['"]/.test(bare)) return "请补全条件中的引号";
  if (/->|[#{};\r\n]/.test(bare)) return "这里只填写条件，请在下方选择目标";
  let depth = 0;
  for (const c of bare) {
    if (c === "(") depth++;
    if (c === ")") depth--;
    if (depth < 0) break;
  }
  if (depth || !bare.includes("(") || /\(\s*\)/.test(bare)) return "请检查匹配条件及括号";
  const tags = new Set(upstreams.map(up => up.tag));
  for (const [, args] of expr.matchAll(upstreamCalls)) {
    if (args === undefined) continue;
    for (const part of args.split(",")) {
      const name = part.trim().replace(/^(['"])(.*)\1$/, "$2");
      if (!tags.has(name)) return `找不到 DNS 上游「${name}」`;
    }
  }
  return "";
}
