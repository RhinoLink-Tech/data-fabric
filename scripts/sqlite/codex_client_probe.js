// Exercise the real Codex app-server as an MCP client without a model request.
// All credentials are passed through the environment and never printed.
const { spawn } = require('node:child_process');
const readline = require('node:readline');
const { tmpdir } = require('node:os');

const endpoint = process.env.DF_SQLITE_CODEX_URL;
const source = process.env.DF_SQLITE_CODEX_SOURCE_ID;
const expected = process.env.DF_SQLITE_CODEX_EXPECT;
const token = process.env.DF_SQLITE_CODEX_TOKEN;
const cert = process.env.CODEX_CA_CERTIFICATE;
let url;
try { url = new URL(endpoint); } catch { throw new Error('Missing or invalid local MCP endpoint'); }
if (url.protocol !== 'https:' || url.hostname !== 'localhost' || url.pathname !== '/mcp' || url.username || url.password) {
  throw new Error('The probe only accepts an HTTPS localhost MCP endpoint');
}
if (!source || !token || !cert || !['allow', 'deny'].includes(expected)) {
  throw new Error('Missing isolated probe configuration');
}

// Pass the environment variable name, not its value, in the Codex config.
const config = `mcp_servers={data_fabric={url=${JSON.stringify(endpoint)},bearer_token_env_var="DF_SQLITE_CODEX_TOKEN"}}`;
const child = spawn(process.env.DF_SQLITE_CODEX_BINARY || 'codex', ['app-server', '--listen', 'stdio://', '-c', config], {
  stdio: ['pipe', 'pipe', 'pipe'],
});
child.stderr.resume(); // Do not print raw client diagnostics, which can contain configuration.
const pending = new Map();
let nextId = 1;
let finished = false;
const timeout = setTimeout(() => {
  if (!finished) {
    process.stderr.write('Codex MCP probe timed out\n');
    child.kill();
    process.exit(1);
  }
}, 60000);

child.on('error', () => {
  for (const { reject } of pending.values()) reject(new Error('Could not start Codex'));
  pending.clear();
});
child.on('exit', () => {
  if (!finished) {
    for (const { reject } of pending.values()) reject(new Error('Codex exited before completing the probe'));
    pending.clear();
  }
});
readline.createInterface({ input: child.stdout }).on('line', (line) => {
  let message;
  try { message = JSON.parse(line); } catch { return; }
  if (message.id === undefined || !pending.has(message.id)) return;
  const { method, resolve, reject } = pending.get(message.id);
  pending.delete(message.id);
  if (message.error) {
    const rawDetail = String(message.error.message || 'unknown error');
    const rateLimited = /\bHTTP 429\b/.test(rawDetail);
    const detail = rawDetail
      .split(token).join('[redacted]')
      .replace(/Bearer\s+[^\s]+/gi, 'Bearer [redacted]')
      .replace(/\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+/g, '[redacted JWT]')
      .replace(/\b[A-Za-z0-9_-]{24,}\b/g, '[redacted]')
      .slice(0, 500);
    reject(new Error(`Codex ${method} failed${rateLimited ? ' (HTTP 429)' : ''}: ${detail}`));
  } else resolve(message.result);
});

function request(method, params) {
  const id = nextId++;
  return new Promise((resolve, reject) => {
    pending.set(id, { method, resolve, reject });
    child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', id, method, params })}\n`);
  });
}

async function run() {
  await request('initialize', {
    clientInfo: { name: 'sqlite-codex-acceptance', title: null, version: '1' },
    capabilities: { experimentalApi: true, requestAttestation: false },
  });
  child.stdin.write(`${JSON.stringify({ method: 'initialized', params: {} })}\n`);
  const started = await request('thread/start', { cwd: tmpdir(), ephemeral: true });
  const result = await request('mcpServer/tool/call', {
    threadId: started.thread.id,
    server: 'data_fabric',
    tool: 'execute_sql_query',
    arguments: {
      datasource_id: source,
      sql: 'SELECT id, status FROM public.df_runtime_orders ORDER BY id',
      batch_size: 10,
      execution_mode: 'pagination',
    },
  });
  const texts = (result.content || []).filter((item) => item.type === 'text').map((item) => item.text);
  if (expected === 'deny') {
    if (!result.isError || !texts.some((text) => /do not have access|data source was not found/i.test(text))) {
      throw new Error('Codex did not receive the expected source authorization denial');
    }
  } else {
    if (result.isError || texts.length !== 1) throw new Error('Codex did not receive a successful query result');
    let payload;
    try { payload = JSON.parse(texts[0]); } catch { throw new Error('Codex result is not JSON'); }
    const expectedRows = [[1, 'new'], [2, 'shipped'], [3, 'new']];
    if (JSON.stringify(payload.entries) !== JSON.stringify(expectedRows)) {
      throw new Error('Codex returned unexpected synthetic order rows');
    }
  }
  process.stdout.write(`Codex MCP ${expected} check passed\n`);
}

run().catch((error) => {
  process.stderr.write(`${error.message}\n`);
  process.exitCode = 1;
}).finally(() => {
  finished = true;
  clearTimeout(timeout);
  child.kill();
});
