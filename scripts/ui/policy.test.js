// Run with node --test scripts/ui/policy.test.js
"use strict";

const { test } = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const script = fs.readFileSync(path.join(__dirname, "../../cmd/server/ui/policy.js"), "utf8");

function deferred() {
  let resolve, reject;
  const promise = new Promise((ok, fail) => { resolve = ok; reject = fail; });
  return { promise, resolve, reject };
}

class Element {
  constructor(tag = "div") {
    this.tagName = tag.toUpperCase(); this.id = ""; this.value = ""; this.textContent = "";
    this.hidden = false; this.disabled = false; this.className = ""; this.children = [];
    this.listeners = {}; this.attributes = {}; this.parent = null; this.open = false; this.tabIndex = 0;
    this.classList = { toggle() {} };
  }
  appendChild(child) { child.parent = this; this.children.push(child); return child; }
  replaceChildren(...children) { this.children = []; children.forEach((child) => this.appendChild(child)); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter((child) => child !== this); }
  setAttribute(key, value) { this.attributes[key] = String(value); }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  dispatch(type, extra = {}) {
    const event = { type, currentTarget: this, target: this, preventDefault() {}, ...extra };
    for (const handler of this.listeners[type] || []) handler(event);
  }
  showModal() { this.open = true; }
  close() { this.open = false; this.dispatch("close"); }
  focus() {}
}

async function setup(options = {}) {
  const els = new Map();
  const $ = (id) => {
    if (!els.has(id)) { const el = new Element(); el.id = id; els.set(id, el); }
    return els.get(id);
  };
  $("sourcesView").hidden = false;
  $("policyView").hidden = true;
  $("policyRuleDialog").open = false;
  $("policyPreviewDialog").open = false;
  const template = {
    enabled: true,
    data_sources: {
      "source-a": { admin_override: true, rules: [
        { user_id: "alice", tenant_id: "team-a",
          read: [{ schema: "public", table: "orders", columns: ["order_id", "status"] }],
          metadata: [{ schema: "public", table: "orders", columns: ["order_id"] }] },
        { tenant_id: "team-a", read: [{ schema: "public", table: "archive", columns: [] }] },
      ] },
      "source-b": { rules: [{ user_id: "bob", read: [{ table: "customers", columns: null }] }] },
    },
  };
  let policy = structuredClone(options.policy || template);
  let revision = 4, fresh = options.fresh !== false;
  let validateRevision = null, failPublish = 0, policyGate = null, validateGate = null, publishGate = null;
  let historyGate = null;
  const calls = [];
  const reply = (body, status = 200) => ({ ok: status >= 200 && status < 300, status, json: async () => body });
  const fetch = async (url, req = {}) => {
    calls.push({ url, method: req.method || "GET", body: req.body ? JSON.parse(req.body) : null, token: req.headers.Authorization });
    if (options.gaps && url === "/api/v1/audit/gaps") return options.gaps(req, reply);
    if (options.access && url.startsWith("/api/v1/access-requests")) {
      return options.access(url, req, reply);
    }
    if (url === "/internal/table-policy") {
      const body = { status: { revision: String(revision), fresh }, policy: structuredClone(policy), rowFilterSources: options.rowSources, accessApprovals: options.approvals, effectivePreview: Boolean(options.effective) };
      if (policyGate) await policyGate;
      return options.denied ? reply({ code: "FORBIDDEN" }, 403) : reply(body);
    }
    if (url.startsWith("/api/v1/datasources")) return reply({ success: true, data: { total: 2, dataSources: [
      { id: "source-a", name: "订单库", type: "mysql" }, { id: "source-b", name: "客户库", type: "trino" },
    ] } });
    if (url.startsWith("/internal/table-policy/publications")) {
      if (historyGate) return reply(await historyGate);
      return reply({ publications: [{ revision: 4, publishedBy: "admin", outcome: "activated", createdAt: "2026-12-22T08:00:00Z" }] });
    }
    if (url === "/internal/table-policy/effective" && options.effective) return reply(await options.effective());
    if (url === "/internal/table-policy/validate") {
      if (validateGate) await validateGate;
      return reply({ valid: true, expectedRevision: String(validateRevision || revision) });
    }
    if (url === "/internal/table-policy/publish") {
      if (publishGate) await publishGate;
      if (failPublish) return reply({ code: "TABLE_POLICY_REVISION_CONFLICT" }, failPublish);
      const body = JSON.parse(req.body);
      if (body.expectedRevision !== revision) return reply({ code: "TABLE_POLICY_REVISION_CONFLICT" }, 409);
      policy = structuredClone(body.policy); revision++;
      return reply({ outcome: "activated", auditRecorded: true, revision: String(revision) });
    }
    throw new Error("Unexpected " + url);
  };
  const listeners = {};
  const window = { confirm: options.confirm || (() => true), addEventListener(type, fn) { listeners[type] = fn; } };
  const document = { getElementById: $, createElement: (tag) => new Element(tag) };
  const context = { document, window, fetch, console, Intl, AbortSignal, Map, JSON, Number, Object, String, Array, Set, Error };
  vm.createContext(context);
  if (options.access) {
    context.setTimeout = () => 0;
    context.clearTimeout = () => {};
    if (options.downloads) {
      const downloads = options.downloads;
      context.Date = class extends Date {
        static now() { return Date.parse("2026-12-28T23:59:59.678Z"); }
      };
      document.body = new Element("body");
      document.createElement = (tag) => {
        const element = new Element(tag);
        if (tag === "a") element.click = () => downloads.files.push([element.href, element.download]);
        return element;
      };
      context.URL = {
        createObjectURL(blob) { downloads.created.push(blob); return "blob:fixture"; },
        revokeObjectURL(url) { downloads.revoked.push(url); },
      };
      context.setTimeout = (fn, ms) => { if (!ms) fn(); };
    }
    vm.runInContext(fs.readFileSync(path.join(__dirname, "../../cmd/server/ui/access.js"), "utf8"), context);
  }
  vm.runInContext(script, context);
  const flush = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); };
  const click = async (id) => { $(id).dispatch("click"); await flush(); };
  const input = async (id, value) => { $(id).value = value; $(id).dispatch("input"); await flush(); };
  const load = async () => { await input("bearerToken", "admin-token"); await click("policyTab"); };
  function scope(kind) {
    const node = $(kind === "read" ? "policyReadScopes" : "policyMetadataScopes").children.at(-1);
    const grid = node.children[0].children;
    const mode = node.children[1].children[0].children[1];
    const columns = node.children[1].children[1].children[1];
    return { catalog: grid[0].children[1], schema: grid[1].children[1], table: grid[2].children[1], mode, columns };
  }
  async function addRule(sourceID = "source-a") {
    await click("policyAdd"); $("policySourceID").value = sourceID; $("policyUserID").value = "carol";
    await click("policyAddRead"); const s = scope("read");
    s.schema.value = "public"; s.table.value = "orders"; s.columns.value = "order_id\nstatus";
    $("policyRuleForm").dispatch("submit"); await flush();
  }
  return { $, calls, click, input, load, addRule, scope, flush, template,
    policy: () => structuredClone(policy), revision: () => revision,
    showSource: (id) => listeners["data-fabric:source-policy"]({ detail: { id } }),
    setValidateRevision: (value) => { validateRevision = value; },
    setRevision: (value) => { revision = value; },
    setFresh: (value) => { fresh = value; },
    setFailPublish: (value) => { failPublish = value; },
    setPolicyGate: (value) => { policyGate = value; },
    setHistoryGate: (value) => { historyGate = value; },
    setValidateGate: (value) => { validateGate = value; },
    setPublishGate: (value) => { publishGate = value; },
  };
}

