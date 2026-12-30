#!/usr/bin/env python3
"""Run a disposable REST and TLS MCP demo with SQLite and three synthetic orders."""
import argparse
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
PROFILE = ROOT / "deploy" / "sqlite"
SOCKET = "unix:///var/run/docker.sock"
EXPECTED = [[1, "new"], [2, "shipped"], [3, "new"]]


class DemoError(Exception):
    pass


def run(args, env, step, data="", timeout=90):
    """Do not echo commands, HTTP responses, generated configuration or credentials."""
    try:
        result = subprocess.run(args, input=data, text=True, capture_output=True,
                                env=env, cwd=ROOT, timeout=timeout, check=False)
    except (OSError, subprocess.TimeoutExpired):
        raise DemoError(f"{step} failed or timed out.") from None
    if result.returncode:
        # The probe emits only allowlisted diagnostic codes on failure.
        code = result.stderr.strip()
        detail = f" ({code})" if re.fullmatch(r"[A-Z_]{3,50}", code) else ""
        raise DemoError(f"{step} failed{detail}.")
    return result.stdout


def check_layout(model, project):
    services = model.get("services", {})
    if (model.get("name") != project or set(services) != {"api", "mcp", "orders"}
            or model["networks"]["default"].get("internal") is not True
            or set(model["networks"]) != {"default"}
            or model["volumes"]["metadata"].get("name") != project + "_metadata"
            or model["volumes"]["metadata"].get("external")
            or any(s.get("ports") or s.get("network_mode") for s in services.values())):
        raise DemoError("Expected an isolated Compose project with no published ports.")


def seed(password):
    if not re.fullmatch("[0-9a-f]{48}", password):
        raise DemoError("Invalid generated reader password.")
    return f"""
CREATE TABLE public.df_runtime_orders (id INTEGER PRIMARY KEY, status TEXT NOT NULL);
INSERT INTO public.df_runtime_orders VALUES (1,'new'),(2,'shipped'),(3,'new');
CREATE ROLE df_runtime_reader LOGIN PASSWORD '{password}';
GRANT CONNECT ON DATABASE df_fixture TO df_runtime_reader;
GRANT USAGE ON SCHEMA public TO df_runtime_reader;
GRANT SELECT ON public.df_runtime_orders TO df_runtime_reader;
"""


def verify(result, previous=None):
    try:
        data = json.loads(result)
        source = data["source_id"]
        if (not isinstance(source, str) or not source or (previous and source != previous)
                or data["rows"] != EXPECTED or data["denied"] is not True
                or data["anonymous_denied"] is not True):
            raise DemoError("Unexpected orders or missing proof of denial.")
        return source
    except (KeyError, TypeError, ValueError):
        raise DemoError("Invalid response from the local probe.") from None


