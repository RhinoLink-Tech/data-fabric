(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);
  const tokenInput = $("bearerToken");
  const state = {
    current: null, draft: null, revision: "", fresh: false, token: "",
    generation: 0, operation: 0, loading: false, busy: false, uncertain: false,
    sourceNames: new Map(), filter: "", editing: null, scopes: { read: [], metadata: [] },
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
      (source.rules === undefined || (Array.isArray(source.rules) && source.rules.every(supportedRule))));
  }
  function safeError(status, code) {
    if (status === 401 || status === 403) return "当前身份无权管理策略，请使用有效的管理员令牌。";
    if (status === 404 || code === "TABLE_POLICY_UNAVAILABLE") return "当前服务未提供策略管理接口，请确认已启用表列权限并检查部署版本。";
    if (status === 409 || code === "TABLE_POLICY_REVISION_CONFLICT") return "策略已被其他管理员更新。草稿仍在本页，请复制需要的内容后重新读取最新版本。";
    if (code === "TABLE_POLICY_INVALID" || code === "INVALID_POLICY_REQUEST") return "策略未通过服务端校验，请检查授权对象、表和字段配置。";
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
    const policy = tab === "policy";
    $("sourcesView").hidden = policy; $("policyView").hidden = !policy;
    for (const [id, selected] of [["sourcesTab", !policy], ["policyTab", policy]]) {
      const el = $(id);
      el.classList.toggle("is-active", selected);
      el.setAttribute("aria-selected", String(selected));
      el.tabIndex = selected ? 0 : -1;
    }
    $text("pageEyebrow", policy ? "ACCESS CONTROL" : "CONNECTIONS");
    $text("pageTitle", policy ? "权限管理" : "数据源管理");
    $text("pageDescription", policy ? "配置用户和租户的数据访问范围，检查并发布表列策略。" : "在一个页面维护连接配置，并通过 Data Fabric 现有管理 API 执行变更。");
    if (focus) $(policy ? "policyTab" : "sourcesTab").focus();
    if (policy && !state.current && currentToken()) void loadPolicy(false);
  }
  function clearDraftFields() {
    state.scopes = { read: [], metadata: [] }; state.editing = null; state.preview = "";
    $("policyReadScopes").replaceChildren(); $("policyMetadataScopes").replaceChildren();
    for (const id of ["policySourceID", "policyUserID", "policyTenantID", "policyBefore", "policyAfter"]) $(id).value = "";
    $text("policyPreviewSummary", "");
    formError(""); previewError("");
  }
  function clearState() {
    state.generation++; state.operation++; state.historyRequest = null;
    state.current = null; state.draft = null; state.revision = ""; state.fresh = false;
    state.token = ""; state.loading = false; state.busy = false; state.uncertain = false;
    state.sourceNames.clear(); state.filter = ""; state.editing = null; state.preview = "";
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
      for (const [index, rule] of (source.rules || []).entries()) result.push({ sourceID, source, rule, index });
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
      if (rule.user_id) subject.appendChild(create("span", "policy-rule-subject", "用户 · " + rule.user_id));
      if (rule.tenant_id) subject.appendChild(create("span", "policy-rule-subject", "租户 · " + rule.tenant_id));
      if (!rule.user_id && !rule.tenant_id) subject.textContent = "未指定";
      row.appendChild(subject);
      const read = create("td"); appendScopes(read, rule.read); row.appendChild(read);
      const metadata = create("td"); appendScopes(metadata, rule.metadata); row.appendChild(metadata);
      const actions = create("td"); const group = create("div", "row-actions");
      group.appendChild(button("修改", "quiet", () => openRule(sourceID, index), "修改 " + sourceID + " 的规则"));
      group.appendChild(button("删除", "quiet danger", () => removeRule(sourceID, index), "删除 " + sourceID + " 的规则"));
      actions.appendChild(group); row.appendChild(actions); $("policyRows").appendChild(row);
    });
  }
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
      state.sourceNames.clear(); $("policySourceOptions").replaceChildren();
      for (const source of rows) {
        if (!source || typeof source.id !== "string") continue;
        state.sourceNames.set(source.id, String(source.name || source.id));
        const option = create("option"); option.value = source.id; option.label = String(source.name || source.id);
        $("policySourceOptions").appendChild(option);
      }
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
      state.current = clone(result.policy); state.draft = clone(result.policy); state.revision = revision;
      state.fresh = result.status.fresh === true; state.loading = false;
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
    const rule = source && source.rules && source.rules[index];
    if (editing && !rule) { notice("该规则已变化，请重新读取策略。", "error"); return; }
    state.editing = editing ? { sourceID, index } : null;
    state.scopes = { read: [], metadata: [] };
    $("policyReadScopes").replaceChildren(); $("policyMetadataScopes").replaceChildren();
    $("policySourceID").value = editing ? sourceID : state.filter;
    $("policyUserID").value = editing ? (rule.user_id || "") : "";
    $("policyTenantID").value = editing ? (rule.tenant_id || "") : "";
    $text("policyRuleTitle", editing ? "修改权限规则" : "添加权限规则");
    for (const kind of ["read", "metadata"]) for (const scope of (editing && rule[kind]) || []) addScope(kind, scope);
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
    let read, metadata;
    try { read = collectScopes("read"); metadata = collectScopes("metadata"); }
    catch (error) { formError(error.message); return; }
    if (!read.length && !metadata.length) { formError("请至少添加一个读取范围或结构查看范围。"); return; }
    const policy = clone(state.draft); if (!policy.data_sources) policy.data_sources = {};
    let rule = {};
    if (state.editing) {
      const existing = sourceMap(policy)[state.editing.sourceID];
      if (!existing || !Array.isArray(existing.rules) || !existing.rules[state.editing.index]) { formError("该规则已变化，请重新读取。"); return; }
      rule = existing.rules.splice(state.editing.index, 1)[0];
    }
    if (user.trim()) rule.user_id = user; else delete rule.user_id;
    if (tenant.trim()) rule.tenant_id = tenant; else delete rule.tenant_id;
    if (read.length) rule.read = read; else delete rule.read;
    if (metadata.length) rule.metadata = metadata; else delete rule.metadata;
    if (!own(policy.data_sources, sourceID)) setOwn(policy.data_sources, sourceID, { rules: [] });
    const target = policy.data_sources[sourceID];
    if (!Array.isArray(target.rules)) target.rules = [];
    if (state.editing && sourceID === state.editing.sourceID) target.rules.splice(state.editing.index, 0, rule);
    else target.rules.push(rule);
    state.draft = policy; state.operation++; $("policyRuleDialog").close();
    notice("修改已保存到草稿，校验并发布后才会生效。"); render();
  }
  function removeRule(sourceID, index) {
    if (!usable()) return;
    if (!window.confirm("将此规则从草稿中移除？发布前不会改变当前权限。")) return;
    const policy = clone(state.draft);
    if (!sourceMap(policy)[sourceID] || !Array.isArray(policy.data_sources[sourceID].rules) || !policy.data_sources[sourceID].rules[index]) {
      notice("该规则已变化，请重新读取策略。", "error"); return;
    }
    policy.data_sources[sourceID].rules.splice(index, 1);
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
      $text("policyPreviewSummary", "基于版本 " + revision + " 校验通过。发布后将创建新版本。");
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
    const policy = event.key === "End" || (event.key !== "Home" && event.currentTarget.id === "sourcesTab");
    showView(policy ? "policy" : "sources", true);
  }
  $("sourcesTab").addEventListener("click", () => showView("sources"));
  $("policyTab").addEventListener("click", () => showView("policy"));
  $("policyFilter").addEventListener("change", () => { state.filter = $("policyFilter").value; render(); });
  window.addEventListener("data-fabric:source-policy", (event) => {
    const sourceID = event && event.detail && event.detail.id;
    if (typeof sourceID !== "string" || !sourceID) return;
    state.filter = sourceID;
    showView("policy");
    if (state.current) render();
    else if (!currentToken()) notice("请先填写管理员令牌，再读取该数据源的策略。");
  });
  for (const id of ["sourcesTab", "policyTab"]) $(id).addEventListener("keydown", keyboardTabs);
  $("policyReload").addEventListener("click", () => { void loadPolicy(true); });
  $("policyHistoryReload").addEventListener("click", () => { void loadHistory(state.generation, state.token); });
  $("policyAdd").addEventListener("click", () => openRule());
  $("policyEmptyAdd").addEventListener("click", () => openRule());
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