test("loads only after an admin token and preserves independent read and metadata scopes", async () => {
  const a = await setup();
  await a.click("policyTab");
  assert.equal(a.calls.length, 0);
  assert.equal(a.$("policyAdd").disabled, true);
  await a.load();
  assert.equal(a.$("policyRevision").textContent, "当前版本 4");
  assert.equal(a.$("policyRows").children.length, 3);
  assert.equal(a.$("policyAdd").disabled, false);
  const first = a.$("policyRows").children[0];
  assert.match(first.children[2].children[0].textContent, /order_id、status/);
  assert.match(first.children[3].children[0].textContent, /order_id/);
  assert.equal(a.$("policyHistoryRows").children.length, 1);
  assert.ok(a.calls.every((r) => r.token === "Bearer admin-token"));
});

const auditGap = { transport: "rest", failedWrites: 3, firstFailureAt: "2026-12-28T12:01:02.678Z",
  lastFailureAt: "2026-12-28T12:01:03Z", recoveredAt: null };
const gapPage = (gaps = [auditGap], truncated = false) => ({ data: { gaps, truncated, retentionDays: 30 } });
function toggleGaps(a, open = true) {
  a.$("auditGaps").open = open;
  a.$("auditGaps").dispatch("toggle");
}

test("audit gap reads require an explicit click, do not depend on policy loading, and do not cache", async () => {
  const requests = [];
  const a = await setup({ denied: true, gaps: (req, reply) => { requests.push(req); return reply(gapPage([])); } });
  await a.click("policyTab");
  toggleGaps(a);
  await a.click("auditGapsReload");
  assert.match(a.$("auditGapsMessage").textContent, /全局管理员令牌/);
  await a.load();
  assert.equal(a.$("auditGaps").open, false);
  toggleGaps(a);
  await a.flush();
  assert.equal(requests.length, 0);
  await a.click("auditGapsReload");
  assert.equal(requests.length, 1);
  assert.equal(requests[0].method, "GET");
  assert.equal(requests[0].cache, "no-store");
  assert.equal(requests[0].headers.Authorization, "Bearer admin-token");
  assert.equal(requests[0].body, undefined);
  assert.match(a.$("auditGapsMessage").textContent, /当前范围内未发现/);
  assert.match(a.$("auditGapsScope").textContent, /30 天/);
  assert.equal(a.$("auditGapsWrap").hidden, true);
  assert.equal(a.$("auditGapsReload").textContent, "刷新缺口");
  await a.click("policyReload");
  assert.equal(requests.length, 1);
});

test("audit gaps distinguish write counts, UTC timestamps, missing recovery and truncated results", async () => {
  const gaps = Array.from({ length: 50 }, (_, i) => i === 0 ? auditGap : { ...auditGap,
    transport: ["other", "mcp-http", "mcp-stdio"][i % 3], recoveredAt: "2026-12-28T20:03:09+08:00", detail: "UNSAFE" });
  const a = await setup({ gaps: (_, reply) => reply(gapPage(gaps, true)) });
  await a.load();
  toggleGaps(a);
  await a.click("auditGapsReload");
  assert.equal(a.$("auditGapsWrap").hidden, false);
  const rows = a.$("auditGapsRows").children;
  assert.equal(rows.length, 50);
  assert.deepEqual(rows[0].children.slice(0, 4).map((cell) => cell.textContent),
    ["REST", "3", "2026-12-28 12:01:02", "2026-12-28 12:01:03"]);
  assert.equal(rows[0].children[4].children[0].textContent, "尚未观测到恢复");
  assert.deepEqual(rows.slice(1, 4).map((row) => row.children[0].textContent), ["MCP HTTP", "MCP stdio", "其他"]);
  assert.equal(rows[1].children[4].textContent, "2026-12-28 12:03:09");
  assert.match(a.$("auditGapsMessage").textContent, /仅显示最近 50 条/);
  assert.match(a.$("auditGapsScope").textContent, /UTC/);
});

test("audit gaps clear prior results on an error and never echo arbitrary server text", async () => {
  const cases = [
    [401, /令牌无效/], [403, /仅全局管理员/], [404, /未开放/], [503, /暂不可用/], [500, /暂时无法/],
    [200, /暂时无法/, gapPage([auditGap, { ...auditGap, transport: "UNSAFE" }])],
    [200, /暂时无法/, gapPage([{ ...auditGap, lastFailureAt: "UNSAFE" }])],
    [200, /暂时无法/, gapPage([{ ...auditGap, failedWrites: "UNSAFE" }])],
    [200, /暂时无法/, gapPage(Array(51).fill(auditGap))],
  ];
  let next;
  const a = await setup({ gaps: (_, reply) => next ? reply(next[2] || { error: { message: "UNSAFE" } }, next[0]) : reply(gapPage()) });
  await a.load();
  toggleGaps(a);
  for (const check of cases) {
    next = null;
    await a.click("auditGapsReload");
    assert.equal(a.$("auditGapsRows").children.length, 1);
    next = check;
    await a.click("auditGapsReload");
    assert.equal(a.$("auditGapsRows").children.length, 0);
    assert.equal(a.$("auditGapsWrap").hidden, true);
    assert.equal(a.$("auditGapsReload").disabled, false);
    assert.match(a.$("auditGapsMessage").textContent, check[1]);
    assert.doesNotMatch(a.$("auditGapsMessage").textContent + a.$("auditGapsScope").textContent, /UNSAFE|admin-token/);
  }
});