def demo(tmp, image, restart):
    project = "df-first-" + secrets.token_hex(12)
    # Explicit local context and env file. Ignore production credentials, ports,
    # remote Docker contexts and Compose overrides in the caller's environment.
    env = {key: os.environ[key] for key in ("HOME", "PATH", "LANG") if key in os.environ}
    env.update(DOCKER_HOST=SOCKET, PYTHONDONTWRITEBYTECODE="1",
               DATA_FABRIC_SQLITE_TLS_DIR=str(tmp / "tls"),
               DATA_FABRIC_SQLITE_IMAGE=image or "data-fabric:demo-sqlite")
    py = [sys.executable, "-I"]
    compose = ["docker", "compose", "-p", project, "--env-file", str(tmp / ".env"),
               "-f", str(PROFILE / "compose.yml"), "-f", str(PROFILE / "demo.yml")]

    def dc(step, *args, **kwargs):
        return run([*compose, *args], env, step, **kwargs)

    print("1/4  Preparing a private SQLite gateway and local identities.", flush=True)
    run(["docker", "info", "--format", "{{.ServerVersion}}"], env, "Local Docker Engine")
    run(["docker", "compose", "version"], env, "Docker Compose")
    shutil.copyfile(PROFILE / ".env.example", tmp / ".env.example")
    run([*py, str(ROOT / "scripts/sqlite/init.py"), "--directory", str(tmp),
         "--project-name", project], env, "Local keys and TLS initialization")
    model = dc("Compose config (requires Compose 2.24.4+)", "config", "--format", "json")
    check_layout(json.loads(model), project)
    if image:
        run(["docker", "image", "inspect", image, "--format", "{{.Id}}"], env,
            "Finding the supplied local SQLite/Core image")
    else:
        print("     Building Dockerfile.sqlite. The first download and build can take several minutes.", flush=True)
        dc("Gateway build (check registry and Go dependency access)", "build", "api", timeout=1800)
    start = ("up", "-d", "--no-build", "--wait", "--wait-timeout", "120")
    password = secrets.token_hex(24)

    def token(user, tenant):
        return run([*py, str(ROOT / "scripts/mcp/onboard.py"), "token",
                    "--directory", str(tmp), "--user", user, "--tenant", tenant],
                   env, "Creating local demo identities").strip()

    def probe(previous=None):
        args = {"alice": token("alice", "team-a"), "bob": token("bob", "team-b"),
                "password": password}
        if previous:
            args["source_id"] = previous
        result = dc("REST / TLS MCP check", "exec", "-T", "mcp", "/usr/bin/python3",
                    "-I", "/opt/demo_probe.py", data=json.dumps(args) + "\n")
        return verify(result, previous)

    print(f"2/4  Starting {project} without host ports.", flush=True)
    try:
        dc("Starting the gateway and postgres:17-alpine", *start, timeout=300)
        dc("Creating the read-only order fixture", "exec", "-T", "orders", "psql",
           "-X", "-U", "postgres", "-d", "df_fixture", "-v", "ON_ERROR_STOP=1", data=seed(password))
        print("3/4  SELECT id, status FROM public.df_runtime_orders ORDER BY id", flush=True)
        source = probe()
        print("     Alice / team A   ALLOWED     1 new  |  2 shipped  |  3 new")
        print("     Bob   / team B   DENIED      Same source and query, different tenant.")
        print("     Anonymous        REJECTED    Authentication required.", flush=True)
        if restart:
            dc("Restarting both gateway processes", "restart", "api", "mcp")
            dc("Waiting for restarted services", *start, timeout=160)
            probe(source)
            print("     Restart          VERIFIED    Same source and access boundaries.")
    finally:
        print("4/4  Removing this demo's containers, network and metadata volume.", flush=True)
        dc(f"Cleanup for {project} (inspect only this project)", "down", "--volumes", "--timeout", "5")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", help="Use an existing local SQLite/Core image instead of building")
    parser.add_argument("--restart", action="store_true", help="Also restart both gateway processes and repeat")
    args = parser.parse_args()
    if not sys.platform.startswith("linux") or not shutil.which("openssl"):
        parser.error("Use Linux with Docker Engine, Compose 2.24.4+, Python 3.10+ and OpenSSL.")
    if args.image and not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9./_:@-]*", args.image):
        parser.error("Invalid image reference.")

    def stop(*_):
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, stop)
    start = time.monotonic()
    try:
        with tempfile.TemporaryDirectory(prefix="df-demo-", dir="/tmp") as path:
            demo(Path(path), args.image, args.restart)
    except KeyboardInterrupt:
        print("Demo interrupted.", file=sys.stderr)
        return 130
    except (DemoError, OSError, ValueError, KeyError) as exc:
        print(str(exc) if isinstance(exc, DemoError) else "Check the local prerequisites and Compose configuration.",
              file=sys.stderr)
        return 1
    print(f"PASS  Isolated REST and TLS MCP access demo ({time.monotonic()-start:.1f}s).")
    return 0


if __name__ == "__main__":
    sys.exit(main())
