(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);
  const tokenInput = $("bearerToken");
  const state = {
    current: null, draft: null, revision: "", fresh: false, token: "",
    generation: 0, operation: 0, loading: false, busy: false, uncertain: false,
    canPreview: false, canApprove: false, sourceNames: new Map(), sourceTypes: new Map(), rowSources: [], filters: [], filter: "", editing: null, scopes: { read: [], metadata: [] },
    preview: "", previewGeneration: 0, historyRequest: null,
  };
  const clone = (value) => JSON.parse(JSON.stringify(value));
  const own = (value, key) => Object.prototype.hasOwnProperty.call(value, key);
  const currentToken = () => tokenInput.value.trim();
  const $text = (id, value) => { $(id).textContent = value; };
  const changed = () => state.current && state.draft && JSON.stringify(state.current) !== JSON.stringify(state.draft);
  const usable = () => Boolean(state.current && state.fresh && !state.loading && !state.busy && !state.uncertain && state.token === currentToken());
  const previewMatches = () => state.preview && state.previewGeneration === state.generation && JSON.stringify(state.draft) === state.preview;
  function notice(message, kind) {
    const box = $("policyNotice"); box.textContent = message || "";
    box.className = "notice" + (kind ? " " + kind : ""); box.hidden = !message;
  }
  function formError(message) { const box = $("policyRuleError"); box.textContent = message || ""; box.hidden = !message; }
  function previewError(message) { const box = $("policyPreviewError"); box.textContent = message || ""; box.hidden = !message; }
  function create(tag, className, text) {
    const element = document.createElement(tag);
    if (className) element.className = className;
    if (text !== undefined) element.textContent = text;
    return element;
  }
  function button(label, className, handler, aria) {
    const result = create("button", "button " + className, label);
    result.type = "button"; result.disabled = !usable();
    if (aria) result.setAttribute("aria-label", aria);
    result.addEventListener("click", handler);
    return result;
  }
  function setOwn(target, key, value) {
    Object.defineProperty(target, key, { value, enumerable: true, writable: true, configurable: true });
  }
  function sourceMap(policy) {
    return policy && policy.data_sources && typeof policy.data_sources === "object" && !Array.isArray(policy.data_sources) ? policy.data_sources : {};
  }
  function sourceLabel(id) { return state.sourceNames.get(id) || id; }
  function isObject(value) { return value !== null && typeof value === "object" && !Array.isArray(value); }
  const filterLabels = { tenant_id: "当前租户 ID", user_id: "当前用户 ID", fixed: "固定值" };
  function rulesOf(source) {
    if (source?.approval) return source.approval.bindings.map((b) => b.rule);
    return source && (source.row_rules?.length ? source.row_rules : source.rules) || [];
  }
  function removeEntry(source, index) {
    if (source.approval) return source.approval.bindings.splice(index, 1)[0].rule;
    return rulesOf(source).splice(index, 1)[0];
  }
  function approvalFields() {
    $("approvalFields").hidden = !$("approvalRequired").checked;
    $("approvalSponsorField").hidden = $("approvalKind").value !== "application";
  }
  function resetApproval(binding) {
    $("approvalSettings").hidden = !state.canApprove;
    $("approvalRequired").checked = Boolean(binding);
    $("approvalRequired").disabled = Boolean(binding);
    $("approvalKind").value = binding?.kind || "application";
    $("approvalReviewer").value = binding?.reviewer || "";
    $("approvalSponsor").value = binding?.sponsor || "";
    $("approvalName").value = binding?.name || "";
    $("approvalSeconds").value = String(binding?.max_seconds || 3600);
    $("approvalVersion").value = String(binding?.subject_version || 1);
    approvalFields();
  }
  function collectBinding(rule) {
    const kind = $("approvalKind").value, reviewer = $("approvalReviewer").value.trim();
    const sponsor = $("approvalSponsor").value.trim(), name = $("approvalName").value.trim();
    const seconds = Number($("approvalSeconds").value), version = Number($("approvalVersion").value);
    const key = (v) => /^[a-zA-Z0-9][a-zA-Z0-9_|@.:-]{0,254}$/.test(v);
    if (!rule.filters?.length) throw new Error("审批范围需要明确的行条件。");
    if (!key(name) || !key(reviewer) || reviewer === rule.user_id ||
      (kind === "application" && (!key(sponsor) || sponsor === reviewer || sponsor === rule.user_id))) {
      throw new Error("请填写范围标识，并分别指定授权对象、申请人和独立审批人。");
    }
    if (!Number.isSafeInteger(seconds) || seconds < 1 || seconds > 86400 || !Number.isSafeInteger(version) || version < 1) {
      throw new Error("时限为 1 至 86400 秒，主体版本为正整数。");
    }
    const b = { name, kind, reviewer, max_seconds: seconds, subject_version: version, rule };
    if (kind === "application") b.sponsor = sponsor;
    return b;
  }
  function rowHint() {
    const id = $("policySourceID").value.trim();
    const type = state.sourceTypes.get(id);
    const available = state.rowSources.length > 0;
    const unsupported = type && !state.rowSources.includes(type);
    $("policyRowSection").hidden = !available;
    $("policyAddFilter").disabled = !available || Boolean(unsupported) || state.filters.length >= 8;
    $text("policyFilterHint", unsupported ? "该数据源暂不支持行权限，无法保存行条件。" :
      "适用于 PostgreSQL 和 MySQL。请同时指定用户与租户，选择一张表并列出字段。同一数据源不能混用普通规则和行权限。");
  }
  function addFilter(value = {}) {
    if (!state.rowSources.length || state.filters.length >= 8) return;
    const node = create("div", "policy-scope policy-row-filter");
    const column = field("过滤字段", value.column, "例如 tenant_id");
    const label = create("label", "field"); label.appendChild(create("span", "", "等于"));
    const from = create("select");
    for (const [key, title] of Object.entries(filterLabels)) {
      const option = create("option", "", title); option.value = key; from.appendChild(option);
    }
    from.value = value.from || "tenant_id";
    label.appendChild(from);
    const fixed = field("固定值", value.value, "例如 east");
    const update = () => {
      fixed.label.hidden = from.value !== "fixed"; fixed.input.disabled = fixed.label.hidden;
      if (fixed.label.hidden) fixed.input.value = "";
    };
    from.addEventListener("change", update); update();
    const item = { column: column.input, from, fixed: fixed.input };
    const remove = button("移除", "quiet policy-scope-remove", () => {
      state.filters = state.filters.filter((filter) => filter !== item);
      node.remove(); rowHint();
    }, "移除此行条件");
    node.appendChild(column.label); node.appendChild(label); node.appendChild(fixed.label); node.appendChild(remove);
    state.filters.push(item); $("policyFilters").appendChild(node); rowHint();
  }
  function collectFilters(id, user, tenant, read, metadata) {
    if (!state.filters.length) return [];
    const type = state.sourceTypes.get(id);
    if (!state.rowSources.length || (type && !state.rowSources.includes(type))) throw new Error("该数据源暂不支持行权限。");
    if (!user.trim() || !tenant.trim()) throw new Error("配置行权限时请同时填写用户 ID 和租户 ID。");
    const name = (v) => typeof v === "string" && /^[a-z_][a-z0-9_]{0,62}$/.test(v);
    if (read.length !== 1 || metadata.length > 1 || !name(read[0].schema) || !name(read[0].table) ||
      [...read, ...metadata].some((s) => s.catalog || s.table !== read[0].table || s.schema !== read[0].schema ||
        !s.columns?.length || !s.columns.every(name))) {
      throw new Error("行权限需指定一个 Schema 和一张表，结构范围仅限同一张表。请明确列出字段，名称使用小写字母、数字和下划线。");
    }
    const seen = new Set();
    return state.filters.map((item) => {
      const column = item.column.value.trim(), from = item.from.value;
      if (!name(column) || seen.has(column) || !own(filterLabels, from)) throw new Error("请填写不重复的过滤字段，并选择有效的条件。");
      seen.add(column);
      if (from !== "fixed") return { column, from };
      if (!item.fixed.value.trim()) throw new Error("请填写行权限的固定值。");
      return { column, from, value: item.fixed.value };
    });
  }
  function supportedPolicy(policy) {
    if (!isObject(policy) || policy.enabled !== true || (policy.data_sources !== undefined && !isObject(policy.data_sources))) return false;
    function supportedScope(scope) {
      return isObject(scope) && typeof scope.table === "string" &&
        (scope.catalog === undefined || typeof scope.catalog === "string") &&
        (scope.schema === undefined || typeof scope.schema === "string") &&
        (scope.columns == null || (Array.isArray(scope.columns) && scope.columns.every((column) => typeof column === "string")));
    }
    function supportedRule(rule) {
      return isObject(rule) &&
        (rule.user_id === undefined || typeof rule.user_id === "string") &&
        (rule.tenant_id === undefined || typeof rule.tenant_id === "string") &&
        ["read", "metadata"].every((kind) => rule[kind] === undefined ||
          (Array.isArray(rule[kind]) && rule[kind].every(supportedScope)));
    }
    return Object.values(sourceMap(policy)).every((source) =>
      isObject(source) &&
      (source.admin_override === undefined || typeof source.admin_override === "boolean") &&
      (source.approval === undefined || (isObject(source.approval) && !source.admin_override && !source.rules?.length && !source.row_rules?.length &&
        Array.isArray(source.approval.bindings) && source.approval.bindings.every((b) => isObject(b) && supportedRule(b.rule) &&
          Array.isArray(b.rule.filters) && b.rule.filters.length > 0 && b.rule.filters.length <= 8 &&
          b.rule.filters.every((f) => isObject(f) && own(filterLabels, f.from))))) &&
      (source.rules === undefined || (Array.isArray(source.rules) && source.rules.every((r) => supportedRule(r) && r.filters === undefined))) &&
      (source.row_rules === undefined || (!source.admin_override && !source.rules?.length && Array.isArray(source.row_rules) &&
        source.row_rules.every((r) => supportedRule(r) && Array.isArray(r.filters) && r.filters.length && r.filters.length <= 8 &&
          r.filters.every((f) => isObject(f) && typeof f.column === "string" && own(filterLabels, f.from) &&
            (f.from !== "fixed" || typeof f.value === "string"))))));
  }
  function safeError(status, code) {
    if (status === 401 || status === 403) return "当前身份无权管理策略，请使用有效的管理员令牌。";
    if (status === 404 || code === "TABLE_POLICY_UNAVAILABLE") return "当前服务未提供策略管理接口，请确认已启用表列权限并检查部署版本。";
    if (status === 409 || code === "TABLE_POLICY_REVISION_CONFLICT") return "策略已被其他管理员更新。草稿仍在本页，请复制需要的内容后重新读取最新版本。";
    if (code === "TABLE_POLICY_INVALID" || code === "INVALID_POLICY_REQUEST") return "策略未通过服务端校验，请检查数据源类型、授权对象、表、字段及行条件。";
    if (code === "TABLE_POLICY_AUDIT_UNAVAILABLE") return "策略发布记录不可用，请检查服务端状态后重新读取。";
    return status ? "请求未完成（HTTP " + status + "），请检查策略服务后重试。" : "无法连接策略服务，请检查网络和服务状态。";
  }
  async function api(path, options = {}, token = state.token) {
    const headers = { Accept: "application/json" };
    const request = { method: options.method || "GET", headers, cache: "no-store", credentials: "same-origin" };
    if (token) headers.Authorization = "Bearer " + token;
    if (options.body !== undefined) { headers["Content-Type"] = "application/json"; request.body = JSON.stringify(options.body); }
    if (typeof AbortSignal !== "undefined" && typeof AbortSignal.timeout === "function") request.signal = AbortSignal.timeout(15000);
    let response;
    try { response = await fetch(path, request); }
    catch (_) { throw Object.assign(new Error(safeError(0)), { status: 0 }); }
    let payload;
    try { payload = await response.json(); } catch (_) { payload = null; }
    if (!response.ok || (payload && payload.success === false)) {
      const code = payload && (payload.code || (payload.error && payload.error.code));
      throw Object.assign(new Error(safeError(response.status, code)), { status: response.status, code });
    }
    return payload && own(payload, "data") ? payload.data : payload;
  }
  function showView(tab, focus) {
    const policy = tab === "policy", access = tab === "access";
    $("sourcesView").hidden = policy || access; $("policyView").hidden = !policy; $("accessView").hidden = !access;
    for (const [id, selected] of [["sourcesTab", !policy && !access], ["policyTab", policy], ["accessTab", access]]) {
      const el = $(id);
      el.classList.toggle("is-active", selected);
      el.setAttribute("aria-selected", String(selected));
      el.tabIndex = selected ? 0 : -1;
    }
    $text("pageEyebrow", policy ? "ACCESS CONTROL" : "CONNECTIONS");
    $text("pageTitle", policy ? "权限管理" : "数据源管理");
    $text("pageDescription", policy ? "配置用户和租户的数据访问范围，校验并发布权限策略。" : "在一个页面维护连接配置，并通过 Data Fabric 现有管理 API 执行变更。");
    if (!access) window.accessRequests?.closeAudit();
    if (access) {
      $text("pageEyebrow", "TEMPORARY ACCESS"); $text("pageTitle", "访问申请");
      $text("pageDescription", "为成员或应用申请有时限的数据访问，跟踪审批、生效和撤销状态。");
      window.accessRequests?.load();
    }
    if (focus) $(access ? "accessTab" : policy ? "policyTab" : "sourcesTab").focus();
    if (policy && !state.current && currentToken()) void loadPolicy(false);
  }
  function clearDraftFields() {
    state.scopes = { read: [], metadata: [] }; state.editing = null; state.preview = "";
    $("policyReadScopes").replaceChildren(); $("policyMetadataScopes").replaceChildren();
    $("policyFilters").replaceChildren(); state.filters = [];
    $text("policyCapabilities", "读取策略后可查看网关支持的权限。数据源访问和数据库账号权限仍需分别配置。");
    for (const id of ["policySourceID", "policyUserID", "policyTenantID", "policyBefore", "policyAfter"]) $(id).value = "";
    $text("policyPreviewSummary", "");
    formError(""); previewError("");
  }
  function clearState() {
    resetAuditGaps();
    state.generation++; state.operation++; state.historyRequest = null;
    state.current = null; state.draft = null; state.revision = ""; state.fresh = false;
    state.token = ""; state.loading = false; state.busy = false; state.uncertain = false;
    clearEffective(); state.canPreview = false; state.canApprove = false; resetApproval(); state.sourceNames.clear(); state.sourceTypes.clear(); state.rowSources = []; state.filter = ""; state.editing = null; state.preview = "";
    for (const id of ["policyRuleDialog", "policyPreviewDialog"]) if ($(id).open) $(id).close();
    clearDraftFields();
    $("policyRows").replaceChildren(); $("policyHistoryRows").replaceChildren(); $("policySourceOptions").replaceChildren();
    $("policyHistoryWrap").hidden = true; $("policyHistoryMessage").hidden = false;
    $text("policyHistoryMessage", "读取策略后可查看最近的发布记录。");
    $text("policySourceHint", "可选择当前账号能查看的数据源，也可输入已登记的数据源 ID。");
    notice(""); render();
  }
  function ruleRows(policy) {
    const result = [];
    for (const [sourceID, source] of Object.entries(sourceMap(policy))) {
      for (const [index, rule] of rulesOf(source).entries()) result.push({ sourceID, source, rule, index });
    }
    return result;
  }
  function scopeText(scope) {
    const names = [scope.catalog, scope.schema, scope.table].filter((v) => v !== undefined && v !== "");
    const columns = scope.columns == null ? "全部字段" : scope.columns.length ? scope.columns.join("、") : "无字段";
    return (names.join(" / ") || "未指定表") + " · " + columns;
  }
  function appendScopes(cell, scopes) {
    if (!Array.isArray(scopes) || !scopes.length) { cell.textContent = "无"; return; }
    for (const scope of scopes) cell.appendChild(create("span", "policy-rule-scope", scopeText(scope)));
  }
  function render() {
    const has = Boolean(state.current);
    const valid = usable();
    const dirty = Boolean(changed());
    $("policyAdd").disabled = !valid;
    $("policyEmptyAdd").disabled = !valid;
    $("policyReload").disabled = state.loading || state.busy;
    $("policyHistoryReload").disabled = !has || state.loading || state.busy || state.historyRequest !== null || state.token !== currentToken();
    $("policyStatusBar").hidden = !has;
    $("policyActions").hidden = !dirty;
    $("policyDiscard").disabled = !dirty || state.loading || state.busy;
    $("policyValidate").disabled = !dirty || !valid;
    $("policyPublish").disabled = !valid || !previewMatches();
    $("policyDraft").hidden = !dirty;
    $("policyRows").replaceChildren();
    $("policyTableWrap").hidden = true; $("policyEmpty").hidden = true; $("policyScrollHint").hidden = true;
    if (!has) {
      $text("policySummary", state.loading ? "正在读取策略…" : "请使用管理员令牌读取当前策略。");
      $("policyHint").hidden = false;
      return;
    }
    $text("policyRevision", "当前版本 " + state.revision);
    const status = $("policyFresh");
    status.textContent = state.uncertain ? "状态待确认" : state.fresh ? "读取时已同步" : "读取时未同步";
    status.className = "status-pill " + (state.fresh && !state.uncertain ? "status-active" : "status-error");
    const allRules = ruleRows(state.draft);
    const sourceIDs = new Set([...Object.keys(sourceMap(state.draft)), ...state.sourceNames.keys()]);
    if (state.filter) sourceIDs.add(state.filter);
    const filter = $("policyFilter"); filter.replaceChildren();
    const allOption = create("option", "", "全部数据源"); allOption.value = ""; filter.appendChild(allOption);
    for (const id of sourceIDs) {
      const option = create("option", "", sourceLabel(id)); option.value = id; filter.appendChild(option);
    }
    filter.value = state.filter; filter.disabled = state.loading || state.busy;
    const rules = state.filter ? allRules.filter((entry) => entry.sourceID === state.filter) : allRules;
    $text("policySummary", state.filter ? "当前数据源 " + rules.length + " 条规则 · 全部 " + allRules.length + " 条" : allRules.length + " 条规则 · " + Object.keys(sourceMap(state.draft)).length + " 个数据源");
    const override = Object.values(sourceMap(state.draft)).filter((source) => source.admin_override === true).length;
    $text("policyHint", override
      ? "有 " + override + " 个数据源启用了管理员覆盖。此页面保留该设置，不修改它。"
      : "管理员覆盖未启用。匹配规则的字段范围会合并，未匹配的表在策略开启时拒绝访问。");
    $("policyHint").hidden = false;
    if (!rules.length) {
      $text("policyEmptyTitle", state.filter ? "该数据源还没有权限规则" : "还没有权限规则");
      $text("policyEmptyText", "添加规则并发布后，符合条件的用户才能访问对应的表和字段。");
      $("policyEmpty").hidden = false; return;
    }
    $("policyTableWrap").hidden = false; $("policyScrollHint").hidden = false;
    rules.forEach(({ sourceID, source, rule, index }) => {
      const row = create("tr");
      const sourceCell = create("td");
      sourceCell.appendChild(create("span", "source-name", sourceLabel(sourceID)));
      sourceCell.appendChild(create("span", "source-detail", sourceID));
      if (source.admin_override) sourceCell.appendChild(create("span", "policy-rule-meta", "管理员覆盖已启用"));
      row.appendChild(sourceCell);
      const subject = create("td");
      if (source.approval) {
        const b = source.approval.bindings[index];
        subject.appendChild(create("span", "policy-filter-text", "需审批 · " + b.name));
        subject.appendChild(create("span", "source-detail", "审批人 " + b.reviewer + " · 最长 " + b.max_seconds + " 秒"));
      }
      if (rule.user_id) subject.appendChild(create("span", "policy-rule-subject", "用户 · " + rule.user_id));
      if (rule.tenant_id) subject.appendChild(create("span", "policy-rule-subject", "租户 · " + rule.tenant_id));
      if (!rule.user_id && !rule.tenant_id) subject.textContent = "未指定";
      row.appendChild(subject);
      const read = create("td"); appendScopes(read, rule.read);
      for (const f of rule.filters || []) {
        const value = f.from === "fixed" ? JSON.stringify(f.value) : filterLabels[f.from];
        read.appendChild(create("span", "policy-filter-text", "行条件 · " + f.column + " = " + value));
      }
      row.appendChild(read);
      const metadata = create("td"); appendScopes(metadata, rule.metadata); row.appendChild(metadata);
      const actions = create("td"); const group = create("div", "row-actions");
      group.appendChild(button("修改", "quiet", () => openRule(sourceID, index), "修改 " + sourceID + " 的规则"));
      group.appendChild(button("删除", "quiet danger", () => removeRule(sourceID, index), "删除 " + sourceID + " 的规则"));
      if (state.canPreview && !changed()) group.appendChild(button("核对权限", "quiet", () => openEffective(sourceID, rule), "核对 " + sourceID + " 的有效权限"));
      actions.appendChild(group); row.appendChild(actions); $("policyRows").appendChild(row);
    });
  }
  let previewRequest = 0, effectiveSource = "";
  function invalidateEffective() {
    previewRequest++;
    $("effectiveResult").replaceChildren(); $("effectiveResult").hidden = true;
    $("effectiveCheck").disabled = false;
  }
  function clearEffective() {
    invalidateEffective(); effectiveSource = "";
    for (const id of ["effectiveSubject", "effectiveSchema", "effectiveTable"]) $(id).value = "";
    $text("effectiveSource", "");
    if ($("effectiveDialog").open) $("effectiveDialog").close();
  }
  function openEffective(id, rule) {
    if (!usable() || changed()) return;
    invalidateEffective(); effectiveSource = id;
    const scope = rule.read?.[0] || rule.metadata?.[0] || {};
    $text("effectiveSource", "数据源 " + id + " · 已发布版本 " + state.revision);
    $("effectiveSubject").value = rule.user_id || "";
    $("effectiveSchema").value = scope.schema === "*" ? "" : scope.schema || "";
    $("effectiveTable").value = scope.table === "*" ? "" : scope.table || "";
    $("effectiveDialog").showModal();
  }
  async function checkEffective(event) {
    event.preventDefault();
    if (!usable() || !effectiveSource || changed() || $("effectiveCheck").disabled) return;
    const id = ++previewRequest, generation = state.generation;
    const payload = { sourceId: effectiveSource, subject: $("effectiveSubject").value.trim(),
      schema: $("effectiveSchema").value.trim(), table: $("effectiveTable").value.trim(),
      expectedRevision: Number(state.revision) };
    const current = () => generation === state.generation && id === previewRequest && usable() && $("effectiveDialog").open;
    const result = $("effectiveResult");
    const line = (s) => result.appendChild(create("p", "", s));
    $("effectiveCheck").disabled = true; result.hidden = false;
    result.replaceChildren(); line("正在核对已发布策略与实际字段…");
    try {
      const info = await api("/internal/table-policy/effective", { method: "POST", body: payload });
      if (!current()) return;
      if (info?.revision !== state.revision || !Array.isArray(info.read) || !Array.isArray(info.metadata)) throw new Error();
      result.replaceChildren();
      const now = Date.now();
      if (info.expiresAt && now >= info.expiresAt * 1000) { line("本次授权已到期，请重新核对。"); return; }
      line("租户 " + info.tenant + " · 命中 " + info.matchedRules + " 条规则 · " + (info.rowFiltered ? "有行限制" : "无行条件"));
      line("可读取" + (info.readAll ? "（全部列）" : "") + "　" + (info.read.join("、") || "无"));
      line("可发现" + (info.metadataAll ? "（全部列）" : "") + "　" + (info.metadata.join("、") || "无"));
      if (info.matchedRules > 1) line("多条规则合并生效，请核对是否扩大了字段范围。");
      if (info.adminOverride) line("此数据源另有管理员覆盖，本次按普通身份核对。");
      if (info.requestId) line("申请 " + info.requestId + " · 截止 " + new Date(info.expiresAt * 1000).toLocaleString("zh-CN"));
      line("核对时间 " + new Date(now).toLocaleString("zh-CN") + " · 仅反映当时的网关权限。");
    } catch (error) {
      if (!current()) return;
      result.replaceChildren();
      line(error.code === "NO_EFFECTIVE_ACCESS" ? "未核实到当前租户的有效授权，请检查对象、审批及数据源状态。" :
        error.code === "TABLE_SCOPE_UNVERIFIED" ? "无法核实表结构或过滤字段类型，请检查数据源。" :
        error.status === 409 ? "策略版本已变化，请重新读取策略。" : "当前无法核实有效权限，请稍后重新检查。");
    } finally {
      if (id === previewRequest) $("effectiveCheck").disabled = false;
    }
  }
  $("effectiveForm").addEventListener("submit", checkEffective);
  $("effectiveClose").addEventListener("click", clearEffective);
  $("effectiveDialog").addEventListener("cancel", clearEffective);
  for (const id of ["effectiveSubject", "effectiveSchema", "effectiveTable"]) $(id).addEventListener("input", invalidateEffective);
  // Access-event gaps are independent of the policy version and are read only on demand.
  const initialGapScope = $("auditGapsScope").textContent;
  const gapTransports = { rest: "REST", "mcp-http": "MCP HTTP", "mcp-stdio": "MCP stdio", other: "其他" };
  let gapRequest = null;
  function gapMessage(text, warning = false) {
    const message = $("auditGapsMessage");
    message.textContent = text;
    message.className = "policy-history-message" + (warning ? " gap-warning" : "");
    message.hidden = !text;
  }
  function clearGapResults() {
    $("auditGapsRows").replaceChildren();
    $("auditGapsWrap").hidden = true;
    $text("auditGapsScope", initialGapScope);
  }
  function resetAuditGaps() {
    gapRequest = null;
    $("auditGaps").open = false;
    $("auditGapsReload").disabled = false;
    $text("auditGapsReload", "查看缺口");
    clearGapResults();
    gapMessage("");
  }
  function gapTime(value) {
    if (typeof value !== "string" || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(value)) {
      throw new Error("invalid timestamp");
    }
    return new Date(value).toISOString().slice(0, 19).replace("T", " ");
  }
  function gapRow(gap) {
    if (!isObject(gap) || typeof gap.transport !== "string" || !own(gapTransports, gap.transport) ||
        !Number.isSafeInteger(gap.failedWrites) || gap.failedWrites < 1) throw new Error("invalid gap");
    const row = create("tr");
    for (const value of [gapTransports[gap.transport], String(gap.failedWrites), gapTime(gap.firstFailureAt), gapTime(gap.lastFailureAt)]) {
      row.appendChild(create("td", "", value));
    }
    const recovered = create("td");
    if (gap.recoveredAt === null) recovered.appendChild(create("span", "status-pill status-error", "尚未观测到恢复"));
    else recovered.textContent = gapTime(gap.recoveredAt);
    row.appendChild(recovered);
    return row;
  }
  async function loadAuditGaps() {
    const token = currentToken();
    if (gapRequest || !$("auditGaps").open) return;
    clearGapResults();
    if (!token) return gapMessage("请先填写全局管理员令牌。", true);
    const request = Symbol("auditGaps");
    gapRequest = request;
    $("auditGapsReload").disabled = true;
    gapMessage("正在读取审计写入缺口…");
    const current = () => request === gapRequest && currentToken() === token && $("auditGaps").open;
    try {
      const page = await api("/api/v1/audit/gaps", {}, token);
      if (!current()) return;
      if (!page || !Array.isArray(page.gaps) || page.gaps.length > 50 || typeof page.truncated !== "boolean" ||
          !Number.isSafeInteger(page.retentionDays) || page.retentionDays < 1) throw new Error("invalid gap page");
      const rows = page.gaps.map(gapRow);
      $("auditGapsRows").replaceChildren(...rows);
      $("auditGapsWrap").hidden = !rows.length;
      $text("auditGapsScope", "最近 " + page.retentionDays + " 天内本节点观测到的缺口和已保存的缺口，最多 50 条。时间均为 UTC。");
      $text("auditGapsReload", "刷新缺口");
      if (page.truncated) gapMessage("仅显示最近 " + rows.length + " 条，仍有更早的缺口未显示。", true);
      else gapMessage(rows.length ? "共发现 " + rows.length + " 条写入缺口。" : "当前范围内未发现审计写入缺口。");
    } catch (error) {
      if (!current()) return;
      const message = { 401: "令牌无效或已过期，请重新填写。", 403: "仅全局管理员可查看审计写入缺口。",
        404: "当前服务未开放审计缺口查询。", 503: "审计服务暂不可用，请稍后重试。" };
      gapMessage(message[error.status] || "暂时无法读取审计写入缺口，请稍后重试。", true);
    } finally {
      if (gapRequest === request) {
        gapRequest = null;
        $("auditGapsReload").disabled = false;
      }
    }
  }
  $("auditGapsReload").addEventListener("click", loadAuditGaps);
  $("auditGaps").addEventListener("toggle", () => { if (!$("auditGaps").open) resetAuditGaps(); });
  async function loadHistory(generation, token) {
    if (!state.current || token !== currentToken()) return;
    // Refreshes can overlap within one generation. Only the newest owns this view.
    const request = Symbol("history");
    state.historyRequest = request;
    const isCurrent = () => request === state.historyRequest && generation === state.generation && token === currentToken();
    $("policyHistoryReload").disabled = true;
    try {
      const result = await api("/internal/table-policy/publications?limit=20", {}, token);
      if (!isCurrent()) return;
      if (!result || !Array.isArray(result.publications)) throw new Error("bad response");
      const rows = $("policyHistoryRows"); rows.replaceChildren();
      for (const record of result.publications) {
        const row = create("tr");
        const date = record.createdAt ? new Date(record.createdAt) : null;
        const values = [record.revision, record.publishedBy, ({ activated: "已发布", conflict: "版本冲突", rejected: "已拒绝" })[record.outcome] || record.outcome,
          date && !Number.isNaN(date.getTime()) ? new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "short" }).format(date) : "—"];
        values.forEach((value) => row.appendChild(create("td", "", value == null || value === "" ? "—" : String(value))));
        rows.appendChild(row);
      }
      $("policyHistoryWrap").hidden = !result.publications.length;
      $("policyHistoryMessage").hidden = Boolean(result.publications.length);
      $text("policyHistoryMessage", "暂无发布记录。");
    } catch (_) {
      if (!isCurrent()) return;
      $("policyHistoryWrap").hidden = true; $("policyHistoryMessage").hidden = false;
      $text("policyHistoryMessage", "暂时无法读取发布记录，请检查管理员权限和服务状态。");
    } finally { if (isCurrent()) { state.historyRequest = null; render(); } }
  }
  async function loadSources(generation, token) {
    try {
      const result = await api("/api/v1/datasources?limit=100&offset=0", {}, token);
      if (generation !== state.generation || token !== currentToken()) return;
      const rows = Array.isArray(result && result.dataSources) ? result.dataSources : [];
      state.sourceNames.clear(); state.sourceTypes.clear(); $("policySourceOptions").replaceChildren();
      for (const source of rows) {
        if (!source || typeof source.id !== "string") continue;
        state.sourceNames.set(source.id, String(source.name || source.id));
        if (source.type) state.sourceTypes.set(source.id, source.type);
        const option = create("option"); option.value = source.id; option.label = String(source.name || source.id);
        $("policySourceOptions").appendChild(option);
      }
      if ($("policyRuleDialog").open) rowHint();
      $text("policySourceHint", Number(result.total) > rows.length
        ? "这里只列出前 100 个数据源，其他已登记的数据源可以填写 ID。"
        : "可选择当前账号能查看的数据源，也可输入已登记的数据源 ID。");
      render();
    } catch (_) { /* Source names are optional; policy IDs remain visible and editable. */ }
  }
  async function loadPolicy(confirmDiscard) {
    if (state.loading || state.busy) return;
    if (confirmDiscard && changed() && !window.confirm("重新读取会放弃当前未发布的草稿。确定继续吗？")) return;
    const token = currentToken();
    if (!token) { notice("请先填写管理员 Bearer JWT，再读取策略。", "error"); return; }
    state.generation++; state.operation++; state.historyRequest = null;
    const generation = state.generation;
    state.current = null; state.draft = null; state.revision = ""; state.fresh = false;
    state.uncertain = false; state.sourceNames.clear(); state.token = token; state.loading = true;
    clearDraftFields();
    $("policyHistoryRows").replaceChildren(); $("policyHistoryWrap").hidden = true; $("policyHistoryMessage").hidden = false;
    $text("policyHistoryMessage", "读取策略后可查看最近的发布记录。");
    notice(""); render();
    try {
      const result = await api("/internal/table-policy", {}, token);
      if (generation !== state.generation || token !== currentToken()) return;
      const revision = result && result.status && String(result.status.revision || "");
      if (!/^[1-9][0-9]*$/.test(revision) || !Number.isSafeInteger(Number(revision)) || !supportedPolicy(result.policy)) {
        throw new Error("当前策略格式或版本无法在此页面安全编辑，请使用兼容的管理工具。");
      }
      state.canPreview = result.effectivePreview === true;
      state.canApprove = result.accessApprovals === true;
      if (!state.canApprove && Object.values(sourceMap(result.policy)).some((s) => s.approval)) {
        throw new Error("当前节点未启用临时审批，已停止编辑。");
      }
      state.rowSources = Array.isArray(result.rowFilterSources) ? result.rowFilterSources : [];
      if (!state.rowSources.length && Object.values(sourceMap(result.policy)).some((s) => s.row_rules?.length)) {
        throw new Error("当前服务无法编辑行权限，请检查后端版本。");
      }
      state.current = clone(result.policy); state.draft = clone(result.policy); state.revision = revision;
      state.fresh = result.status.fresh === true; state.loading = false;
      $text("policyCapabilities", state.rowSources.length
        ? "网关支持表、列权限。PostgreSQL 和 MySQL 可对单表查询增加行条件。数据源访问和数据库账号权限仍需分别配置。"
        : "当前网关支持表和列权限。数据源访问和数据库账号权限仍需分别配置。");
      if (!state.fresh) notice("当前节点的策略尚未同步，已暂停修改和发布。请检查服务状态后重新读取。", "error");
      render();
      void loadSources(generation, token);
      void loadHistory(generation, token);
    } catch (error) {
      if (generation !== state.generation || token !== currentToken()) return;
      state.current = null; state.draft = null; state.loading = false;
      notice(error.message || "无法读取策略，请检查服务状态。", "error"); render();
    }
  }
  function field(labelText, value, placeholder) {
    const label = create("label", "field"); label.appendChild(create("span", "", labelText));
    const input = create("input"); input.type = "text"; input.autocomplete = "off"; input.value = value == null ? "" : value;
    if (placeholder) input.placeholder = placeholder;
    label.appendChild(input); return { label, input };
  }
  function addScope(kind, value) {
    const scope = value || {};
    const node = create("div", "policy-scope");
    const grid = create("div", "policy-scope-grid");
    const catalog = field("目录", scope.catalog, "可选");
    const schema = field("Schema", scope.schema, "例如 public");
    const table = field("表 *", scope.table, "例如 orders");
    grid.appendChild(catalog.label); grid.appendChild(schema.label); grid.appendChild(table.label);
    const remove = create("button", "button quiet danger policy-scope-remove", "移除");
    remove.type = "button"; remove.setAttribute("aria-label", "移除此表范围");
    grid.appendChild(remove); node.appendChild(grid);
    const second = create("div", "policy-scope-columns");
    const modeLabel = create("label", "field"); modeLabel.appendChild(create("span", "", "字段范围"));
    const mode = create("select");
    for (const [key, label] of [["selected", "指定字段"], ["all", "全部字段"], ["none", "不允许任何字段"]]) {
      const option = create("option", "", label); option.value = key; mode.appendChild(option);
    }
    mode.value = scope.columns == null && value ? "all" : Array.isArray(scope.columns) && scope.columns.length === 0 ? "none" : "selected";
    modeLabel.appendChild(mode); second.appendChild(modeLabel);
    const columnsLabel = create("label", "field"); columnsLabel.appendChild(create("span", "", "字段名，每行一个"));
    const columns = create("textarea"); columns.rows = 2; columns.spellcheck = false;
    columns.placeholder = "例如：order_id\nstatus";
    columns.value = Array.isArray(scope.columns) ? scope.columns.join("\n") : "";
    columnsLabel.appendChild(columns); second.appendChild(columnsLabel); node.appendChild(second);
    const updateMode = () => { columns.disabled = mode.value !== "selected"; columnsLabel.hidden = mode.value !== "selected"; };
    mode.addEventListener("change", updateMode); updateMode();
    const item = { node, catalog: catalog.input, schema: schema.input, table: table.input, mode, columns, original: clone(scope) };
    remove.addEventListener("click", () => {
      state.scopes[kind] = state.scopes[kind].filter((entry) => entry !== item);
      node.remove();
    });
    state.scopes[kind].push(item);
    $(kind === "read" ? "policyReadScopes" : "policyMetadataScopes").appendChild(node);
  }
  function openRule(sourceID, index) {
    if (!usable()) return;
    const editing = sourceID !== undefined;
    const source = editing ? sourceMap(state.draft)[sourceID] : null;
    const rule = rulesOf(source)[index];
    if (editing && !rule) { notice("该规则已变化，请重新读取策略。", "error"); return; }
    state.editing = editing ? { sourceID, index } : null;
    state.scopes = { read: [], metadata: [] };
    $("policyReadScopes").replaceChildren(); $("policyMetadataScopes").replaceChildren();
    $("policyFilters").replaceChildren(); state.filters = [];
    $("policySourceID").value = editing ? sourceID : state.filter;
    $("policyUserID").value = editing ? (rule.user_id || "") : "";
    $("policyTenantID").value = editing ? (rule.tenant_id || "") : "";
    $text("policyRuleTitle", editing ? "修改权限规则" : "添加权限规则");
    for (const kind of ["read", "metadata"]) for (const scope of (editing && rule[kind]) || []) addScope(kind, scope);
    resetApproval(source?.approval?.bindings[index]);
    for (const f of rule?.filters || []) addFilter(f);
    rowHint();
    formError(""); $("policyRuleDialog").showModal(); $("policySourceID").focus();
  }
  function collectScopes(kind) {
    return state.scopes[kind].map((item) => {
      const result = clone(item.original);
      if (!item.table.value.trim()) throw new Error("请填写每个表范围的表名。");
      for (const [key, value] of [["catalog", item.catalog.value], ["schema", item.schema.value]]) {
        if (value === "") delete result[key]; else result[key] = value;
      }
      result.table = item.table.value;
      if (item.mode.value === "all") result.columns = null;
      else if (item.mode.value === "none") result.columns = [];
      else if (item.mode.value === "selected") {
        const values = item.columns.value.split("\n");
        if (!values.length || values.some((v) => !v.trim() || v === "*" || v.includes("\r")) || new Set(values).size !== values.length) {
          throw new Error("指定字段时请每行填写一个不重复的字段名，不能留空或填写 *。");
        }
        result.columns = values;
      } else throw new Error("请选择有效的字段范围。");
      return result;
    });
  }
  function saveRule(event) {
    event.preventDefault(); if (!usable()) { formError("策略状态已变化，请重新读取。"); return; }
    const sourceID = $("policySourceID").value.trim();
    const user = $("policyUserID").value; const tenant = $("policyTenantID").value;
    if (!sourceID || (!user.trim() && !tenant.trim())) { formError("请填写数据源 ID，以及用户 ID 或租户 ID。"); return; }
    let read, metadata, filters;
    try {
      read = collectScopes("read"); metadata = collectScopes("metadata");
      filters = collectFilters(sourceID, user, tenant, read, metadata);
    }
    catch (error) { formError(error.message); return; }
    if (!read.length && !metadata.length) { formError("请至少添加一个读取范围或结构查看范围。"); return; }
    const policy = clone(state.draft); if (!policy.data_sources) policy.data_sources = {};
    let rule = {};
    if (state.editing) {
      const existing = sourceMap(policy)[state.editing.sourceID];
      if (!rulesOf(existing)[state.editing.index]) { formError("该规则已变化，请重新读取。"); return; }
      if (existing.approval && (!state.canApprove || !$("approvalRequired").checked || sourceID !== state.editing.sourceID)) {
        formError("已有审批范围不能转换为直接授权或移到其他数据源。"); return;
      }
      rule = removeEntry(existing, state.editing.index);
      if (rule.filters && !filters.length) { formError("不能直接取消已有行权限。如需撤销，请移除整条规则。"); return; }
    }
    if (user.trim()) rule.user_id = user; else delete rule.user_id;
    if (tenant.trim()) rule.tenant_id = tenant; else delete rule.tenant_id;
    if (read.length) rule.read = read; else delete rule.read;
    if (metadata.length) rule.metadata = metadata; else delete rule.metadata;
    if (!own(policy.data_sources, sourceID)) setOwn(policy.data_sources, sourceID, { rules: [] });
    const target = policy.data_sources[sourceID];
    if (state.canApprove && $("approvalRequired").checked) {
      if (target.rules?.length || target.row_rules?.length || target.admin_override) {
        formError("审批需要独立的数据源。请先撤销已有直接授权并等待策略同步。"); return;
      }
      rule.filters = filters;
      let binding;
      try { binding = collectBinding(rule); } catch (error) { formError(error.message); return; }
      if (!target.approval) target.approval = { bindings: [] };
      const bindings = target.approval.bindings;
      if (bindings.some((b) => b.rule.user_id === user && b.rule.tenant_id === tenant)) {
        formError("该身份在此数据源已有审批范围，请编辑原规则。"); return;
      }
      delete target.rules; delete target.row_rules;
      bindings.splice(state.editing?.sourceID === sourceID ? state.editing.index : bindings.length, 0, binding);
    } else {
      if (target.approval) { formError("此数据源已要求审批，请启用审批并填写申请范围。"); return; }
      const key = filters.length ? "row_rules" : "rules";
      if (filters.length && (target.admin_override || target.rules?.length) || !filters.length && target.row_rules?.length) {
        formError("该数据源不能混用行权限与普通授权或管理员覆盖。请先处理已有规则。"); return;
      }
      if (filters.length) {
        if (target.row_rules?.some((r) => r.user_id === user && r.tenant_id === tenant &&
          r.read?.[0]?.table === read[0].table && r.read[0].schema === read[0].schema)) {
          formError("该用户和租户在此表上已有行权限，请修改已有规则。"); return;
        }
        rule.filters = filters;
        delete target.rules;
      } else delete target.row_rules;
      if (!Array.isArray(target[key])) target[key] = [];
      if (state.editing && sourceID === state.editing.sourceID) target[key].splice(state.editing.index, 0, rule);
      else target[key].push(rule);
    }
    state.draft = policy; state.operation++; $("policyRuleDialog").close();
    notice("修改已保存到草稿，校验并发布后才会生效。"); render();
  }
  function removeRule(sourceID, index) {
    if (!usable()) return;
    if (!window.confirm("将此规则从草稿中移除？发布前不会改变当前权限。")) return;
    const policy = clone(state.draft);
    if (!rulesOf(sourceMap(policy)[sourceID])[index]) {
      notice("该规则已变化，请重新读取策略。", "error"); return;
    }
    removeEntry(policy.data_sources[sourceID], index);
    state.draft = policy; state.operation++; notice("规则已从草稿移除，发布前不会生效。"); render();
  }
  async function validateDraft() {
    if (!usable() || !changed()) return;
    const token = state.token; const generation = state.generation; const operation = ++state.operation;
    const draft = JSON.stringify(state.draft); const revision = state.revision;
    state.busy = true; render(); notice("");
    try {
      const latest = await api("/internal/table-policy", {}, token);
      if (generation !== state.generation || operation !== state.operation || token !== currentToken()) return;
      if (!latest || !latest.status || latest.status.fresh !== true || String(latest.status.revision) !== revision || !supportedPolicy(latest.policy)) {
        state.uncertain = true; throw new Error("策略版本或同步状态已变化，请保留草稿内容并重新读取。");
      }
      const result = await api("/internal/table-policy/validate", { method: "POST", body: { policy: JSON.parse(draft) } }, token);
      if (generation !== state.generation || operation !== state.operation || token !== currentToken()) return;
      if (!result || result.valid !== true || String(result.expectedRevision) !== revision) {
        state.uncertain = true; throw new Error("策略版本已变化，请保留草稿内容并重新读取。");
      }
      state.preview = draft; state.previewGeneration = generation;
      const protectedCount = ruleRows(state.draft).filter(({ rule }) => rule.filters?.length).length;
      $text("policyPreviewSummary", "基于版本 " + revision + " 校验通过。草稿有 " + protectedCount + " 条行权限规则，发布后将创建新版本。");
      $("policyBefore").value = JSON.stringify(state.current, null, 2);
      $("policyAfter").value = JSON.stringify(state.draft, null, 2);
      previewError(""); $("policyPreviewDialog").showModal();
    } catch (error) {
      if (generation === state.generation && operation === state.operation) notice(error.message || "策略校验失败。", "error");
    } finally { if (generation === state.generation && operation === state.operation) { state.busy = false; render(); } }
  }
  async function publishDraft() {
    if (!usable() || !previewMatches()) {
      previewError("草稿或登录状态已变化，请重新校验。"); return;
    }
    const token = state.token; const generation = state.generation; const operation = ++state.operation;
    const revision = state.revision; const draft = state.preview;
    state.busy = true; render(); previewError("");
    try {
      const latest = await api("/internal/table-policy", {}, token);
      if (generation !== state.generation || operation !== state.operation || token !== currentToken()) return;
      if (!latest || !latest.status || latest.status.fresh !== true || String(latest.status.revision) !== revision || !supportedPolicy(latest.policy)) {
        state.uncertain = true; throw new Error("策略版本或同步状态已变化。");
      }
      const result = await api("/internal/table-policy/publish", {
        method: "POST", body: { expectedRevision: Number(revision), policy: JSON.parse(draft) },
      }, token);
      if (generation !== state.generation || operation !== state.operation || token !== currentToken()) return;
      if (!result || result.outcome !== "activated" || result.auditRecorded !== true || !/^[1-9][0-9]*$/.test(String(result.revision || ""))) {
        state.uncertain = true; throw new Error("发布结果无法确认，请重新读取策略后检查版本。");
      }
      $("policyPreviewDialog").close(); state.current = null; state.draft = null; state.busy = false;
      await loadPolicy(false);
      if (generation + 1 === state.generation && token === currentToken()) {
        notice(state.current ? "策略已发布，当前节点版本为 " + state.revision + "。请在各服务节点确认同步状态。" : "发布已返回成功，但未能读取最新策略，请重新读取。", state.current ? "success" : "error");
      }
    } catch (error) {
      if (generation !== state.generation || operation !== state.operation) return;
      state.uncertain = true;
      previewError((error.message || "发布结果无法确认。") + " 请复制草稿后重新读取，确认最新版本再操作。");
    } finally {
      if (generation === state.generation && operation === state.operation) { state.busy = false; render(); }
    }
  }
  function keyboardTabs(event) {
    if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
    event.preventDefault();
    const tabs = ["sources", "policy", "access"];
    const index = tabs.findIndex((name) => name + "Tab" === event.currentTarget.id);
    const next = event.key === "Home" ? 0 : event.key === "End" ? 2 : (index + (event.key === "ArrowRight" ? 1 : 2)) % 3;
    showView(tabs[next], true);
  }
  $("sourcesTab").addEventListener("click", () => showView("sources"));
  $("policyTab").addEventListener("click", () => showView("policy"));
  $("accessTab").addEventListener("click", () => showView("access"));
  $("approvalKind").addEventListener("change", approvalFields);
  $("approvalRequired").addEventListener("change", approvalFields);
  $("policyFilter").addEventListener("change", () => { state.filter = $("policyFilter").value; render(); });
  window.addEventListener("data-fabric:source-policy", (event) => {
    const sourceID = event && event.detail && event.detail.id;
    if (typeof sourceID !== "string" || !sourceID) return;
    state.filter = sourceID;
    showView("policy");
    if (state.current) render();
    else if (!currentToken()) notice("请先填写管理员令牌，再读取该数据源的策略。");
  });
  for (const id of ["sourcesTab", "policyTab", "accessTab"]) $(id).addEventListener("keydown", keyboardTabs);
  $("policyReload").addEventListener("click", () => { void loadPolicy(true); });
  $("policyHistoryReload").addEventListener("click", () => { void loadHistory(state.generation, state.token); });
  $("policyAdd").addEventListener("click", () => openRule());
  $("policyEmptyAdd").addEventListener("click", () => openRule());
  $("policyAddFilter").addEventListener("click", () => addFilter());
  $("policySourceID").addEventListener("input", rowHint);
  $("policyAddRead").addEventListener("click", () => addScope("read"));
  $("policyAddMetadata").addEventListener("click", () => addScope("metadata"));
  $("policyRuleForm").addEventListener("submit", saveRule);
  $("policyRuleClose").addEventListener("click", () => $("policyRuleDialog").close());
  $("policyRuleCancel").addEventListener("click", () => $("policyRuleDialog").close());
  $("policyDiscard").addEventListener("click", () => {
    if (!changed() || state.busy || !window.confirm("放弃所有未发布的草稿修改？")) return;
    state.draft = clone(state.current); state.operation++; notice("已放弃草稿。"); render();
  });
  $("policyValidate").addEventListener("click", () => { void validateDraft(); });
  $("policyPreviewClose").addEventListener("click", () => $("policyPreviewDialog").close());
  $("policyPreviewCancel").addEventListener("click", () => $("policyPreviewDialog").close());
  $("policyPublish").addEventListener("click", () => { void publishDraft(); });
  tokenInput.addEventListener("input", clearState);
  tokenInput.addEventListener("keydown", (event) => {
    if (event.key === "Enter" && !event.isComposing && !$("policyView").hidden) void loadPolicy(true);
  });
  $("clearToken").addEventListener("click", clearState);
  window.addEventListener("pagehide", clearState);
  render();
})();