test("an older gap request cannot overwrite a new session, close, or sign-out", async () => {
  const gates = [deferred(), deferred(), deferred()];
  let count = 0;
  const a = await setup({ gaps: async (_, reply) => reply(await gates[count++].promise) });
  await a.load();
  toggleGaps(a);
  await a.click("auditGapsReload");
  await a.click("auditGapsReload");
  assert.equal(count, 1);
  await a.input("bearerToken", "next-user");
  assert.equal(a.$("auditGaps").open, false);
  assert.equal(a.$("auditGapsRows").children.length, 0);
  toggleGaps(a);
  await a.click("auditGapsReload");
  gates[0].resolve(gapPage());
  await a.flush();
  assert.equal(a.$("auditGapsReload").disabled, true);
  assert.equal(a.$("auditGapsRows").children.length, 0);
  gates[1].resolve(gapPage([{ ...auditGap, failedWrites: 6 }]));
  await a.flush();
  assert.equal(a.$("auditGapsRows").children[0].children[1].textContent, "6");
  toggleGaps(a, false);
  assert.equal(a.$("auditGapsRows").children.length, 0);
  toggleGaps(a);
  await a.click("auditGapsReload");
  await a.click("clearToken");
  gates[2].resolve(gapPage());
  await a.flush();
  assert.equal(a.$("auditGaps").open, false);
  assert.equal(a.$("auditGapsRows").children.length, 0);
  assert.equal(a.$("auditGapsMessage").hidden, true);
  assert.equal(a.$("auditGapsReload").textContent, "查看缺口");
});

test("keeps edits in draft, validates complete policy, and publishes the expected version once", async () => {
  const a = await setup(); await a.load(); await a.addRule();
  assert.equal(a.$("policyDraft").hidden, false);
  assert.equal(a.policy().data_sources["source-a"].rules.length, 2);
  assert.equal(a.calls.filter((r) => r.method === "POST").length, 0);
  await a.click("policyValidate");
  assert.equal(a.$("policyPreviewDialog").open, true);
  const preflight = a.calls.find((r) => r.url.endsWith("/validate")).body.policy;
  assert.equal(preflight.data_sources["source-a"].admin_override, true);
  assert.deepEqual(preflight.data_sources["source-b"], a.template.data_sources["source-b"]);
  assert.deepEqual(preflight.data_sources["source-a"].rules[1].read[0].columns, []);
  assert.deepEqual(preflight.data_sources["source-a"].rules[2].read[0].columns, ["order_id", "status"]);
  assert.equal(preflight.data_sources["source-a"].rules[2].metadata, undefined);
  await a.click("policyPublish");
  const posts = a.calls.filter((r) => r.url.endsWith("/publish"));
  assert.equal(posts.length, 1);
  assert.equal(posts[0].body.expectedRevision, 4);
  assert.deepEqual(posts[0].body.policy, preflight);
  assert.equal(a.revision(), 5);
  assert.equal(a.$("policyDraft").hidden, true);
  assert.equal(a.$("policyRevision").textContent, "当前版本 5");
});

test("requires explicit fields instead of silently granting every column", async () => {
  const a = await setup(); await a.load();
  await a.click("policyAdd"); a.$("policySourceID").value = "source-a"; a.$("policyTenantID").value = "team-a";
  await a.click("policyAddRead"); const s = a.scope("read"); s.table.value = "orders";
  a.$("policyRuleForm").dispatch("submit"); await a.flush();
  assert.match(a.$("policyRuleError").textContent, /指定字段/);
  assert.equal(a.$("policyRuleDialog").open, true);
  assert.equal(a.calls.filter((r) => r.method === "POST").length, 0);
  s.mode.value = "none"; a.$("policyRuleForm").dispatch("submit"); await a.flush();
  await a.click("policyValidate");
  const rule = a.calls.find((r) => r.url.endsWith("/validate")).body.policy.data_sources["source-a"].rules.at(-1);
  assert.deepEqual(rule.read[0].columns, []);
});

test("a newer server revision blocks preview without publishing or discarding the draft", async () => {
  const a = await setup(); await a.load(); await a.addRule();
  a.setValidateRevision(5);
  await a.click("policyValidate");
  assert.equal(a.$("policyPreviewDialog").open, false);
  assert.match(a.$("policyNotice").textContent, /版本已变化/);
  assert.equal(a.$("policyDraft").hidden, false);
  assert.equal(a.$("policyValidate").disabled, true);
  assert.equal(a.calls.filter((r) => r.url.endsWith("/publish")).length, 0);
});

test("publish conflict keeps the draft visible and prevents an automatic retry", async () => {
  const a = await setup(); await a.load(); await a.addRule(); await a.click("policyValidate");
  a.setFailPublish(409); await a.click("policyPublish");
  assert.match(a.$("policyPreviewError").textContent, /版本|更新/);
  assert.equal(a.$("policyDraft").hidden, false);
  await a.click("policyPublish");
  assert.equal(a.calls.filter((r) => r.url.endsWith("/publish")).length, 1);
  assert.equal(a.revision(), 4);
});

test("changing token clears old rules and ignores a delayed policy response", async () => {
  const a = await setup();
  let release; const gate = new Promise((resolve) => { release = resolve; });
  a.setPolicyGate(gate);
  await a.input("bearerToken", "old-token"); await a.click("policyTab");
  await a.input("bearerToken", "new-token");
  release(); await a.flush();
  assert.equal(a.$("policyRows").children.length, 0);
  assert.equal(a.$("policyAdd").disabled, true);
  assert.equal(a.$("policyStatusBar").hidden, true);
  assert.equal(a.calls.filter((r) => r.url === "/internal/table-policy").length, 1);
});

