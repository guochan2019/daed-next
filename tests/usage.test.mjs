import { test } from "node:test";
import assert from "node:assert/strict";
import { RuntimeHistory } from "../web/js/analysis.js";
import { breakdown, compareDay } from "../web/js/usage.js";

test("count upload and download once per outlet, with direct split only when attached", () => {
  const core = {
    directStatus: "active",
    outbounds: [
      { name: "gaming", upload: 5, download: 5, failures: 17 },
      { name: "direct", upload: 10, download: 37, failures: 0 },
      { name: "proxy", upload: 6, download: 37, failures: 2 },
    ],
  };
  const { total, directShare, rows } = breakdown(core);
  assert.equal(total, 100);
  assert.equal(directShare, 47);
  assert.deepEqual(
    rows.map((r) => [r.name, r.value, r.offset]),
    [
      ["direct", 47, 0],
      ["proxy", 43, 47],
      ["gaming", 10, 90],
    ],
  );
  assert.equal(rows.at(-1).failures, 17);
  for (const status of ["disabled", "partial", "unavailable"]) {
    assert.equal(breakdown({ ...core, directStatus: status }).directShare, null);
  }
  assert.equal(
    breakdown({ ...core, outbounds: [{ name: "direct", upload: 0, download: 0 }] }).directShare,
    null,
  );
});

test("yesterday comparison distinguishes missing history from a measured zero", () => {
  const day = { known: true, upload: 50, download: 50, yesterdayAtTime: 80 };
  assert.equal(compareDay(day), "+25.0%");
  assert.equal(compareDay({ ...day, yesterdayAtTime: 200 }), "−50.0%");
  assert.equal(compareDay({ ...day, yesterdayAtTime: 0 }), "+100 B");
  assert.equal(compareDay({ ...day, yesterdayAtTime: 100 }), "持平");
  assert.equal(compareDay({ ...day, yesterdayAtTime: null }), "—");
  assert.equal(compareDay({ ...day, partial: true }), "—");
  assert.equal(compareDay({ ...day, known: false }), "—");
});

test("chart history caps storage, wraps in time order and replaces rapid updates", () => {
  const history = new RuntimeHistory();
  const start = Date.UTC(2026, 11, 31);
  for (let i = 0; i < 4096; i++) history.push({ downloadBps: i }, start + i * 1000);
  const end = start + 4095 * 1000;
  assert.equal(history.count, 1500);
  assert.equal(history.data.byteLength, 1500 * 5 * 8);
  assert.equal(history.lengthSince(end - 60000), 61);
  assert.equal(history.data[history.offset(1499)], end - 1499 * 1000);
  history.push({ downloadBps: 1 }, end + 500);
  assert.equal(history.count, 1500);
  assert.equal(history.plot(1, end - 10000, end + 500, 11).peak, 4094);
  history.push({}, end + 3601000);
  assert.equal(history.count, 1);
});

test("bounded waveform keeps spikes and blank gaps without fabricating samples", () => {
  const history = new RuntimeHistory();
  const start = Date.UTC(2026, 11, 31);
  for (let i = 0; i < 1440; i++) {
    history.push({ downloadBps: i === 552 ? 10000 : i % 20, uploadBps: -1 }, start + i * 2500);
  }
  const end = start + 3600000;
  const plot = history.plot(1, start, end, history.count);
  assert.equal(plot.peak, 10000);
  assert.match(plot.line, /,7\.00/);
  assert.ok(plot.line.split("L").length <= 337);
  assert.equal(history.plot(2, start, end, history.count).line, "");
  history.push({ downloadBps: 0 }, end + 12000);
  const gap = history.plot(1, end - 60000, end + 12000, history.lengthSince(end - 60000));
  assert.equal(gap.peak, 19);
  assert.equal(gap.area.split("Z").length, 3);
  assert.doesNotMatch(gap.line, /NaN|undefined/);
});
