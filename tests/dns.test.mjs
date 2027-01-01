import test from "node:test";
import assert from "node:assert/strict";
import { dnsExpressionError, dnsFallback, dnsFormError, nextUpstreamTag, removeUpstream } from "../web/js/dns.js";
import { renderDNSDSLFromVisual } from "../web/js/presets.js";

const upstreams = ["up", "up2", "dns_4"].map(tag => ({ tag, url: "udp://192.0.2.1:53" }));

test("new upstream tags cannot collide after deleting a different row", () => {
  assert.equal(nextUpstreamTag(upstreams), "dns_5");
  assert.match(dnsFormError({ upstreams: [...upstreams, upstreams[0]] }), /重复/);
  assert.match(dnsFormError({ upstreams: [{ tag: "up", url: " " }] }), /地址/);
  assert.equal(dnsFormError({ mode: "dsl", upstreams: [{ tag: "unused" }] }), "");
});

test("the DNS form and DSL follow the same implicit fallback as the compiler", () => {
  assert.equal(dnsFallback({ upstreams }), "dns_4");
  assert.match(renderDNSDSLFromVisual({ upstreams }), /fallback: dns_4/);
  assert.match(renderDNSDSLFromVisual({ upstreams: [] }), /fallback: asis/);
  assert.equal(dnsFallback({ upstreams, requestFallback: "reject" }), "reject");
  assert.equal(removeUpstream({ upstreams }, 2, "up").next.requestFallback, "up");
});

test("removal migrates rule targets, both fallbacks and exact upstream arguments without changing the draft", () => {
  const dns = {
    upstreams, requestFallback: "up", responseFallback: "up",
    requestRules: [{ target: "up", expr: "qname(up)" }],
    responseRules: [
      { target: "up", enabled: false, expr: "upstream(up) && !upstream('up', up2, up)" },
      { target: "up2", expr: "qname('upstream(up)') && upstream(up2)" },
    ],
  };
  const before = structuredClone(dns);
  const { next, affected } = removeUpstream(dns, 0, "dns_4");
  assert.deepEqual(dns, before);
  assert.equal(affected, 4);
  assert.equal(next.requestFallback, "dns_4");
  assert.equal(next.responseFallback, "dns_4");
  assert.equal(next.requestRules[0].target, "dns_4");
  assert.equal(next.responseRules[0].target, "dns_4");
  assert.equal(next.responseRules[0].expr, "upstream(dns_4) && !upstream('dns_4', up2, dns_4)");
  assert.equal(next.responseRules[0].enabled, false);
  assert.deepEqual(next.responseRules[1], before.responseRules[1]);
  assert.throws(() => removeUpstream(dns, 0, "up"), /替代上游/);
});

test("the rule form checks unquoted actions, parentheses and upstream references", () => {
  for (const expr of ["", "qname(example", "qname()", "qname('unclosed)", "abc()", "upstream(up) -> reject", "qname(example)\nfallback: up"]) {
    assert.ok(dnsExpressionError(expr, upstreams), expr);
  }
  assert.match(dnsExpressionError("upstream(up, missing)", upstreams), /missing/);
  assert.equal(dnsExpressionError("upstream('up', up2) && !qname('upstream(missing)')", upstreams), "");
  assert.equal(dnsExpressionError("qname(regex: 'a#b')", upstreams), "");
});