test("stale policy is visible but cannot be changed", async () => {
  const a = await setup({ fresh: false }); await a.load();
  assert.equal(a.$("policyRows").children.length, 3);
  assert.equal(a.$("policyAdd").disabled, true);
  assert.match(a.$("policyNotice").textContent, /未同步/);
});

test("non-admin gets a safe error without the bearer token", async () => {
  const a = await setup({ denied: true }); await a.load();
  assert.match(a.$("policyNotice").textContent, /管理员/);
  assert.doesNotMatch(a.$("policyNotice").textContent, /admin-token/);
  assert.equal(a.$("policyAdd").disabled, true);
});
test("editing a rule retains unrelated sources, scope order and explicit empty columns", async () => {
  const a = await setup(); await a.load();
  const row = a.$("policyRows").children[0];
  row.children[4].children[0].children[0].dispatch("click"); await a.flush();
  assert.equal(a.$("policyRuleDialog").open, true);
  const read = a.scope("read");
  assert.equal(read.columns.value, "order_id\nstatus");
  read.columns.value = "order_id";
  a.$("policyRuleForm").dispatch("submit"); await a.flush();
  await a.click("policyValidate");
  const next = a.calls.find((r) => r.url.endsWith("/validate")).body.policy;
  assert.deepEqual(next.data_sources["source-b"], a.template.data_sources["source-b"]);
  assert.equal(next.data_sources["source-a"].admin_override, true);
  assert.equal(next.data_sources["source-a"].rules[0].user_id, "alice");
  assert.deepEqual(next.data_sources["source-a"].rules[0].read[0].columns, ["order_id"]);
  assert.deepEqual(next.data_sources["source-a"].rules[0].metadata[0].columns, ["order_id"]);
  assert.deepEqual(next.data_sources["source-a"].rules[1].read[0].columns, []);
});

test("cancels an outstanding preflight when the identity changes", async () => {
  const a = await setup(); await a.load(); await a.addRule();
  let release; const gate = new Promise((resolve) => { release = resolve; });
  a.setValidateGate(gate);
  await a.click("policyValidate");
  await a.input("bearerToken", "new-token");
  release(); await a.flush();
  assert.equal(a.$("policyPreviewDialog").open, false);
  assert.equal(a.$("policyStatusBar").hidden, true);
  assert.equal(a.calls.filter((r) => r.url.endsWith("/publish")).length, 0);
});

test("a failed publication is treated as unknown until the policy is reloaded", async () => {
  const a = await setup(); await a.load(); await a.addRule(); await a.click("policyValidate");
  a.setFailPublish(503); await a.click("policyPublish");
  assert.match(a.$("policyPreviewError").textContent, /重新读取/);
  assert.equal(a.$("policyStatusBar").hidden, false);
  assert.equal(a.$("policyFresh").textContent, "状态待确认");
  await a.click("policyPublish");
  assert.equal(a.calls.filter((r) => r.url.endsWith("/publish")).length, 1);
});

test("rechecks freshness before validation and before publication", async () => {
  const a = await setup(); await a.load(); await a.addRule();
  a.setFresh(false);
  await a.click("policyValidate");
  assert.match(a.$("policyNotice").textContent, /同步状态已变化/);
  assert.equal(a.calls.filter((r) => r.url.endsWith("/validate")).length, 0);
  assert.equal(a.calls.filter((r) => r.url.endsWith("/publish")).length, 0);
  const b = await setup(); await b.load(); await b.addRule(); await b.click("policyValidate");
  b.setFresh(false);
  await b.click("policyPublish");
  assert.match(b.$("policyPreviewError").textContent, /同步状态已变化/);
  assert.equal(b.calls.filter((r) => r.url.endsWith("/publish")).length, 0);
});

test("blocks publication if the version changes after preview", async () => {
  const a = await setup(); await a.load(); await a.addRule(); await a.click("policyValidate");
  a.setRevision(5);
  await a.click("policyPublish");
  assert.match(a.$("policyPreviewError").textContent, /版本或同步状态已变化/);
  assert.equal(a.$("policyDraft").hidden, false);
  assert.equal(a.calls.filter((r) => r.url.endsWith("/publish")).length, 0);
});

test("double clicks cannot submit two publications", async () => {
  const a = await setup(); await a.load(); await a.addRule(); await a.click("policyValidate");
  let release; const gate = new Promise((resolve) => { release = resolve; });
  a.setPublishGate(gate);
  await a.click("policyPublish");
  await a.click("policyPublish");
  assert.equal(a.calls.filter((r) => r.url.endsWith("/publish")).length, 1);
  release(); await a.flush();
  assert.equal(a.revision(), 5);
});

for (const lateResult of ["success", "failure"]) {
  test("a late history " + lateResult + " cannot replace a newer refresh in the same policy generation", async () => {
    const a = await setup();
    const old = deferred();
    a.setHistoryGate(old.promise);
    await a.load();
    a.setHistoryGate(null);
    // Simulate an already queued refresh, without reloading the policy or changing token.
    await a.click("policyHistoryReload");
    assert.equal(a.calls.filter((r) => r.url.includes("/publications")).length, 2);
    const revision = () => a.$("policyHistoryRows").children[0].children[0].textContent;
    assert.equal(revision(), "4");
    if (lateResult === "failure") old.reject(new Error("late failure"));
    else old.resolve({ publications: [{ revision: 3, publishedBy: "old", outcome: "activated" }] });
    await a.flush();
    assert.equal(revision(), "4");
    assert.equal(a.$("policyHistoryWrap").hidden, false);
    assert.equal(a.$("policyHistoryMessage").hidden, true);
    assert.equal(a.$("policyHistoryReload").disabled, false);
  });
}

