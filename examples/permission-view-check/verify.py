"""Exercise the MCP permission_view relay against local disposable databases."""
import os
import re
import secrets
import signal
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]


def docker(*args, stdin="", check=True):
    # Ignore Docker context/host overrides. Never forward the host environment
    # or echo SQL, passwords, raw rows, or a failing client's diagnostic text.
    result = subprocess.run(
        ["docker", "--host", "unix:///var/run/docker.sock", *args],
        env={"PATH": os.environ["PATH"]}, input=stdin, text=True,
        capture_output=True, timeout=60,
    )
    if check and result.returncode:
        raise RuntimeError(f"local docker {args[0]} failed (exit {result.returncode})")
    return result


def stop(signum, _frame):
    raise SystemExit(128 + signum)


@contextmanager
def fixture(image, pg):
    image_id = docker("image", "inspect", image, "--format", "{{.Id}}").stdout.strip()
    label = "data-fabric.permission-view=" + secrets.token_hex(16)
    data = "/var/lib/postgresql/data" if pg else "/var/lib/mysql"
    port = str(20000 + secrets.randbelow(12000))
    server = "postgres" if pg else "mysqld"
    # Generate the administrative secret inside tmpfs. Bind only the database
    # port to a random isolated loopback port. Neither secret is a process argument.
    bootstrap = r"""
        umask 077
        secret=$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')
        test "${#secret}" = 48
        printf '%s' "$secret" > /run/df-view/password
        export "$1=$secret"
        umask 022
        exec docker-entrypoint.sh "$2" "$3"
    """
    cid = None
    try:
        cid = docker(
            "create", "--pull=never", "--network=none",
            "--log-driver=none", "--label", label, "--tmpfs", f"{data}:rw,size=768m",
            "--tmpfs", "/run/df-view:rw,noexec,size=1m,mode=700",
            "-e", "POSTGRES_DB=viewcheck" if pg else "MYSQL_DATABASE=viewcheck",
            "--entrypoint", "sh", image_id, "-ec", bootstrap, "sh",
            "POSTGRES_PASSWORD" if pg else "MYSQL_ROOT_PASSWORD", server,
            f"-p{port}" if pg else f"--port={port}",
        ).stdout.strip()
        docker("start", cid)

        def admin(sql):
            client = (["PGPASSWORD", "psql", "-X", "-U", "postgres", "-p", port, "-qAt",
                       "-v", "ON_ERROR_STOP=1", "-d", "viewcheck"]
                      if pg else ["MYSQL_PWD", "mysql", "--protocol=socket", "-B", "-N", "-u", "root", "viewcheck"])
            return docker("exec", "-i", cid, "sh", "-ec",
                          'pw=$(cat /run/df-view/password); export "$1=$pw"; shift; exec "$@"',
                          "sh", *client, stdin=sql + "\n", check=False)

        deadline = time.monotonic() + 120
        while time.monotonic() < deadline:
            if docker("exec", cid, "cat", "/proc/1/comm").stdout.strip() == server:
                probe = admin("SELECT 1;")
                if not probe.returncode and probe.stdout.strip() == "1":
                    break
            time.sleep(0.5)
        else:
            raise RuntimeError(f"{image} did not become ready")

        # Only a newly generated hex literal enters the fixed DDL. The single
        # unprivileged reader has no access to any other application objects.
        password = secrets.token_hex(24)
        grants = (f"""
            CREATE ROLE df_view_reader LOGIN PASSWORD '{password}';
            GRANT USAGE ON SCHEMA public TO df_view_reader;
            GRANT SELECT ON public.orders TO df_view_reader;
        """ if pg else f"""
            CREATE USER 'df_view_reader'@'%' IDENTIFIED BY '{password}';
            GRANT SELECT ON viewcheck.orders TO 'df_view_reader'@'%';
        """)
        if admin((HERE / "fixture.sql").read_text(encoding="utf-8") + "\n" + grants).returncode:
            raise RuntimeError(f"{image} fixture setup failed")
        yield cid, label, port, password
    finally:
        def owned():
            return docker("ps", "-aq", "--no-trunc", "--filter", "label=" + label).stdout.split()

        for item in sorted(owned(), key=lambda item: item == cid):
            docker("rm", "-f", "-v", item)
        if owned():
            raise RuntimeError("temporary database cleanup failed")


def verify(binary, modules, image, pg):
    runner = docker("image", "inspect", "python:3.12-slim", "--format", "{{.Id}}").stdout.strip()
    with fixture(image, pg) as (cid, label, port, password):
        for test in ("TestPermissionViewLive", "TestMemberGrantLive"):
            # No published ports or external network. Share only the fixture's
            # loopback. Pass the short-lived database secret to the test via stdin.
            run = docker(
                "run", "--pull=never", "--rm", "-i", "--network=container:" + cid,
                "--log-driver=none", "--label", label, "--read-only", "--cap-drop=ALL",
                "--security-opt=no-new-privileges", "--user", f"{os.getuid()}:{os.getgid()}",
                "--tmpfs", "/tmp:rw,noexec,size=16m", "-w", "/repo/internal/mcp",
                "-v", f"{binary}:/test:ro",
                "-v", f"{ROOT}/scripts/sql_translate.py:/repo/scripts/sql_translate.py:ro",
                "-v", f"{modules}/sqlglot:/libpy/sqlglot:ro",
                "-e", "GOMAXPROCS=2", "-e", "DF_SQLGLOT_TEST_DIR=/libpy", "-e", "PYTHONPATH=/libpy",
                "-e", "DF_PERMISSION_VIEW_DIALECT=" + ("postgresql" if pg else "mysql"),
                "-e", "DF_PERMISSION_VIEW_PORT=" + port,
                runner, "/test", f"-test.run=^{test}$", "-test.v", "-test.timeout=45s",
                stdin=password, check=False,
            )
            if run.returncode or f"--- PASS: {test} " not in run.stdout:
                # Only display diagnostics emitted by our assertions, never driver logs.
                for line in run.stdout.splitlines():
                    if re.match(r"\s+(?:permission_view|member_grant)_live_test.go:\d+:", line):
                        print(line.replace(password, "[redacted]"), file=sys.stderr)
                raise RuntimeError(f"{image} {test} failed")
            print(f"{image}: PASS {test}", flush=True)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, stop)
    if not os.environ.get("DF_SQLGLOT_TEST_DIR"):
        raise SystemExit("Set DF_SQLGLOT_TEST_DIR to the directory containing sqlglot.")
    modules = Path(os.environ["DF_SQLGLOT_TEST_DIR"]).resolve(strict=True)
    if not (modules / "sqlglot/__init__.py").is_file():
        raise RuntimeError("DF_SQLGLOT_TEST_DIR must contain sqlglot")
    with tempfile.TemporaryDirectory(prefix="df-view-") as tmp:
        binary = Path(tmp) / "gateway.test"
        subprocess.run(
            ["go", "test", "-p", "1", "-c", "-tags=permissionview_live,datafabric_core",
             "-o", binary, "./internal/mcp"], cwd=ROOT, check=True,
            env={**os.environ, "GOPROXY": "off", "GOMAXPROCS": "2"},
        )
        verify(binary, str(modules), "postgres:17-alpine", True)
        verify(binary, str(modules), "mysql:8.4.13", False)
