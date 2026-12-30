"""In-container check for the disposable SQLite/PG demo. Credentials come from stdin."""
import http.client
import json
import ssl
import sys
import uuid

SQL = "SELECT id, status FROM public.df_runtime_orders ORDER BY id"
EXPECTED = [[1, "new"], [2, "shipped"], [3, "new"]]
TLS_CERT = "/etc/data-fabric/tls/tls.crt"
VERSION = "2025-11-25"
LIMIT = 1024 * 1024


class CheckFailed(Exception):
    """Only fixed diagnostic strings may reach the user's terminal."""


def require(value, message):
    if not value:
        raise CheckFailed(message)


def post(path, token, payload, headers=None, tls=None):
    # Fixed service addresses only. No proxies, redirects or ambient credentials.
    request = {"Content-Type": "application/json", "Accept": "application/json"}
    if token:
        request["Authorization"] = "Bearer " + token
    if headers:
        request.update(headers)
    connection = (http.client.HTTPSConnection("localhost", 8081, context=tls, timeout=15)
                  if tls else http.client.HTTPConnection("api", 8080, timeout=15))
    try:
        connection.request("POST", path, body=json.dumps(payload).encode(), headers=request)
        with connection.getresponse() as response:
            body = response.read(LIMIT + 1)
            require(len(body) <= LIMIT, "response too large")
            return response.status, response.headers, body
    finally:
        connection.close()


def rpc_result(headers, body, expected_id):
    # mcp-go can send a JSON response or a finite stream of events, including
    # progress notifications before the response to this specific request.
    content_type = headers.get_content_type()
    if content_type == "text/event-stream":
        events = body.decode("utf-8").replace("\r\n", "\n").split("\n\n")
        messages = []
        for event in events:
            data = [line[5:].lstrip(" ") for line in event.splitlines() if line.startswith("data:")]
            if data:
                messages.append(json.loads("\n".join(data)))
    else:
        require(content_type == "application/json", "unexpected MCP response type")
        messages = [json.loads(body)]
    results = []
    for msg in messages:
        require(msg.get("jsonrpc") == "2.0" and "error" not in msg, "MCP protocol error")
        if "id" not in msg and msg.get("method", "").startswith("notifications/"):
            continue
        require(type(msg.get("id")) is int and msg["id"] == expected_id, "wrong MCP response ID")
        results.append(msg["result"])
    require(len(results) == 1, "expected one MCP result")
    return results[0]


def mcp(token, source_id, tls, *, deny=False):
    headers = {"Accept": "application/json, text/event-stream"}
    init = {
        "jsonrpc": "2.0", "id": 1, "method": "initialize",
        "params": {"protocolVersion": VERSION, "capabilities": {},
                   "clientInfo": {"name": "data-fabric-demo", "version": "1"}},
    }
    code, response, body = post("/mcp", token, init, headers, tls)
    if token is None:
        require(code == 401 and response.get("WWW-Authenticate", "").startswith("Bearer")
                and json.loads(body).get("error") == "unauthorized", "anonymous MCP not rejected")
        return
    require(code == 200, "MCP initialization failed")
    result = rpc_result(response, body, 1)
    require(result.get("protocolVersion") == VERSION, "unexpected MCP protocol version")
    headers["MCP-Protocol-Version"] = VERSION
    if response.get("Mcp-Session-Id"):
        headers["Mcp-Session-Id"] = response["Mcp-Session-Id"]
    ready = {"jsonrpc": "2.0", "method": "notifications/initialized"}
    code, _, _ = post("/mcp", token, ready, headers, tls)
    require(code == 202, "MCP initialization notification failed")
    query = {
        "jsonrpc": "2.0", "id": 2, "method": "tools/call",
        "params": {"name": "execute_sql_query", "arguments": {
            "datasource_id": source_id, "sql": SQL, "batch_size": 10, "execution_mode": "pagination",
        }},
    }
    code, response, body = post("/mcp", token, query, headers, tls)
    require(code == 200, "MCP tool transport failed")
    tool = rpc_result(response, body, 2)
    content = tool["content"]
    require(len(content) == 1 and content[0]["type"] == "text", "unexpected MCP tool content")
    text = content[0]["text"]
    if deny:
        require(tool.get("isError") is True and text in (
            "You do not have access to this data source",
            "The selected data source was not found.",
        ) and "structuredContent" not in tool, "expected explicit MCP source denial")
        return
    require(tool.get("isError", False) is False, "MCP query failed")
    return checked_rows(json.loads(text))


def checked_rows(page):
    rows = page["entries"]
    require(rows == EXPECTED and all(type(row[0]) is int for row in rows)
            and not page.get("nextUri"), "unexpected demo orders")
    return rows


def run(inputs):
    alice, bob = inputs["alice"], inputs["bob"]
    require(all(isinstance(t, str) and t.strip() for t in (alice, bob)) and alice != bob,
            "two distinct credentials required")
    tls = ssl.create_default_context(cafile=TLS_CERT)
    if "source_id" in inputs:
        source_id = inputs["source_id"]
    else:
        require(isinstance(inputs.get("password"), str) and inputs["password"], "reader password required")
        status, _, body = post("/api/v1/datasources", alice, {
            "name": "demo-orders", "type": "postgresql",
            "config": {"host": "orders", "port": 5432, "database": "df_fixture",
                       "username": "df_runtime_reader", "password": inputs["password"], "ssl": False},
        })
        require(status == 201, "REST source registration failed")
        source_id = json.loads(body)["data"]["id"]
    require(str(uuid.UUID(source_id)) == source_id, "invalid source ID")
    payload = {"dataSourceId": source_id, "sql": SQL, "batch_size": 10}
    status, _, body = post("/api/v1/fetch", alice, payload)
    require(status == 200, "REST authorized query failed")
    checked_rows(json.loads(body)["data"])
    status, _, body = post("/api/v1/fetch", bob, payload)
    require(status == 403, "expected REST forbidden")
    denial = json.loads(body)
    require(denial["error"]["code"] == "DATASOURCE_ACCESS_DENIED"
            and "data" not in denial, "expected explicit REST source denial")

    rows = mcp(alice, source_id, tls)
    mcp(bob, source_id, tls, deny=True)
    mcp(None, source_id, tls)
    return {"source_id": source_id, "rows": rows, "denied": True, "anonymous_denied": True}


def main():
    try:
        inputs = json.loads(sys.stdin.readline(16384))
        print(json.dumps(run(inputs), separators=(",", ":")))
        return 0
    except CheckFailed as exc:
        message = str(exc)
    except ssl.SSLError:
        message = "MCP TLS verification failed"
    except (OSError, http.client.HTTPException):
        message = "gateway connection failed"
    except Exception:
        # Never echo raw API responses, credentials or tracebacks.
        message = "invalid demo input or gateway response"
    print(message.upper().replace(" ", "_"), file=sys.stderr)
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