test("unrelated renders and an earlier history completion leave the latest refresh pending", async () => {
  const a = await setup();
  const old = deferred(), latest = deferred();
  a.setHistoryGate(old.promise);
  await a.load();
  a.setHistoryGate(latest.promise);
  await a.click("policyHistoryReload");
  a.showSource("source-b");
  assert.equal(a.$("policyHistoryReload").disabled, true);
  old.resolve({ publications: [] }); await a.flush();
  assert.equal(a.$("policyHistoryReload").disabled, true);
  latest.resolve({ publications: [] }); await a.flush();
  assert.equal(a.$("policyHistoryReload").disabled, false);
});

test("a previous identity's publish completion cannot unlock the current publication", async () => {
  const a = await setup();
  const old = deferred(), latest = deferred();
  await a.load(); await a.addRule(); await a.click("policyValidate");
  a.setPublishGate(old.promise); await a.click("policyPublish");
  assert.equal(a.$("policyPublish").disabled, true);
  await a.input("bearerToken", "new-token"); await a.click("policyTab");
  await a.addRule("source-b"); await a.click("policyValidate");
  assert.equal(a.$("policyPublish").disabled, false);
  a.setPublishGate(latest.promise); await a.click("policyPublish");
  assert.deepEqual(a.calls.filter((r) => r.url.endsWith("/publish")).map((r) => r.token),
    ["Bearer admin-token", "Bearer new-token"]);
  old.reject(new Error("late failure")); await a.flush();
  assert.equal(a.$("policyPublish").disabled, true);
  assert.equal(a.$("policyPreviewDialog").open, true);
  assert.equal(a.$("policyPreviewError").hidden, true);
  latest.resolve(); await a.flush();
  assert.equal(a.$("policyRevision").textContent, "当前版本 5");
  assert.equal(a.$("policyPreviewDialog").open, false);
});

test("switching identity clears displayed rules and publication history", async () => {
  const a = await setup(); await a.load(); await a.addRule(); await a.click("policyValidate");
  assert.equal(a.$("policyHistoryRows").children.length, 1);
  assert.notEqual(a.$("policyAfter").value, "");
  assert.notEqual(a.$("policyUserID").value, "");
  await a.input("bearerToken", "other-token");
  assert.equal(a.$("policyRows").children.length, 0);
  assert.equal(a.$("policyHistoryRows").children.length, 0);
  assert.equal(a.$("policyHistoryWrap").hidden, true);
  assert.equal(a.$("policyHistoryMessage").hidden, false);
  assert.equal(a.$("policyBefore").value, "");
  assert.equal(a.$("policyAfter").value, "");
  assert.equal(a.$("policySourceID").value, "");
  assert.equal(a.$("policyUserID").value, "");
  assert.equal(a.$("policyTenantID").value, "");
  assert.equal(a.$("policyReadScopes").children.length, 0);
  assert.equal(a.$("policyPreviewDialog").open, false);
});

test("a data-source shortcut filters the rules and prefills a new rule", async () => {
  const a = await setup(); await a.load();
  a.showSource("source-b"); await a.flush();
  assert.equal(a.$("policyRows").children.length, 1);
  assert.match(a.$("policySummary").textContent, /当前数据源 1 条规则 · 全部 3 条/);
  assert.equal(a.$("policyFilter").value, "source-b");
  await a.click("policyAdd");
  assert.equal(a.$("policySourceID").value, "source-b");
  a.$("policyFilter").value = "";
  a.$("policyFilter").dispatch("change"); await a.flush();
  assert.equal(a.$("policyRows").children.length, 3);
});

const rowSources = ["postgresql", "mysql"];
async function draftRows(a, sourceID = "source-c") {
  await a.load(); await a.click("policyAdd"); await a.input("policySourceID", sourceID);
  await a.input("policyUserID", "agent-a"); await a.input("policyTenantID", "team-a");
  await a.click("policyAddRead");
  const read = a.scope("read");
  read.schema.value = "sales"; read.table.value = "orders"; read.columns.value = "id";
  await a.click("policyAddFilter");
  a.$("policyFilters").children[0].children[0].children[1].value = "tenant_id";
}

test("row conditions survive draft, review, publish, edit and withdrawal", async () => {
  const a = await setup({ rowSources }); await draftRows(a);
  assert.equal(a.$("policyRowSection").hidden, false);
  await a.click("policyAddFilter");
  const fixed = a.$("policyFilters").children[1].children;
  fixed[0].children[1].value = "region";
  fixed[1].children[1].value = "fixed"; fixed[1].children[1].dispatch("change");
  fixed[2].children[1].value = "east";
  a.$("policyRuleForm").dispatch("submit"); await a.flush();
  assert.equal(a.$("policyRuleDialog").open, false);
  await a.click("policyValidate");
  assert.match(a.$("policyPreviewSummary").textContent, /1 条行权限/);
  const next = a.calls.find((r) => r.url.endsWith("/validate")).body.policy.data_sources["source-c"];
  assert.equal(next.rules, undefined);
  assert.deepEqual(next.row_rules[0].filters, [{ column: "tenant_id", from: "tenant_id" }, { column: "region", from: "fixed", value: "east" }]);
  await a.click("policyPublish");
  assert.deepEqual(a.policy().data_sources["source-c"], next);
  const row = a.$("policyRows").children.at(-1);
  assert.match(row.children[2].children[2].textContent, /region.*east/);
  const buttons = row.children[4].children[0].children;
  buttons[0].dispatch("click"); await a.flush();
  assert.equal(a.$("policyFilters").children[1].children[2].children[1].value, "east");
  for (const f of [...a.$("policyFilters").children]) f.children[3].dispatch("click");
  a.$("policyRuleForm").dispatch("submit"); await a.flush();
  assert.match(a.$("policyRuleError").textContent, /不能直接取消/);
  await a.click("policyRuleCancel"); buttons[1].dispatch("click"); await a.flush();
  await a.click("policyValidate");
  const removed = a.calls.filter((r) => r.url.endsWith("/validate")).at(-1).body.policy.data_sources["source-c"];
  assert.deepEqual(removed.row_rules, []); assert.equal(removed.rules, undefined);
});

