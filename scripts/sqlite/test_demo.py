import importlib.util
import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

SPEC = importlib.util.spec_from_file_location("local_demo", Path(__file__).with_name("demo.py"))
demo = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(demo)


def layout(project):
    return {
        "name": project,
        "networks": {"default": {"internal": True}},
        "volumes": {"metadata": {"name": project + "_metadata"}},
        "services": {k: {} for k in ("api", "mcp", "orders")},
    }


class DemoTest(unittest.TestCase):
    def test_fails_before_start_with_unsafe_layout(self):
        for feature in ("ports", "network_mode", "external", "network", "volume"):
            with self.subTest(feature=feature):
                model = layout("a")
                if feature in ("ports", "network_mode"):
                    model["services"]["api"][feature] = "unexpected"
                elif feature == "external":
                    model["volumes"]["metadata"]["external"] = True
                elif feature == "network":
                    model["networks"]["default"]["internal"] = False
                else:
                    model["volumes"]["metadata"]["name"] = "product"
                with self.assertRaises(demo.DemoError):
                    demo.check_layout(model, "a")

    def test_never_echo_subprocess_output(self):
        with mock.patch.object(subprocess, "run", return_value=subprocess.CompletedProcess(
                ["example"], 1, stdout="private", stderr="do not log this")):
            with self.assertRaises(demo.DemoError) as caught:
                demo.run(["example"], {}, "check")
        self.assertEqual(str(caught.exception), "check failed.")

    def test_cleanup_is_project_specific_even_after_failure_or_interrupt(self):
        for failure in ("startup", "query", "interrupt", "wrong-source", None):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as folder:
                calls = []
                probes = []

                def simulate(args, env, step, data="", timeout=None):
                    self.assertNotIn("COMPOSE_FILE", env)
                    self.assertNotIn("JWT_SECRET", env)
                    self.assertEqual(env["DOCKER_HOST"], demo.SOCKET)
                    if args[:2] != ["docker", "compose"] or "-p" not in args:
                        return "local-token"
                    calls.append(args)
                    project = args[args.index("-p")+1]
                    if "config" in args:
                        return json.dumps(layout(project))
                    if "up" in args and failure == "startup":
                        raise demo.DemoError("startup")
                    if "/opt/demo_probe.py" in args:
                        probes.append(json.loads(data))
                        if failure == "interrupt":
                            raise KeyboardInterrupt
                        if failure == "query":
                            raise demo.DemoError("query")
                        return json.dumps({
                            "source_id": "changed" if failure == "wrong-source" and len(probes) == 2 else "first",
                            "rows": demo.EXPECTED, "denied": True, "anonymous_denied": True,
                        })
                    return ""

                with mock.patch.dict("os.environ", COMPOSE_FILE="other", JWT_SECRET="existing"), \
                        mock.patch.object(demo, "run", side_effect=simulate), mock.patch("builtins.print"):
                    if failure is None:
                        demo.demo(Path(folder), None, True)
                        self.assertEqual(probes[1]["source_id"], "first")
                        self.assertIn("build", calls[1])
                    else:
                        with self.assertRaises(KeyboardInterrupt if failure == "interrupt" else demo.DemoError):
                            demo.demo(Path(folder), "local:demo", True)
                self.assertEqual(calls[-1][-4:], ["down", "--volumes", "--timeout", "5"])
                projects = {args[args.index("-p")+1] for args in calls}
                self.assertEqual(len(projects), 1)
                self.assertRegex(projects.pop(), "^df-first-[a-f0-9]{24}$")

    def test_uncertain_results_fail_the_check(self):
        ok = dict(source_id="first", rows=demo.EXPECTED, denied=True, anonymous_denied=True)
        for bad in (dict(denied=False), dict(anonymous_denied=False), dict(rows=[]), dict(source_id=None)):
            with self.assertRaises(demo.DemoError):
                demo.verify(json.dumps({**ok, **bad}))
        with self.assertRaises(demo.DemoError):
            demo.seed("not a generated password")
