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
  async function request(path, body, bearer) {
    const headers = { Authorization: "Bearer " + bearer, Accept: "application/json" };
    const options = { method: body ? "POST" : "GET", headers, cache: "no-store", credentials: "same-origin" };
    if (body) { headers["Content-Type"] = "application/json"; options.body = JSON.stringify(body); }
    if (typeof AbortSignal !== "undefined" && AbortSignal.timeout) options.signal = AbortSignal.timeout(15000);
    const response = await fetch("/api/v1/access-requests" + path, options);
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
  window.accessRequests = { load };
})();
