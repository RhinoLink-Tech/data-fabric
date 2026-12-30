"""Offline transport-contract tests for the disposable SQLite demo."""
from email.message import Message
import importlib.util
import io
import json
from pathlib import Path
import ssl
import unittest
from unittest.mock import patch

SPEC = importlib.util.spec_from_file_location("demo_probe", Path(__file__).with_name("demo_probe.py"))
probe = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(probe)

SOURCE = "094216f9-de92-4a8f-9a02-58fedd34d549"
INPUT = {"alice": "alice_private", "bob": "bob_private", "password": "reader_private"}
ROWS = [[1, "new"], [2, "shipped"], [3, "new"]]
DENIED = "You do not have access to this data source"


def wire(code, payload, *, sse=False, headers=None):
    response = Message()
    for name, value in (headers or {}).items():
        response[name] = value
    if sse:
        response["Content-Type"] = "text/event-stream; charset=utf-8"
        body = (': ping\r\n\r\ndata: {"jsonrpc":"2.0","method":"notifications/progress"}'
                '\r\n\r\nevent: message\r\ndata: ' + json.dumps(payload) + '\r\n\r\n')
    else:
        response["Content-Type"] = "application/json"
        body = json.dumps(payload) if payload is not None else ""
    return code, response, body.encode()


def rpc(result, request_id=2, **kwargs):
    return wire(200, {"jsonrpc": "2.0", "id": request_id, "result": result}, **kwargs)


def tool(text, error=False, **kwargs):
    return rpc({"isError": error, "content": [{"type": "text", "text": text}]}, **kwargs)


def responses():
    return [
        wire(201, {"data": {"id": SOURCE}}),
        wire(200, {"data": {"entries": ROWS}}),
        wire(403, {"error": {"code": "DATASOURCE_ACCESS_DENIED"}}),
        rpc({"protocolVersion": probe.VERSION}, 1, headers={"Mcp-Session-Id": "a"}),
        wire(202, None),
        tool(json.dumps({"entries": ROWS}), sse=True),
        rpc({"protocolVersion": probe.VERSION}, 1, headers={"Mcp-Session-Id": "b"}, sse=True),
        wire(202, None),
        tool(DENIED, True),
        wire(401, {"error": "unauthorized"}, headers={"WWW-Authenticate": "Bearer"}),
    ]


class DemoProbeTests(unittest.TestCase):
    def invoke(self, replies, inputs=INPUT, success=False):
        out, err = io.StringIO(), io.StringIO()
        with patch.object(probe, "post", side_effect=replies) as request, \
                patch.object(probe.ssl, "create_default_context") as trust, \
                patch.object(probe.sys, "stdin", io.StringIO(json.dumps(inputs) + "\n")), \
                patch.object(probe.sys, "stdout", out), patch.object(probe.sys, "stderr", err):
            result = probe.main()
        for secret in (*INPUT.values(), "private_diagnostic"):
            self.assertNotIn(secret, out.getvalue() + err.getvalue())
        if success:
            self.assertEqual((result, err.getvalue()), (0, ""))
            self.assertEqual(len(out.getvalue().splitlines()), 1)
            self.assertEqual(json.loads(out.getvalue()), {
                "source_id": SOURCE, "rows": ROWS, "denied": True, "anonymous_denied": True,
            })
            trust.assert_called_once_with(cafile="/etc/data-fabric/tls/tls.crt")
        else:
            self.assertNotEqual(result, 0)
            self.assertEqual(out.getvalue(), "")
            self.assertRegex(err.getvalue().strip(), r"^[A-Z_]{3,50}$")
        return [call.args for call in request.call_args_list]

    def test_create_then_check_same_source_and_sql_with_distinct_sessions(self):
        calls = self.invoke(responses(), success=True)
        self.assertEqual(len(calls), 10)
        self.assertEqual(calls[0][:2], ("/api/v1/datasources", INPUT["alice"]))
        self.assertEqual(calls[0][2]["config"], {
            "host": "orders", "port": 5432, "database": "df_fixture", "ssl": False,
            "password": INPUT["password"], "username": "df_runtime_reader",
        })
        for i, who, session in [(1, "alice", "a"), (2, "bob", "b")]:
            self.assertEqual(calls[i][:2], ("/api/v1/fetch", INPUT[who]))
            self.assertEqual(calls[i][2]["dataSourceId"], SOURCE)
            sql = "SELECT id, status FROM public.df_runtime_orders ORDER BY id"
            self.assertEqual(calls[i][2]["sql"], sql)
            path, token, msg, headers, tls = calls[5 if i == 1 else 8]
            self.assertTrue(tls)
            self.assertEqual((path, token, headers["Mcp-Session-Id"]), ("/mcp", INPUT[who], session))
            self.assertEqual(msg["params"]["name"], "execute_sql_query")
            self.assertEqual(msg["params"]["arguments"]["sql"], sql)
            self.assertEqual(msg["params"]["arguments"]["datasource_id"], SOURCE)
        self.assertIsNone(calls[9][1])
        self.assertNotIn("Mcp-Session-Id", calls[9][3])

    def test_restart_reuses_metadata_and_recognizes_hidden_source(self):
        replies = responses()[1:]
        replies[-2] = tool("The selected data source was not found.", True, sse=True)
        calls = self.invoke(replies, {"source_id": SOURCE, "alice": INPUT["alice"],
                                     "bob": INPUT["bob"]}, success=True)
        self.assertNotIn("/api/v1/datasources", [c[0] for c in calls])

    def test_bad_inputs_do_not_create_sources(self):
        for invalid in ({"source_id": ""}, {"alice": INPUT["bob"]}, {"password": None}):
            with self.subTest(invalid=invalid):
                self.assertEqual(self.invoke([], {**INPUT, **invalid}), [])

    def test_failures_do_not_count_as_denials_or_leak_the_response(self):
        cases = [
            (0, wire(500, {"error": "private_diagnostic"})),
            (1, wire(200, {"data": {"entries": ROWS[:1]}})),
            (2, wire(200, {"data": {"entries": ROWS}})),
            (2, wire(403, {"error": {"code": "private_diagnostic"}})),
            (3, ssl.SSLError("private_diagnostic")),
            (5, tool(json.dumps({"entries": ROWS, "nextUri": "private_diagnostic"}))),
            (5, tool(json.dumps({"entries": ROWS[::-1]}))),
            (8, TimeoutError("private_diagnostic")),
            (8, wire(429, {"error": "private_diagnostic"})),
            (8, tool(DENIED, False)),
            (8, tool("private_diagnostic", True)),
            (8, tool(json.dumps({"entries": ROWS}))),
            (8, wire(200, {"jsonrpc": "2.0", "id": 2, "error": {"message": DENIED}})),
            (8, rpc({"isError": True, "content": [{"type": "text", "text": DENIED}]}, 3)),
            (9, wire(401, {"error": "unauthorized"})),
            (9, wire(403, {"error": "forbidden"})),
            (9, TimeoutError("private_diagnostic")),
        ]
        for index, reply in cases:
            with self.subTest(index=index, reply=reply):
                replies = responses()
                replies[index] = reply
                self.invoke(replies)


if __name__ == "__main__":
    unittest.main()
