(() => {
  "use strict";
  const $ = (id) => document.getElementById(id);
  const token = () => $("bearerToken").value.trim();
  const states = { pending: "待审批", approved_pending_publication: "已批准 · 待生效", active: "已生效",
    expired: "已到期", revoked: "已撤销", rejected: "已驳回", withdrawn: "已撤回" };
  const labels = { approve: "批准申请", reject: "驳回", activate: "确认生效", revoke: "撤销授权", withdraw: "撤回申请" };
  let generation = 0, identity = "", busy = false, selected = null, timer;
  const time = (seconds) => new Date(seconds * 1000).toLocaleString("zh-CN", { hour12: false });
  function el(tag, className, text) {
    const node = document.createElement(tag);
    node.className = className;
    node.textContent = text || "";
    return node;
  }
  function message(text = "", kind = "") {
    const node = $("accessNotice");
    node.className = "notice " + kind;
    node.textContent = text; node.hidden = !text;
  }
  function close() {
    if ($("accessDialog").open) $("accessDialog").close();
    selected = null;
    $("accessRead").replaceChildren(); $("accessMetadata").replaceChildren();
    $("accessPurpose").value = ""; $("accessDuration").value = "";
    $("accessTarget").textContent = ""; $("accessDurationHint").textContent = "";
    $("accessFormError").textContent = ""; $("accessFormError").hidden = true;
  }
  function reset() {
    generation++; identity = ""; busy = false;
    clearTimeout(timer); close(); message();
    $("accessItems").replaceChildren(); $("accessReload").disabled = false;
    $("accessSummary").textContent = "请填写身份令牌，再读取申请范围。";
  }
  async function send(path, body, bearer, accept = "application/json") {
    const headers = { Authorization: "Bearer " + bearer, Accept: accept };
    const options = { method: body ? "POST" : "GET", headers, cache: "no-store", credentials: "same-origin" };
    if (body) { headers["Content-Type"] = "application/json"; options.body = JSON.stringify(body); }
    if (typeof AbortSignal !== "undefined" && AbortSignal.timeout) options.signal = AbortSignal.timeout(15000);
    if (path.includes("/audit")) options.redirect = "error";
    return fetch("/api/v1/access-requests" + path, options);
  }
  async function request(path, body, bearer) {
    const response = await send(path, body, bearer);
    if (!response.ok) {
      if (response.status === 409) throw new Error("申请状态已变化，或同一对象已有申请。请刷新后核对。");
      if (response.status === 400) throw new Error("请求未通过校验，请核对字段、用途和有效时长。");
      if (response.status === 404) throw new Error("未启用审批、申请不存在或当前身份不在授权范围内。");
      if ([401, 403].includes(response.status)) throw new Error("当前身份无法执行此操作，请核对令牌和角色。");
      throw new Error("当前无法核实审批状态。请刷新核对后再操作。");
    }
    return response.json();
  }
  function title(item) { return item.schema + "." + item.table + " · " + item.row_scope; }
  function details(item) { return "租户 " + item.tenant_id + " · " + (item.kind === "application" ? "应用 " : "成员 ") + item.subject; }
  function open(item) {
    if (busy || token() !== identity) return;
    close(); selected = item;
    $("accessTarget").textContent = title(item) + " · " + details(item) + " · 数据源 " + item.source_id;
    for (const [id, names] of [["accessRead", item.read], ["accessMetadata", item.metadata]]) {
      for (const name of names) {
        const label = el("label", "access-check");
        const input = el("input", ""); input.type = "checkbox"; input.value = name;
        label.appendChild(input); label.appendChild(el("span", "", name)); $(id).appendChild(label);
      }
      if (!names.length) $(id).appendChild(el("span", "source-detail", "此范围未开放结构发现。"));
    }
    $("accessDuration").max = String(item.max_seconds);
    $("accessDuration").value = String(Math.min(3600, item.max_seconds));
    $("accessDurationHint").textContent = "最长 " + item.max_seconds + " 秒。从提交时开始计算，审批等待时间计入时限。";
    $("accessDialog").showModal();
  }
  function action(item, name, version) {
    if (busy || token() !== identity || !item.request) return;
    const r = item.request;
    const question = [labels[name] + "？", "数据源 " + item.source_id, title(item), details(item),
      "申请 " + r.id + " · 版本 " + version, "读取 " + r.read.join("、"),
      "发现 " + (r.metadata.join("、") || "无"), "截至 " + time(r.expires_at)].join("\n");
    if (!window.confirm(question)) return;
    void change("/" + encodeURIComponent(r.id) + "/" + name, { expected_version: version });
  }
  function render(bindings) {
    const list = $("accessItems"); list.replaceChildren();
    let nearest = Infinity;
    const now = Date.now();
    for (const item of bindings) {
      const card = el("article", "access-item");
      const info = el("div", "access-info"), tools = el("div", "access-tools");
      const r = item.request, ended = Boolean(r && r.expires_at * 1000 <= now);
      info.appendChild(el("h3", "", title(item)));
      info.appendChild(el("p", "", details(item)));
      info.appendChild(el("p", "source-detail", "数据源 " + item.source_id));
      if (r) {
        info.appendChild(el("p", "", "申请人 " + r.requester + (r.reviewer ? " · 审批人 " + r.reviewer : "") + " · " + r.purpose));
        info.appendChild(el("p", "", "读取 " + r.read.join("、") + " · 发现 " + (r.metadata.join("、") || "无")));
        info.appendChild(el("p", "", time(r.valid_from) + " 至 " + time(r.expires_at)));
        info.appendChild(el("p", "source-detail", "申请 " + r.id + " · 版本 " + r.version));
        if (!ended) nearest = Math.min(nearest, r.expires_at * 1000);
      } else {
        info.appendChild(el("p", "", "可申请 " + item.read.join("、") + " · 最长 " + item.max_seconds + " 秒"));
      }
      const state = r ? r.state : "";
      const label = ended && state !== "expired" ? "已到时 · 待刷新" : r ? states[state] || "待核实" : "无进行中的申请";
      const badge = !r || ended ? "status-inactive" : state === "active" ? "status-active" : "status-error";
      tools.appendChild(el("span", "status-pill " + badge, label));
      const add = (name, primary) => {
        const btn = el("button", "button " + (primary ? "primary" : "secondary"), labels[name] || "发起申请");
        btn.type = "button";
        const issued = generation;
        btn.addEventListener("click", () => {
          if (issued === generation) name === "new" ? open(item) : action(item, name, r.version);
        });
        tools.appendChild(btn);
      };
      if (item.can_request && (!r || state === "expired")) add("new", true);
      if (r && !ended) {
        if (item.can_review && state === "pending") { add("approve", true); add("reject"); }
        if (item.can_review && state === "approved_pending_publication") add("activate", true);
        if (item.can_request && ["pending","approved_pending_publication"].includes(state)) add("withdraw");
        if ((item.can_request || item.can_review) && state === "active") add("revoke");
      }
      card.appendChild(info); card.appendChild(tools); list.appendChild(card);
    }
    clearTimeout(timer);
    if (Number.isFinite(nearest)) {
      const issued = generation;
      timer = setTimeout(() => {
        if (generation === issued && !busy && !selected && !$("accessView").hidden) void load();
      }, nearest - now + 1000);
    }
  }
  async function load(note = "") {
    if (busy) return;
    reset(); identity = token();
    if (!identity) return;
    const issued = generation; busy = true; $("accessReload").disabled = true;
    $("accessSummary").textContent = "正在读取当前身份的申请范围…";
    try {
      const data = await request("", null, identity);
      if (issued !== generation || token() !== identity) return;
      if (!Array.isArray(data.bindings)) throw new Error("无法读取申请范围。");
      render(data.bindings);
      $("accessSummary").textContent = data.bindings.length
        ? "策略版本 " + data.revision + " · " + data.bindings.length + " 个申请范围" : "当前身份没有可申请或审批的范围。";
      if (note) message(note, "success");
    } catch (error) {
      if (issued !== generation || token() !== identity) return;
      $("accessItems").replaceChildren(); $("accessSummary").textContent = "申请范围未加载。";
      message((note ? note + " " : "") + safe(error), "error");
    } finally {
      if (issued === generation) { busy = false; $("accessReload").disabled = false; }
    }
  }
  function safe(error) {
    return /^[\u4e00-\u9fa5]/.test(error.message) ? error.message : "无法确认操作结果，请刷新核对。";
  }
  async function change(path, body) {
    if (busy || !identity || token() !== identity) return;
    clearTimeout(timer); close(); busy = true;
    const issued = ++generation;
    $("accessItems").replaceChildren(); $("accessReload").disabled = true;
    $("accessSummary").textContent = "正在核实变更结果…"; message();
    try {
      const r = await request(path, body, identity);
      if (issued !== generation || token() !== identity) return;
      if (!r.id || !Object.prototype.hasOwnProperty.call(states, r.state)) throw new Error("无法确认操作结果，请刷新核对。");
      busy = false;
      await load("申请" + states[r.state] + " · " + r.id);
    } catch (error) {
      if (issued !== generation || token() !== identity) return;
      busy = false; $("accessReload").disabled = false;
      $("accessSummary").textContent = "请先刷新，确认当前状态。";
      message(safe(error), "error");
    }
  }
  $("accessForm").addEventListener("submit", (event) => {
    event.preventDefault();
    if (!selected || busy || token() !== identity) return;
    const { source_id, subject, kind, schema, table, row_scope, generation: expected_generation } = selected;
    const chosen = (id) => [...$(id).querySelectorAll("input:checked")].map((n) => n.value);
    const read = chosen("accessRead"), metadata = chosen("accessMetadata");
    const seconds = Number($("accessDuration").value), purpose = $("accessPurpose").value.trim();
    if (!read.length || !purpose || !Number.isSafeInteger(seconds) || seconds < 1 || seconds > selected.max_seconds) {
      $("accessFormError").textContent = "请至少选择一个读取字段，填写用途并核对时限。";
      $("accessFormError").hidden = false; return;
    }
    const valid_from = Math.floor(Date.now() / 1000);
    void change("", { source_id, subject, kind, schema, table, row_scope, expected_generation, read, metadata, purpose,
      valid_from, expires_at: valid_from + seconds });
  });
  // Audit readers may have no binding in the separate application list.
  let audit = null;
  const auditId = () => $("accessAuditId").value.trim().toLowerCase();
  const auditCurrent = (session) => audit === session && $("accessAudit").open &&
    session.id === auditId() && session.bearer === token();
  const utcInput = (date) => date.toISOString().slice(0, 19);
  const utcLabel = (value) => utcInput(new Date(value)).replace("T", " ");
  function auditMessage(text = "", warning = false) {
    const node = $("accessAuditMessage");
    node.textContent = text;
    node.hidden = !text;
    node.className = "policy-history-message" + (warning ? " audit-warning" : "");
  }
  function auditBusy(pending) {
    $("accessAuditLookup").disabled = pending;
    $("accessAuditExport").disabled = pending || !audit?.ready;
    $("accessAuditFrom").disabled = pending;
    $("accessAuditTo").disabled = pending;
  }
  function clearAudit() {
    audit = null;
    $("accessAuditResult").hidden = true;
    $("accessAuditWrap").hidden = true;
    $("accessAuditTarget").textContent = "";
    $("accessAuditOverview").textContent = "";
    $("accessAuditSteps").replaceChildren();
    $("accessAuditRows").replaceChildren();
    $("accessAuditFrom").value = "";
    $("accessAuditTo").value = "";
    auditBusy(false);
    auditMessage();
  }
  function closeAudit() {
    clearAudit();
    $("accessAuditId").value = "";
    $("accessAudit").open = false;
  }
  function auditError(status, exporting) {
    if (status === 401) return "令牌无效或已过期，请重新填写。";
    if (status === 403 || status === 404) return exporting
      ? "无法导出该申请，请核对审计查看和导出权限。" : "申请不可用，请核对编号及本租户的审计权限。";
    if (status === 400 && exporting) return "请核对导出时间范围。";
    return exporting ? "暂时无法导出审计记录，请稍后重试。" : "暂时无法读取申请审计，请稍后重试。";
  }
  function renderAudit({ review, observations, truncated, coverage }, id) {
    if (coverage !== "observed_only" || typeof truncated !== "boolean" || review.requestId !== id ||
        !Array.isArray(review.steps) || !review.steps.length || review.steps.length > 4 ||
        !Array.isArray(observations) || observations.length > 100) throw new Error();
    const steps = review.steps.map((step) => {
      if (!Number.isSafeInteger(step.at) || !Object.hasOwn(states, step.state)) throw new Error();
      return el("li", "", [utcLabel(step.at * 1000), states[step.state], step.actor || "—"].join(" · "));
    });
    const transports = { rest: "REST", "mcp-http": "MCP HTTP", "mcp-stdio": "MCP stdio" };
    const decisions = { allow: "允许", deny: "拒绝", error: "错误" };
    const outcomes = { success: "成功", denied: "拒绝", failed: "失败" };
    const rows = observations.map((event) => {
      const row = el("tr", "");
      const values = [utcLabel(event.at), Object.hasOwn(transports, event.transport) ? transports[event.transport] : "其他",
        event.actor, event.operation, Object.hasOwn(decisions, event.decision) ? decisions[event.decision] : "—",
        Object.hasOwn(outcomes, event.outcome) ? outcomes[event.outcome] : "—", event.policyRevision];
      for (const value of values) row.appendChild(el("td", "", value || "—"));
      return row;
    });
    const target = [review.sourceId, [review.schema, review.table].filter(Boolean).join("."), review.subject].join(" · ");
    $("accessAuditTarget").textContent = target + " · 行范围 " + review.scope +
      "\n申请读取 " + (review.read.join("、") || "无") + " · 发现字段 " + (review.metadata.join("、") || "无");
    $("accessAuditSteps").replaceChildren(...steps);
    $("accessAuditRows").replaceChildren(...rows);
    $("accessAuditWrap").hidden = !rows.length;
    $("accessAuditOverview").textContent = truncated ? "仅显示最近 " + rows.length + " 条，更早的访问记录已省略。"
      : rows.length ? "已记录 " + rows.length + " 条访问事件，最多显示 100 条。" : "暂无已记录的访问事件。";
    // The end is exclusive. Include events in the current, partially elapsed second.
    const end = Math.floor(Date.now() / 1000) * 1000 + 1000;
    $("accessAuditFrom").value = utcInput(new Date(end - 7 * 86400000));
    $("accessAuditTo").value = utcInput(new Date(end));
    $("accessAuditResult").hidden = false;
  }
  async function lookupAudit() {
    if (!$("accessAudit").open || $("accessAuditLookup").disabled) return;
    clearAudit();
    const id = auditId(), bearer = token();
    if (!bearer) return auditMessage("请先填写审计员令牌。", true);
    if (!/^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/.test(id)) return auditMessage("请填写完整的申请 UUID。", true);
    const session = { id, bearer, ready: false };
    audit = session;
    auditBusy(true);
    auditMessage("正在读取申请审计…");
    try {
      const response = await send("/" + id + "/audit", null, bearer);
      if (!auditCurrent(session)) return;
      if (!response.ok) return auditMessage(auditError(response.status, false), true);
      const data = await response.json();
      if (!auditCurrent(session)) return;
      renderAudit(data, id);
      session.ready = true;
      auditMessage();
    } catch (_) {
      if (auditCurrent(session)) auditMessage(auditError(0, false), true);
    } finally {
      if (audit === session) auditBusy(false);
    }
  }
  function exportDate(value) {
    const input = value.length === 16 ? value + ":00" : value;
    const date = new Date(input + "Z");
    return Number.isFinite(date.getTime()) && utcInput(date) === input && date.getUTCFullYear() >= 1000 ? date : null;
  }
  async function exportAudit() {
    const session = audit;
    if (!session?.ready || !auditCurrent(session) || $("accessAuditExport").disabled) return;
    const from = exportDate($("accessAuditFrom").value), to = exportDate($("accessAuditTo").value);
    if (!from || !to || from >= to || to - from > 31 * 86400000) {
      return auditMessage("请选择有效的起止时间，结束时间须晚于开始时间，范围最长 31 天。", true);
    }
    auditBusy(true);
    auditMessage("正在准备审计文件…");
    try {
      const body = { from: utcInput(from) + "Z", to: utcInput(to) + "Z" };
      const response = await send("/" + session.id + "/audit/export", body, session.bearer, "text/csv");
      if (!auditCurrent(session)) return;
      if (!response.ok) return auditMessage(auditError(response.status, true), true);
      const h = response.headers;
      const truncated = h.get("X-Audit-Truncated");
      if (response.status !== 200 || !/^text\/csv;\s*charset=utf-8$/i.test(h.get("Content-Type")) ||
          h.get("Content-Disposition") !== 'attachment; filename="access-audit.csv"' ||
          h.get("X-Audit-Coverage") !== "observed_only" || !["true", "false"].includes(truncated)) throw new Error();
      const blob = await response.blob();
      if (!auditCurrent(session)) return;
      if (!blob.size) throw new Error();
      const link = document.createElement("a");
      const url = URL.createObjectURL(blob);
      try {
        link.href = url;
        link.download = "access-audit.csv";
        document.body.appendChild(link);
        link.click();
      } finally {
        link.remove();
        setTimeout(() => URL.revokeObjectURL(url), 0);
      }
      auditMessage(truncated === "true" ? "已请求下载。文件只包含所选时间内最近 100 条访问事件，请缩短范围查看其余记录。"
        : "已请求下载。文件仅包含本次查到的记录。", truncated === "true");
    } catch (_) {
      if (auditCurrent(session)) auditMessage(auditError(0, true), true);
    } finally {
      if (audit === session) auditBusy(false);
    }
  }
  $("accessAuditId").addEventListener("input", clearAudit);
  $("accessAuditId").addEventListener("keydown", (event) => {
    if (event.key === "Enter" && !event.isComposing) void lookupAudit();
  });
  $("accessAuditLookup").addEventListener("click", lookupAudit);
  $("accessAuditExport").addEventListener("click", exportAudit);
  $("accessAudit").addEventListener("toggle", () => { if (!$("accessAudit").open) closeAudit(); });
  $("bearerToken").addEventListener("input", closeAudit);
  $("clearToken").addEventListener("click", closeAudit);
  window.addEventListener("pagehide", closeAudit);
  $("accessReload").addEventListener("click", () => void load());
  $("accessClose").addEventListener("click", close);
  $("accessCancel").addEventListener("click", close);
  $("accessDialog").addEventListener("cancel", close);
  $("bearerToken").addEventListener("input", reset);
  $("bearerToken").addEventListener("keydown", (event) => {
    if (event.key === "Enter" && !event.isComposing && !$("accessView").hidden) void load();
  });
  $("clearToken").addEventListener("click", reset);
  window.addEventListener("pagehide", reset);
  window.accessRequests = { load, closeAudit };
})();
