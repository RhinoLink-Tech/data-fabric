(() => {
  'use strict';
  const el = (id) => document.getElementById(id);
  const form = el('form');
  const fields = form.elements;
  const updateMatch = location.pathname.match(/^\/onboarding\/flows\/([A-Za-z0-9_-]{43})\/update\/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\/?$/);
  const flowMatch = updateMatch || location.pathname.match(/^\/onboarding\/flows\/([A-Za-z0-9_-]{43})\/?$/);
  const update = !!updateMatch;
  const returnKey = 'df-update-return';
  try {
    if (update && typeof sessionStorage !== 'undefined') sessionStorage.setItem(returnKey, location.pathname);
    else if (flowMatch && typeof sessionStorage !== 'undefined') {
      const back = sessionStorage.getItem(returnKey) || '';
      const m = back.match(/^\/onboarding\/flows\/([A-Za-z0-9_-]{43})\/update\/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\/?$/);
      if (m && m[1] === flowMatch[1]) { sessionStorage.removeItem(returnKey); location.replace(back); return; }
    }
  } catch (_) { /* storage may be disabled */ }
  let suggestPort = () => {};
  fields.type.addEventListener('change', () => {
    el('tidb-note').hidden = !['tidb', 'clickhouse'].includes(fields.type.value);
    suggestPort();
  });
  let tlsChanged = false;
  if (update) {
    fields.name.required = false; fields.name.value = ''; fields.name.disabled = true;
    fields.ssl.indeterminate = true; el('update-tls-note').hidden = false;
    fields.ssl.addEventListener('change', () => { tlsChanged = true; fields.ssl.indeterminate = false; });
    fields.tlsCA.addEventListener('change', () => { tlsChanged = true; });
  } else {
    fields.ssl.checked = true;
    let suggestedPort = '';
    suggestPort = () => {
      if (fields.port.value && fields.port.value !== suggestedPort) return;
      const defaults = {postgresql: 5432, mysql: 3306, mariadb: 3306, tidb: 4000, clickhouse: 9440, opengauss: 5432, gaussdb_postgres: 8000, kingbasees: 54321, oscar: 2003, oceanbase_mysql: 2881, tdsql: 3306, gbase_8t: 9088};
      suggestedPort = defaults[fields.type.value] ? String(defaults[fields.type.value]) : '';
      fields.port.value = suggestedPort;
    };
    fields.ssl.addEventListener('change', suggestPort);
  }
  let csrf = '';
  const message = (id, text) => { const node = el(id); node.textContent = text; node.hidden = !text; };
  function fail(text) { message('loading', ''); message('error', text); }
  async function request(path, options = {}) {
    const headers = {'Accept':'application/json'};
    if (options.method === 'POST') { headers['Content-Type'] = 'application/json'; headers['X-CSRF-Token'] = csrf; }
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), options.method === 'POST' ? 30000 : 10000);
    try {
      return await fetch(path, {...options, headers, credentials:'same-origin', cache:'no-store', redirect:'error', referrerPolicy:'no-referrer', signal:controller.signal});
    } finally {
      clearTimeout(timeout);
    }
  }
  function body() {
    if (!form.reportValidity()) throw new Error('请检查必填项。');
    if (['tidb', 'clickhouse'].includes(fields.type.value) && !fields.ssl.checked && (!update || tlsChanged)) throw new Error((fields.type.value === 'tidb' ? 'TiDB' : 'ClickHouse') + ' 需要启用 TLS 并验证服务器证书。');
    const host = fields.host.value.trim();
    if (/[\x00-\x20\x7f@?#]/.test(host)) throw new Error('主机不能包含空格、用户名、密码、查询参数或片段。');
    const portText = fields.port.value;
    const port = portText ? Number(portText) : 0;
    if (portText && (!Number.isInteger(port) || port < 1 || port > 65535)) throw new Error('端口必须在 1 到 65535 之间。');
    return {name:update ? '' : fields.name.value.trim(), type:fields.type.value, config:{host,port,database:fields.database.value.trim(),schema:fields.schema.value.trim(),username:fields.username.value.trim(),password:fields.password.value,...(update && !tlsChanged ? {} : {ssl:fields.ssl.checked,tlsCA:fields.ssl.checked ? fields.tlsCA.value : ""})}};
  }
  function status(text) { el('result').textContent = text; }
  function busy(v) { el('test').disabled = v; el('save').disabled = v; }
  async function action(kind) {
    let payload;
    try { payload = body(); } catch(e) { status(e.message); return; }
    busy(true); status(kind === 'test' ? '正在测试连接…' : '正在保存…');
    try {
      const endpoint = '/onboarding/flows/' + flowMatch[1] + (update ? '/update/' + updateMatch[2] + (kind === 'test' ? '/test' : '/save') : (kind === 'test' ? '/test' : '/sources'));
      const response = await request(endpoint,{method:'POST',body:JSON.stringify(payload)});
      if (!response.ok) {
        if (response.status === 401 || response.status === 403) {
          fields.password.value = '';
          el('login').href = '/onboarding/auth/login?flow=' + encodeURIComponent(flowMatch[1]);
          el('login').hidden = false;
          status('登录或授权可能已失效。请重新登录并检查管理权限；如果登录链接不可用，请返回 WorkBuddy 重新开始向导，并重新输入密码。');
        } else if (response.status === 404) {
          fields.password.value = '';
          el('login').hidden = true;
          status('向导不存在、已过期或不可访问。请返回 WorkBuddy 重新开始，并重新输入密码。');
        } else {
          status(response.status === 422 ? 'TLS 配置无效，请检查证书信任选项。' : '操作未完成，请检查连接配置后重试。');
        }
        return;
      }
      const result = await response.json();
      if (kind === 'test') { status(result && result.connected === true ? '连接测试成功。' : '连接测试未成功，请检查连接配置。'); return; }
      if (!result || typeof result.id !== 'string' || !/^[0-9a-fA-F-]{36}$/.test(result.id)) { status('未收到有效的保存结果，请重新打开此流程检查状态。'); return; }
      fields.password.value = ''; form.hidden = true; try { if (update && typeof sessionStorage !== 'undefined') sessionStorage.removeItem(returnKey); } catch (_) {} message('success', update ? '\u66f4\u65b0\u6210\u529f\uff0c\u8fd4\u56de WorkBuddy\u3002' : '\u521b\u5efa\u6210\u529f\uff0c\u8fd4\u56de WorkBuddy\u3002');
    } catch(_) { status('无法连接服务，请检查网络后重试。'); }
    finally { payload = null; busy(false); }
  }
  if (!flowMatch) { fail('接入链接无效，请从 WorkBuddy 重新开始。'); return; }
  form.addEventListener('submit', e => { e.preventDefault(); action('create'); });
  el('test').addEventListener('click', () => action('test'));
  (async () => {
    try {
      const sessionResponse = await request('/onboarding/session');
      if (sessionResponse.status === 401) { fail('请先登录 Data Fabric 并确认管理权限。若登录链接不可用，请返回 WorkBuddy 重新开始向导。'); el('login').href = '/onboarding/auth/login?flow=' + encodeURIComponent(flowMatch[1]); el('login').hidden = false; return; }
      if (!sessionResponse.ok) { fail('无法验证登录状态，请重试。'); return; }
      const session = await sessionResponse.json();
      if (!session || session.authenticated !== true || typeof session.csrf_token !== 'string' || !session.csrf_token) { fail('登录会话不可用，请重新登录。'); return; }
      csrf = session.csrf_token;
      const catalogResponse = await request('/onboarding/source-types');
      if (!catalogResponse.ok) { fail('无法读取当前服务支持的数据源类型。'); return; }
      const catalog = await catalogResponse.json();
      if (!Array.isArray(catalog)) { fail('数据源类型目录不可用。'); return; }
      for (const item of catalog) {
        if (!item || typeof item.type !== 'string' || !/^[a-zA-Z0-9_-]{1,64}$/.test(item.type) || item.enabled !== true) continue;
        const labels = {opengauss:'openGauss（PostgreSQL 兼容）', gaussdb_postgres:'GaussDB（PostgreSQL 兼容）', kingbasees:'人大金仓 KingbaseES（PostgreSQL 兼容）', oscar:'神通 Oscar（PostgreSQL 兼容）', oceanbase_mysql:'OceanBase（MySQL 模式）', tdsql:'TDSQL（MySQL 兼容）', gbase_8t:'GBase 8t（MySQL 兼容）'};
        const opt = document.createElement('option'); opt.value = item.type; opt.textContent = labels[item.type] || (typeof item.name === 'string' ? item.name : item.type); fields.type.appendChild(opt);
      }
      if (fields.type.options.length === 1) { fail('当前服务没有可通过此向导添加的数据源类型。'); return; }
      message('loading',''); form.hidden = false;
    } catch(_) { fail('无法连接 Data Fabric 服务，请检查网络后重试。'); }
  })();
})();