test("blocks an ambiguous row rule and a missing tenant locally", async () => {
  const a = await setup({ rowSources }); await draftRows(a, "source-a");
  a.$("policyRuleForm").dispatch("submit"); await a.flush();
  assert.match(a.$("policyRuleError").textContent, /不能混用/);
  await a.input("policySourceID", "source-c"); await a.input("policyTenantID", "");
  a.$("policyRuleForm").dispatch("submit"); await a.flush();
  assert.match(a.$("policyRuleError").textContent, /同时填写/);
  await a.input("policyTenantID", "team-a"); a.scope("read").mode.value = "all";
  a.$("policyRuleForm").dispatch("submit"); await a.flush();
  assert.match(a.$("policyRuleError").textContent, /明确列出字段/);
  assert.equal(a.calls.some((r) => r.method === "POST"), false);
  await a.input("bearerToken", "other");
  assert.equal(a.$("policyFilters").children.length, 0);
});

test("only enables row rules on supporting gateways and registered connector families", async () => {
  const a = await setup(); await a.load(); await a.click("policyAdd");
  assert.equal(a.$("policyRowSection").hidden, true);
  const b = await setup({ rowSources }); await b.load(); await b.click("policyAdd");
  await b.input("policySourceID", "source-b");
  assert.equal(b.$("policyAddFilter").disabled, true);
  await b.input("policySourceID", "source-a");
  assert.equal(b.$("policyAddFilter").disabled, false);
});

async function approvalTemplate() {
  const a = await setup({ rowSources, approvals: true });
  await draftRows(a);
  assert.equal(a.$("approvalSettings").hidden, false);
  a.$("approvalRequired").checked = true;
  a.$("approvalRequired").dispatch("change");
  await a.input("approvalName", "east");
  await a.input("approvalSponsor", "sponsor");
  await a.input("approvalReviewer", "reviewer");
  return a;
}

test("publishing a temporary ceiling never creates a standing rule", async () => {
  const a = await approvalTemplate();
  a.$("policyRuleForm").dispatch("submit"); await a.flush();
  await a.click("policyValidate"); await a.click("policyPublish");
  const source = a.policy().data_sources["source-c"];
  assert.equal(source.rules, undefined);
  assert.equal(source.row_rules, undefined);
  assert.equal(source.approval.bindings.length, 1);
  const b = source.approval.bindings[0];
  assert.equal(b.kind, "application"); assert.equal(b.name, "east");
  assert.equal(b.sponsor, "sponsor"); assert.equal(b.reviewer, "reviewer");
  assert.equal(b.max_seconds, 3600); assert.equal(b.subject_version, 1);
  assert.equal(b.rule.filters[0].from, "tenant_id");
  const actions = a.$("policyRows").children.at(-1).children[4].children[0].children;
  actions[0].dispatch("click"); await a.flush();
  assert.equal(a.$("approvalRequired").disabled, true);
  assert.equal(a.$("approvalReviewer").value, "reviewer");
  await a.click("policyRuleCancel"); actions[1].dispatch("click"); await a.flush();
  await a.click("policyValidate");
  const after = a.calls.filter((r) => r.url.endsWith("/validate")).at(-1).body.policy;
  assert.deepEqual(after.data_sources["source-c"], { approval: { bindings: [] } });
});

test("separates reviewer, beneficiary and sponsor before submission", async () => {
  const a = await approvalTemplate();
  for (const value of ["sponsor", "agent-a"]) {
    await a.input("approvalReviewer", value);
    a.$("policyRuleForm").dispatch("submit"); await a.flush();
    assert.match(a.$("policyRuleError").textContent, /独立审批人/);
  }
  await a.input("approvalReviewer", "reviewer");
  await a.input("approvalSeconds", "86401");
  a.$("policyRuleForm").dispatch("submit"); await a.flush();
  assert.match(a.$("policyRuleError").textContent, /86400/);
  assert.ok(!a.calls.some((r) => r.method === "POST"));
  await a.input("bearerToken", "another");
  assert.equal(a.$("approvalSponsor").value, "");
  assert.equal(a.$("approvalReviewer").value, "");
  assert.equal(a.$("approvalSettings").hidden, true);
});

test("limits the temporary editor to explicitly enabled servers", async () => {
  const a = await setup({ rowSources }); await draftRows(a);
  assert.equal(a.$("approvalSettings").hidden, true);
  await a.click("policyRuleCancel");
  await a.click("accessTab"); assert.equal(a.$("accessView").hidden, false);
  assert.equal(a.$("policyView").hidden, true);
  await a.click("sourcesTab"); assert.equal(a.$("accessView").hidden, true);
});

function accessItem(source, id) {
  const start = Math.floor(Date.now() / 1000);
  const scope = { source_id: source, kind: "application", subject: "agent", tenant_id: "sales",
    schema: "sales", table: "orders", row_scope: "east", read: ["id"], metadata: [], max_seconds: 600 };
  return { ...scope, can_review: true, request: { ...scope, id, state: "pending", version: 3,
    requester: "sponsor", purpose: "order review", valid_from: start, expires_at: start + 600 } };
}

test("distinguishes the source and request on decisions for identical table and row names", async () => {
  const bindings = [accessItem("shanghai", "request-a"), accessItem("ningbo", "request-b")];
  const prompts = [];
  const a = await setup({
    confirm: (message) => { prompts.push(message); return prompts.length === 2; },
    access: (url, req, reply) => req.method === "POST"
      ? reply({ code: "ACCESS_REQUEST_CONFLICT" }, 409) : reply({ revision: 7, bindings }),
  });
  await a.input("bearerToken", "reviewer"); await a.click("accessTab");
  const decide = (i) => a.$("accessItems").children[i].children[1].children[1].dispatch("click");
  decide(0); await a.flush();
  assert.match(prompts[0], /数据源 shanghai/);
  assert.match(prompts[0], /申请 request-a · 版本 3/);
  assert.equal(a.calls.filter((r) => r.method === "POST").length, 0);
  decide(1); await a.flush();
  assert.match(prompts[1], /数据源 ningbo/);
  assert.match(prompts[1], /申请 request-b · 版本 3/);
  const posts = a.calls.filter((r) => r.method === "POST");
  assert.equal(posts.length, 1);
  assert.equal(posts[0].url, "/api/v1/access-requests/request-b/approve");
  assert.deepEqual(posts[0].body, { expected_version: 3 });
  assert.match(a.$("accessNotice").textContent, /请刷新/);
  assert.equal(a.$("accessItems").children.length, 0);
});

test("discards a late access catalogue after an identity change and shows the source on the new form", async () => {
  const gate = deferred();
  const first = accessItem("prior-source", "prior-id");
  const next = { ...accessItem("new-source", "new-id"), request: null, can_review: false, can_request: true };
  const a = await setup({ access: async (url, req, reply) => {
    if (req.headers.Authorization === "Bearer prior") await gate.promise;
    return reply({ revision: 1, bindings: [req.headers.Authorization === "Bearer prior" ? first : next] });
  } });
  await a.input("bearerToken", "prior"); await a.click("accessTab");
  await a.input("bearerToken", "new"); await a.click("accessReload");
  gate.resolve(); await a.flush();
  const tools = a.$("accessItems").children[0].children[1];
  assert.equal(tools.children[1].textContent, "发起申请");
  tools.children[1].dispatch("click");
  assert.match(a.$("accessTarget").textContent, /数据源 new-source/);
  assert.doesNotMatch(a.$("accessTarget").textContent, /prior-source/);
  await a.input("bearerToken", "");
  assert.equal(a.$("accessTarget").textContent, "");
  assert.equal(a.$("accessDialog").open, false);
});

test("effective preview uses published revision and separates read and discovery", async () => {
  const a = await setup({ effective: async () => ({ tenant: "team-a", revision: "4", read: ["id","status"],
    metadata: ["id"], matchedRules: 2, rowFiltered: false, readAll: false, metadataAll: false }) });
  await a.load();
  const action = a.$("policyRows").children[0].children[4].children[0].children[2];
  action.dispatch("click");
  assert.equal(a.$("effectiveDialog").open, true);
  assert.equal(a.$("effectiveSubject").value, "alice");
  a.$("effectiveForm").dispatch("submit"); await a.flush();
  const check = a.calls.find((c) => c.url.endsWith("/effective"));
  assert.deepEqual(check.body,{sourceId:"source-a",schema:"public",table:"orders",subject:"alice",expectedRevision:4});
  assert.equal(check.method, "POST");
  const text = a.$("effectiveResult").children.map((p)=>p.textContent).join("\n");
  assert.match(text, /可读取.*id、status/); assert.match(text, /可发现.*id\n/); assert.match(text, /合并/);
  await a.input("effectiveSubject","other");
  assert.equal(a.$("effectiveResult").children.length,0);
  await a.click("effectiveClose");
  await a.addRule();
  assert.equal(a.$("policyRows").children[0].children[4].children[0].children.length,2);
});

test("late effective permission response is discarded when credentials change", async () => {
  const gate = deferred();
  const a = await setup({effective: () => gate.promise});
  await a.load();
  a.$("policyRows").children[0].children[4].children[0].children[2].dispatch("click");
  a.$("effectiveForm").dispatch("submit"); await a.flush();
  await a.input("bearerToken","other");
  gate.resolve({tenant:"team-a",revision:"4",read:["id"],metadata:[],matchedRules:1});
  await a.flush();
  assert.equal(a.$("effectiveResult").children.length,0);
  assert.equal(a.$("effectiveSubject").value,"");
  assert.equal(a.$("effectiveDialog").open,false);
});

const auditId = "4ecf172a-2622-4e0e-a54f-85d39f0a4698";
const auditPath = "/api/v1/access-requests/" + auditId + "/audit";
const auditEvent = { at: "2026-12-28T08:00:00Z", actor: "reader", transport: "mcp-http",
  operation: "tools/call describe_table", decision: "allow", outcome: "success", policyRevision: "3" };
function auditReport() {
  return { review: { requestId: auditId, sourceId: "sales", schema: "public", table: "orders",
    subject: "reader", scope: "east", read: ["id"], metadata: ["id", "status"], purpose: "PRIVATE",
    steps: ["pending", "approved_pending_publication", "active"].map((state, i) => ({
      version: i + 1, state, at: 1700000000 + i, actor: i ? "reviewer" : "reader" })) },
    coverage: "observed_only", observations: [auditEvent], truncated: false };
}
function csvReply(headers = {}) {
  return new Response("record_type,scope\nreview,east\n", { headers: {
    "Content-Type": "text/csv; charset=utf-8", "Content-Disposition": 'attachment; filename="access-audit.csv"',
    "X-Audit-Coverage": "observed_only", "X-Audit-Truncated": "false", ...headers,
  } });
}
async function auditSetup({ read, write } = {}) {
  const downloads = { files: [], revoked: [], created: [] };
  const a = await setup({ downloads, access: async (url, req, reply) => {
    // Auditors need no requester/reviewer assignment.
    if (url === "/api/v1/access-requests") return reply({ message: "PRIVATE" }, 404);
    if (url === auditPath && req.method === "GET") return read ? read(reply) : reply(auditReport());
    if (url === auditPath + "/export" && req.method === "POST" && write) return write(req, reply);
    throw new Error("unexpected audit request");
  } });
  await a.input("bearerToken", "auditor");
  await a.click("accessTab");
  a.$("accessAudit").open = true;
  a.$("accessAudit").dispatch("toggle");
  const lookup = async () => {
    await a.input("accessAuditId", " " + auditId.toUpperCase() + " ");
    await a.click("accessAuditLookup");
  };
  return { ...a, lookup, downloads };
}

test("audit lookup is manual, independent of bindings and limited to one UUID", async () => {
  const a = await auditSetup();
  assert.equal(a.calls.length, 1);
  await a.input("accessAuditId", auditId + "/export");
  await a.click("accessAuditLookup");
  await a.click("accessAuditExport");
  assert.equal(a.calls.length, 1);
  assert.match(a.$("accessAuditMessage").textContent, /UUID/);
  await a.lookup();
  assert.deepEqual(a.calls[1], { url: auditPath, method: "GET", body: null, token: "Bearer auditor" });
  assert.equal(a.$("accessAuditResult").hidden, false);
  assert.match(a.$("accessAuditTarget").textContent, /public\.orders.*east/);
  assert.doesNotMatch(a.$("accessAuditTarget").textContent, /PRIVATE/);
  assert.match(a.$("accessAuditSteps").children[1].textContent, /已批准 · 待生效/);
  assert.match(a.$("accessAuditSteps").children[2].textContent, /已生效/);
  assert.deepEqual(a.$("accessAuditRows").children[0].children.map((cell) => cell.textContent),
    ["2026-12-28 08:00:00", "MCP HTTP", "reader", auditEvent.operation, "允许", "成功", "3"]);
  assert.equal(a.$("accessAuditExport").disabled, false);
  assert.equal(a.calls.length, 2);
  assert.equal(a.downloads.created.length, 0);
  assert.equal(a.$("accessAuditTo").value, "2026-12-29T00:00:00");
  assert.equal(a.$("accessAuditFrom").value, "2026-12-22T00:00:00");
  await a.click("accessReload");
  assert.equal(a.$("accessAuditResult").hidden, false);
  assert.equal(a.calls.filter((r) => r.url.includes("/audit")).length, 1);
});

test("audit report shows truncation and distinguishes missing events from an unreadable report", async () => {
  let page = { ...auditReport(), truncated: true, observations: Array(100).fill(auditEvent) };
  const a = await auditSetup({ read: (reply) => reply(page) });
  await a.lookup();
  assert.match(a.$("accessAuditOverview").textContent, /仅显示最近 100 条/);
  assert.equal(a.$("accessAuditRows").children.length, 100);
  page = { ...auditReport(), observations: [] };
  await a.click("accessAuditLookup");
  assert.equal(a.$("accessAuditWrap").hidden, true);
  assert.match(a.$("accessAuditOverview").textContent, /暂无已记录/);
  for (page of [{ ...page, coverage: "complete" }, { ...page, observations: Array(101).fill(auditEvent) },
    { ...page, review: { ...page.review, requestId: "another" } }]) {
    await a.click("accessAuditLookup");
    assert.equal(a.$("accessAuditResult").hidden, true);
    assert.equal(a.$("accessAuditExport").disabled, true);
    assert.equal(a.$("accessAuditSteps").children.length, 0);
  }
});

test("only explicit export posts the displayed UTC window, then downloads and revokes a single link", async () => {
  let request;
  const a = await auditSetup({ write: (req) => { request = req; return csvReply({ "X-Audit-Truncated": "true" }); } });
  await a.lookup();
  a.$("accessAuditFrom").value = "2026-12-01T01:00";
  for (const invalid of ["", "2026-12-01T01:00", "2026-11-01T01:00", "2027-01-01T01:00:01"]) {
    a.$("accessAuditTo").value = invalid;
    await a.click("accessAuditExport");
    assert.match(a.$("accessAuditMessage").textContent, /31 天/);
    assert.equal(a.calls.length, 2);
  }
  a.$("accessAuditTo").value = "2027-01-01T01:00:00";
  await a.click("accessAuditExport");
  assert.equal(request.headers["Content-Type"], "application/json");
  assert.equal(request.headers.Accept, "text/csv");
  assert.equal(request.redirect, "error");
  assert.equal(request.cache, "no-store");
  assert.deepEqual(a.calls[2], { url: auditPath + "/export", method: "POST", token: "Bearer auditor",
    body: { from: "2026-12-01T01:00:00Z", to: "2027-01-01T01:00:00Z" } });
  assert.match(a.$("accessAuditMessage").textContent, /最近 100 条/);
  assert.deepEqual(a.downloads.files, [["blob:fixture", "access-audit.csv"]]);
  assert.deepEqual(a.downloads.revoked, ["blob:fixture"]);
  assert.equal(a.downloads.created.length, 1);
  assert.equal(a.downloads.created[0] instanceof Blob, true);
});

test("unavailable history, denied export and unexpected file responses never expose errors or start downloads", async () => {
  let failure = true, result;
  const a = await auditSetup({
    read: (reply) => failure ? reply({ message: "PRIVATE" }, 404) : reply(auditReport()),
    write: () => result,
  });
  await a.lookup();
  assert.equal(a.$("accessAuditExport").disabled, true);
  assert.match(a.$("accessAuditMessage").textContent, /申请不可用/);
  failure = false;
  await a.lookup();
  for (result of [new Response("PRIVATE", { status: 404 }), new Response("PRIVATE", { status: 503 }),
    csvReply({ "Content-Type": "text/html" }), csvReply({ "Content-Disposition": "inline" }),
    csvReply({ "X-Audit-Coverage": "full" }), csvReply({ "X-Audit-Truncated": "unknown" })]) {
    await a.click("accessAuditExport");
    assert.match(a.$("accessAuditMessage").textContent, /无法导出/);
    assert.doesNotMatch(a.$("accessAuditMessage").textContent, /PRIVATE/);
    assert.equal(a.downloads.created.length, 0);
    assert.equal(a.$("accessAuditExport").disabled, false);
  }
});

test("changing the audit ID, token, tab or disclosure invalidates late responses and pending downloads", async () => {
  const history = deferred();
  const stale = await auditSetup({ read: async (reply) => reply(await history.promise) });
  await stale.lookup();
  await stale.input("accessAuditId", "");
  history.resolve(auditReport());
  await stale.flush();
  assert.equal(stale.$("accessAuditResult").hidden, true);
  for (const invalidate of [
    (a) => a.input("accessAuditId", auditId.replace(/^4/, "5")), (a) => a.input("bearerToken", "other"),
    (a) => a.click("clearToken"), (a) => a.click("sourcesTab"),
    (a) => { a.$("accessAudit").open = false; a.$("accessAudit").dispatch("toggle"); },
  ]) {
    const file = deferred();
    const a = await auditSetup({ write: () => {
      const res = csvReply();
      res.blob = () => file.promise;
      return res;
    } });
    await a.lookup();
    await a.click("accessAuditExport");
    await a.click("accessAuditExport");
    assert.equal(a.calls.length, 3);
    assert.equal(a.$("accessAuditExport").disabled, true);
    await invalidate(a);
    file.resolve(new Blob(["PRIVATE"]));
    await a.flush();
    assert.equal(a.downloads.created.length, 0);
    assert.equal(a.$("accessAuditResult").hidden, true);
    assert.equal(a.$("accessAuditRows").children.length, 0);
    assert.equal(a.$("accessAuditSteps").children.length, 0);
    assert.equal(a.$("accessAuditMessage").hidden, true);
  }
});
