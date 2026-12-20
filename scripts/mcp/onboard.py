#!/usr/bin/env python3
"""Safe bootstrap and local diagnostics for the self-hosted MCP profile."""
import argparse
import base64
import binascii
import hashlib
import hmac
import ipaddress
import json
import os
import re
import secrets
import shutil
import ssl
import stat
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
DEFAULT_DEPLOY_DIR = REPO_ROOT / "deploy" / "mcp"
SECRET_KEYS = ("JWT_SECRET", "METADATA_DB_ROOT_PASSWORD", "METADATA_DB_PASSWORD", "SAMPLE_SOURCE_ROOT_PASSWORD", "SAMPLE_READER_PASSWORD")
PLACEHOLDERS = {"change-me", "changeme", "replace-me", "replace_me", "todo", "unknown"}

class OnboardingError(Exception):
    pass


def read_env_text(path):
    try:
        return path.read_text(encoding="utf-8")
    except UnicodeDecodeError:
        raise OnboardingError(f"{path.name} is not valid UTF-8; rewrite it in UTF-8; its contents were left untouched") from None


def parse_env(path):
    values, duplicates = {}, set()
    for line in read_env_text(path).splitlines():
        match = re.match(r"^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$", line)
        if not match:
            continue
        key, value = match.groups()
        value = value.strip()
        quoted = re.match(r'''^(?:"((?:[^"\\]|\\.)*)"|'([^']*)')\s*(?:#.*)?$''', value)
        if quoted:
            if value[0] == '"':
                try:
                    value = json.loads(value[: quoted.end(1) + 1])
                except json.JSONDecodeError:
                    value = quoted.group(1)
            else:
                value = quoted.group(2)
        elif len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
            # Malformed quoting keeps the earlier behavior: strip the matching outer quotes.
            try:
                value = json.loads(value) if value[0] == '"' else value[1:-1]
            except json.JSONDecodeError:
                value = value[1:-1]
        elif value[:1] not in ("\"", "'"):
            # Compose recognizes an unquoted comment only when whitespace precedes the hash.
            value = re.split(r"\s+#", value, maxsplit=1)[0].strip()
        if key in values:
            duplicates.add(key)
        values[key] = value
    if duplicates:
        raise OnboardingError(".env contains duplicate keys: " + ", ".join(sorted(duplicates)))
    return values


def is_placeholder(value):
    normalized = value.strip().lower()
    return not normalized or normalized in PLACEHOLDERS or (normalized.startswith("<") and normalized.endswith(">"))


def validate_credential_keyring(ring_value, active_id):
    ring_value, active_id = ring_value.strip(), active_id.strip()
    existing_ring = None
    if not is_placeholder(ring_value):
        try:
            existing_ring = json.loads(ring_value)
        except json.JSONDecodeError as exc:
            raise OnboardingError("existing credential keyring is not valid JSON; fix it manually before initializing") from exc
        if not isinstance(existing_ring, dict):
            raise OnboardingError("existing credential keyring must be a JSON object; restore a verified backup before initializing")
    if is_placeholder(active_id):
        if is_placeholder(ring_value):
            active_id = "key-1"
        else:
            if len(existing_ring) != 1:
                raise OnboardingError("existing keyring has no active ID and multiple keys; set DATA_FABRIC_CREDENTIAL_ACTIVE_KEY_ID manually")
            active_id = next(iter(existing_ring))
    if not active_id or ":" in active_id:
        raise OnboardingError("DATA_FABRIC_CREDENTIAL_ACTIVE_KEY_ID must be non-empty and must not contain ':'")
    if existing_ring is not None:
        if active_id not in existing_ring:
            raise OnboardingError("existing credential keyring does not contain its active ID; restore a verified backup before initializing")
        for key_id, encoded_key in existing_ring.items():
            if not isinstance(key_id, str) or not key_id or ":" in key_id or not isinstance(encoded_key, str):
                raise OnboardingError("existing credential keyring has an invalid key ID or value; restore a verified backup before initializing")
            try:
                decoded_key = base64.b64decode(encoded_key, validate=True)
            except (binascii.Error, ValueError) as exc:
                raise OnboardingError("existing credential keyring contains invalid base64; restore a verified backup before initializing") from exc
            if len(decoded_key) != 32:
                raise OnboardingError("existing credential keyring keys must be 32 bytes; restore a verified backup before initializing")
    return existing_ring, active_id


MANAGEMENT_API_BODY_LIMIT = 1_048_576


def source_request_body(config):
    # Measure the bytes actually sent: UTF-8 JSON, not ASCII-escaped JSON (which expands non-ASCII text).
    try:
        body = json.dumps(config, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
    except UnicodeEncodeError:
        raise OnboardingError("source configuration contains invalid Unicode; verify its UTF-8 JSON") from None
    if len(body) > MANAGEMENT_API_BODY_LIMIT:
        raise OnboardingError("source configuration exceeds the helper's 1 MiB UTF-8 JSON limit; reduce it")
    return body


def selected_source_result(code, response_body):
    connection_status, envelope_ok = "", False
    if len(response_body) <= MANAGEMENT_API_BODY_LIMIT:
        try:
            envelope = json.loads(response_body)
            data = envelope.get("data") if isinstance(envelope, dict) else None
            raw_status = data.get("status", "") if isinstance(data, dict) else ""
            if raw_status in {"healthy", "unhealthy", "error"}:
                connection_status = raw_status
            envelope_ok = envelope.get("success") is True if isinstance(envelope, dict) else False
        except (json.JSONDecodeError, UnicodeDecodeError, TypeError):
            pass
    if code == 413:
        return False, "selected-source request was rejected with HTTP 413 (request body too large); reduce the source configuration or check the management API request-body limit"
    if not 200 <= code < 300:
        return False, f"selected-source connection failed with HTTP {code}; check the source type and local API response"
    if envelope_ok and connection_status == "healthy":
        return True, "selected-source connection succeeded"
    if connection_status and connection_status != "healthy":
        return False, f"selected-source connection failed with health state {connection_status}; check the host, port, database and credentials"
    return False, "selected-source check returned no healthy result; inspect local API logs"


def replace_env_values(text, replacements):
    lines, seen, output = text.splitlines(), set(), []
    for line in lines:
        match = re.match(r"^(\s*)([A-Za-z_][A-Za-z0-9_]*)(\s*=)(.*)$", line)
        if not match:
            output.append(line)
            continue
        leading, key, separator, _ = match.groups()
        if key in replacements:
            output.append(f"{leading}{key}{separator}{replacements[key]}")
            seen.add(key)
        else:
            output.append(line)
    for key, value in replacements.items():
        if key not in seen:
            output.append(f"{key}={value}")
    return "\n".join(output).rstrip() + "\n"


def atomic_private_write(path, content):
    if path.is_symlink():
        raise OnboardingError(f"refusing to write through a symlink: {path.name}")
    fd, temp_name = tempfile.mkstemp(prefix=f".{path.name}.", dir=path.parent)
    try:
        os.fchmod(fd, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8", newline="\n") as stream:
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temp_name, path)
        os.chmod(path, 0o600)
        dir_fd = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(dir_fd)
        finally:
            os.close(dir_fd)
    except Exception:
        try:
            os.unlink(temp_name)
        except FileNotFoundError:
            pass
        raise


def env_paths(directory):
    directory = directory.expanduser().resolve()
    return directory, directory / ".env", directory / ".env.example"


def validate_tls_pair(cert, key):
    """Validate the pair without exposing key material or prompting for a password."""
    try:
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(cert, key, password=lambda: "")
    except ssl.SSLError as exc:
        if exc.reason in {"KEY_VALUES_MISMATCH", "KEY_TYPE_MISMATCH"}:
            raise OnboardingError("TLS certificate and private key do not match; replace them with a matching pair; existing files were left untouched") from exc
        raise OnboardingError("TLS certificate and private key could not be loaded together; check both files; existing files were left untouched") from exc
    except (OSError, ValueError) as exc:
        raise OnboardingError("TLS certificate and private key could not be loaded together; check both files; existing files were left untouched") from exc


def init_tls(directory, group_id):
    tls_dir = directory / "tls"
    tls_dir.mkdir(mode=0o750, parents=True, exist_ok=True)
    if tls_dir.is_symlink():
        raise OnboardingError("refusing to use a symlink for the tls directory")
    cert, key = tls_dir / "tls.crt", tls_dir / "tls.key"
    if cert.exists() or key.exists() or cert.is_symlink() or key.is_symlink():
        if cert.is_file() and key.is_file() and not cert.is_symlink() and not key.is_symlink():
            validate_tls_pair(cert, key)
            return "kept existing TLS certificate and key"
        raise OnboardingError("tls/tls.crt and tls/tls.key must both exist or both be absent; existing files were left untouched")
    if group_id != os.getgid():
        try:
            os.chown(tls_dir, -1, group_id)
        except OSError as exc:
            raise OnboardingError(f"cannot assign tls directory to group {group_id}; set DATA_FABRIC_TLS_GID to your current group or prepare TLS files manually") from exc
    os.chmod(tls_dir, 0o750)
    openssl = shutil.which("openssl")
    if not openssl:
        raise OnboardingError("openssl is required to create the local TLS certificate")
    temp_dir = Path(tempfile.mkdtemp(prefix=".tls-init-", dir=tls_dir))
    temp_cert, temp_key = temp_dir / "tls.crt", temp_dir / "tls.key"
    # This is a self-signed server certificate, not a certificate authority.
    # Some TLS clients reject CA certificates when presented as server leaves,
    # even when the same certificate was explicitly configured as trusted.
    command = [
        openssl, "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "365",
        "-keyout", str(temp_key), "-out", str(temp_cert), "-subj", "/CN=data-fabric.local",
        "-addext", "basicConstraints=critical,CA:FALSE",
        "-addext", "keyUsage=critical,digitalSignature,keyEncipherment",
        "-addext", "extendedKeyUsage=serverAuth",
        "-addext", "subjectAltName=DNS:data-fabric.local,DNS:localhost,IP:127.0.0.1",
    ]
    try:
        result = subprocess.run(command, cwd=directory, capture_output=True, text=True, timeout=30)
        if result.returncode:
            raise OnboardingError("openssl could not create the local TLS certificate; check the openssl installation")
        if group_id != os.getgid():
            os.chown(temp_dir, -1, group_id)
            os.chown(temp_key, -1, group_id)
            os.chown(temp_cert, -1, group_id)
        os.chmod(temp_dir, 0o750)
        os.chmod(temp_key, 0o640)
        os.chmod(temp_cert, 0o644)
        os.replace(temp_cert, cert)
        os.replace(temp_key, key)
        return "created localhost TLS files; the private key is group-readable only by DATA_FABRIC_TLS_GID"
    except OSError as exc:
        raise OnboardingError("could not safely install TLS files; generated temporary files were removed") from exc
    finally:
        shutil.rmtree(temp_dir, ignore_errors=True)


def command_init(args):
    directory, env_path, example_path = env_paths(args.directory)
    if not directory.is_dir():
        raise OnboardingError(f"deployment directory does not exist: {directory}")
    if env_path.is_symlink():
        raise OnboardingError("refusing to read or write .env through a symlink")
    if env_path.exists():
        if not env_path.is_file():
            raise OnboardingError(".env must be a regular file")
        text, current = read_env_text(env_path), parse_env(env_path)
    else:
        if not example_path.is_file():
            raise OnboardingError(".env.example is missing; restore the deployment template before initializing")
        text, current = read_env_text(example_path), parse_env(example_path)
    replacements = {}
    for key in SECRET_KEYS:
        if is_placeholder(current.get(key, "")):
            replacements[key] = secrets.token_urlsafe(32)
    ring_value = current.get("DATA_FABRIC_CREDENTIAL_KEYS", "").strip()
    configured_active_id = current.get("DATA_FABRIC_CREDENTIAL_ACTIVE_KEY_ID", "").strip()
    existing_ring, active_id = validate_credential_keyring(ring_value, configured_active_id)
    if is_placeholder(configured_active_id):
        replacements["DATA_FABRIC_CREDENTIAL_ACTIVE_KEY_ID"] = active_id
    if is_placeholder(ring_value):
        replacements["DATA_FABRIC_CREDENTIAL_KEYS"] = json.dumps({active_id: base64.b64encode(secrets.token_bytes(32)).decode("ascii")}, separators=(",", ":"))
    tls_gid = current.get("DATA_FABRIC_TLS_GID", "").strip()
    if is_placeholder(tls_gid):
        tls_gid = str(os.getgid())
        replacements["DATA_FABRIC_TLS_GID"] = tls_gid
    try:
        group_id = int(tls_gid)
        if group_id < 0:
            raise ValueError
    except ValueError as exc:
        raise OnboardingError("DATA_FABRIC_TLS_GID must be a non-negative numeric group ID") from exc
    try:
        revision = subprocess.run(["git", "-C", str(REPO_ROOT), "rev-parse", "--verify", "HEAD"],
                                  capture_output=True, text=True, timeout=10, check=False)
    except (OSError, subprocess.TimeoutExpired):
        revision = None
    source_revision = revision.stdout.strip() if revision and revision.returncode == 0 else ""
    if not re.fullmatch(r"[0-9a-f]{40,64}", source_revision):
        existing_revision = current.get("DATA_FABRIC_SOURCE_REVISION", "").strip()
        source_revision = existing_revision if re.fullmatch(r"[0-9a-f]{40,64}", existing_revision) else "unknown"
    if current.get("DATA_FABRIC_SOURCE_REVISION", "").strip() != source_revision:
        replacements["DATA_FABRIC_SOURCE_REVISION"] = source_revision
    if not env_path.exists() or replacements:
        atomic_private_write(env_path, replace_env_values(text, replacements))
    else:
        os.chmod(env_path, 0o600)
    tls_result = init_tls(directory, group_id)
    print("Initialized the current MySQL + remote MCP profile.")
    print("Generated or filled: " + (", ".join(sorted(replacements)) if replacements else "no missing environment values"))
    print(f"Protected configuration: {env_path} (mode 0600)")
    print(tls_result + ".")
    if source_revision == "unknown":
        print("Warning: Git source revision is unavailable; set DATA_FABRIC_SOURCE_REVISION before building a recoverable local candidate.")
    print("Next: fill MCP_OIDC_ISSUER and MCP_OIDC_AUDIENCE in .env, then run doctor.")
    print("Existing non-empty secrets, identity settings, database files and TLS files are preserved.")
    return 0

def add_result(results, ok, message):
    results.append((bool(ok), message))
    print(("OK  " if ok else "ERR ") + message)


def secure_json_file(path):
    path = path.expanduser()
    if path.is_symlink() or not path.is_file():
        raise OnboardingError("source configuration must be a regular file, not a symlink")
    if path.stat().st_size > MANAGEMENT_API_BODY_LIMIT:
        raise OnboardingError("source configuration file exceeds the helper's 1 MiB input limit; reduce it")
    if stat.S_IMODE(path.stat().st_mode) & 0o077:
        raise OnboardingError("source configuration file must be readable only by its owner (chmod 600)")
    return json.loads(path.read_text(encoding="utf-8"))


def decode_jwt_payload(token):
    parts = token.strip().split(".")
    if len(parts) != 3:
        raise ValueError("token is not a compact JWT")
    payload = parts[1] + "=" * (-len(parts[1]) % 4)
    result = json.loads(base64.urlsafe_b64decode(payload.encode("ascii")))
    if not isinstance(result, dict):
        raise ValueError("JWT payload is not an object")
    return result


def claim_path(payload, path):
    current = payload
    for item in path.split("."):
        if not isinstance(current, dict) or item not in current:
            return None
        current = current[item]
    return current


def oauth_resource_matches_audience(resource, audience):
    if not resource:
        return False
    try:
        parsed = urllib.parse.urlsplit(resource)
        return (
            resource == resource.strip() and parsed.scheme == "https"
            and bool(parsed.hostname) and parsed.username is None and parsed.password is None
            and parsed.path == "/mcp" and not parsed.query and not parsed.fragment
            and "?" not in resource and "#" not in resource
            and issuer_url_has_valid_syntax(resource, parsed)
            and parsed.geturl() == resource and resource == audience
        )
    except ValueError:
        return False


def legacy_audience_is_valid(legacy, audience, resource):
    return bool(legacy and oauth_resource_matches_audience(resource, audience)
                and legacy == legacy.strip() and legacy != audience
                and not any(ch.isspace() or ch in ",*" for ch in legacy))


def check_identity(args, values, results):
    if not args.api_user:
        return
    token = os.environ.get(args.token_env, "")
    if not token:
        add_result(results, False, f"identity alignment could not read token from environment variable {args.token_env}")
        return
    try:
        claims = decode_jwt_payload(token)
    except (ValueError, UnicodeError, json.JSONDecodeError, binascii.Error):
        add_result(results, False, "identity alignment could not inspect the supplied compact JWT")
        return
    # This is a claim-shape hint only. The gateway remains responsible for signature validation.
    audience = claims.get("aud")
    audiences = audience if isinstance(audience, list) else [audience]
    tenant_name = values.get("MCP_OIDC_TENANT_CLAIM", "tenant").strip() or "tenant"
    scope_name = values.get("MCP_OIDC_SCOPE_CLAIM", "scope").strip() or "scope"
    scope_value = claim_path(claims, scope_name)
    scopes = set(scope_value.split()) if isinstance(scope_value, str) else {item for item in scope_value if isinstance(item, str)} if isinstance(scope_value, list) else set()
    required = set((values.get("MCP_OIDC_REQUIRED_SCOPES", "data-fabric.query").strip() or "data-fabric.query").split())
    now = int(time.time())
    primary = values.get("MCP_OIDC_AUDIENCE", "")
    legacy = values.get("MCP_OIDC_LEGACY_AUDIENCE", "")
    resource = values.get("DATA_FABRIC_MCP_OAUTH_RESOURCE", "")
    audience_matches = primary in audiences or (
        legacy_audience_is_valid(legacy, primary, resource) and legacy in audiences
    )
    ok = (
        claims.get("sub") == args.api_user
        and (args.tenant is None or claim_path(claims, tenant_name) == args.tenant)
        and claims.get("iss") == values.get("MCP_OIDC_ISSUER", "")
        and audience_matches
        and required.issubset(scopes)
        and isinstance(claims.get("exp"), (int, float)) and claims["exp"] > now
        and (not isinstance(claims.get("nbf"), (int, float)) or claims["nbf"] <= now)
    )
    outcome = "match the selected profile" if ok else "do not match the selected profile"
    if ok and primary not in audiences:
        outcome += " (temporary legacy audience)"
    add_result(results, ok, "unverified token principal/tenant/issuer/audience/scope claims " + outcome)
    print("    Advisory only: the MCP gateway validates the signed token on every request.")


def probe_oidc(issuer, timeout=5):
    issuer = issuer.rstrip("/")
    request = urllib.request.Request(issuer + "/.well-known/openid-configuration", headers={"Accept": "application/json", "User-Agent": "data-fabric-onboard/1"})
    with urllib.request.urlopen(request, timeout=timeout) as response:
        if response.status != 200 or not response.geturl().startswith("https://"):
            raise ValueError("OIDC discovery did not return HTTPS 200")
        document = json.loads(response.read(1024 * 1024))
    discovered_issuer = document.get("issuer") if isinstance(document, dict) else None
    if not isinstance(discovered_issuer, str) or discovered_issuer.rstrip("/") != issuer:
        raise ValueError("discovery issuer does not match configured issuer")
    jwks_url = document.get("jwks_uri")
    if not isinstance(jwks_url, str):
        raise ValueError("discovery metadata has no JWKS URL")
    jwks = urllib.parse.urlparse(jwks_url)
    if jwks.scheme != "https" or not jwks.netloc:
        raise ValueError("discovery JWKS URL must use HTTPS")
    jwks_request = urllib.request.Request(jwks_url, headers={"Accept": "application/json", "User-Agent": "data-fabric-onboard/1"})
    with urllib.request.urlopen(jwks_request, timeout=timeout) as response:
        if response.status != 200 or not response.geturl().startswith("https://"):
            raise ValueError("JWKS endpoint did not return HTTPS 200")
        keys = json.loads(response.read(1024 * 1024))
    if not isinstance(keys, dict) or not isinstance(keys.get("keys"), list) or not keys["keys"]:
        raise ValueError("JWKS response does not contain a non-empty keys array")


def compose_command(directory, env_path, *args):
    command = ["docker", "compose", "--env-file", str(env_path), "-f", "docker-compose.yml", *args]
    env = os.environ.copy()
    keys = SECRET_KEYS + ("DATA_FABRIC_CREDENTIAL_ACTIVE_KEY_ID", "DATA_FABRIC_CREDENTIAL_KEYS", "MCP_OIDC_ISSUER", "MCP_OIDC_AUDIENCE", "MCP_OIDC_LEGACY_AUDIENCE", "DATA_FABRIC_MCP_OAUTH_RESOURCE", "MCP_OIDC_REQUIRED_SCOPES", "MCP_OIDC_SCOPE_CLAIM", "MCP_OIDC_TENANT_CLAIM", "DATA_FABRIC_TLS_GID", "API_PORT", "MCP_HTTPS_PORT")
    for key in keys:
        env.pop(key, None)
    return subprocess.run(command, cwd=directory, env=env, capture_output=True, text=True, timeout=15)


def docker_status(directory, env_path, results):
    try:
        result = compose_command(directory, env_path, "ps", "--format", "json")
    except (OSError, subprocess.TimeoutExpired):
        add_result(results, False, "Docker Compose status could not be read; confirm Docker Engine and Compose are available")
        return set()
    if result.returncode:
        add_result(results, False, "Docker Compose status could not be read; run docker compose ps for local diagnostics")
        return set()
    output = result.stdout.strip()
    if not output:
        add_result(results, False, "the current Compose profile has no running services; start it with docker compose up -d")
        return set()
    try:
        data = json.loads(output)
        items = data if isinstance(data, list) else [data]
    except json.JSONDecodeError:
        try:
            items = [json.loads(line) for line in output.splitlines() if line.strip()]
        except json.JSONDecodeError:
            add_result(results, False, "Docker Compose returned an unrecognized status format; upgrade Compose and retry")
            return set()
    expected = {"metadata-db", "sample-source", "data-fabric-api", "data-fabric-mcp"}
    seen, services_ok = set(), True
    for item in items:
        service = item.get("Service") or item.get("Name")
        state = str(item.get("State") or "").lower()
        status = str(item.get("Status") or "").lower()
        health = str(item.get("Health") or "").lower()
        running = state == "running" or status.startswith("up ")
        healthy = health == "healthy" or "(healthy)" in status
        if service:
            seen.add(service)
            if not running or not healthy or "unhealthy" in status or "starting" in status:
                services_ok = False
    missing = expected - seen
    services_ok = services_ok and not missing
    if missing:
        add_result(results, False, "missing Compose services: " + ", ".join(sorted(missing)) + "; run docker compose up -d")
    elif services_ok:
        add_result(results, True, "metadata DB, sample source, API and remote MCP services are running and healthy")
    else:
        add_result(results, False, "one or more Compose services are not healthy; inspect docker compose ps and logs for the affected service")
    return seen if services_ok else set()


def local_http(url, timeout=5, context=None):
    request = urllib.request.Request(url, headers={"Accept": "application/json"})
    try:
        with urllib.request.urlopen(request, timeout=timeout, context=context) as response:
            return response.status
    except urllib.error.HTTPError as exc:
        return exc.code


def check_runtime(args, directory, env_path, values, results):
    if not docker_status(directory, env_path, results):
        return
    try:
        port = int(values.get("API_PORT", "8080").strip() or "8080")
        if not 1 <= port <= 65535:
            raise ValueError
        code = local_http(f"http://127.0.0.1:{port}/health")
        add_result(results, code == 200, "local management API health endpoint " + ("responds" if code == 200 else f"returned HTTP {code}"))
    except (ValueError, OSError, urllib.error.URLError, TimeoutError):
        add_result(results, False, "local management API health check failed; confirm API_PORT and inspect data-fabric-api logs")
    if not args.skip_mcp_tls:
        try:
            port = int(values.get("MCP_HTTPS_PORT", "8443").strip() or "8443")
            if not 1 <= port <= 65535:
                raise ValueError
            context = ssl.create_default_context(cafile=str(directory / "tls" / "tls.crt"))
            code = local_http(f"https://{args.mcp_host}:{port}/mcp", context=context)
            add_result(results, code == 401, "remote MCP TLS/auth probe " + ("returned the expected unauthenticated 401" if code == 401 else f"returned HTTP {code}, expected 401"))
        except (ValueError, OSError, ssl.SSLError, urllib.error.URLError, TimeoutError):
            add_result(results, False, "remote MCP TLS probe failed; check certificate SAN, key permissions, MCP_HTTPS_PORT and MCP logs")
    try:
        result = compose_command(directory, env_path, "exec", "-T", "data-fabric-api", "python3", "-c", "import sys; sys.path.insert(0, '/opt/data-fabric/python'); import sqlglot")
        add_result(results, result.returncode == 0, "packaged SQL translation parser " + ("is importable" if result.returncode == 0 else "is unavailable in the API image; rebuild or pull the selected image"))
    except (OSError, subprocess.TimeoutExpired):
        add_result(results, False, "could not check SQL translation parser in the API image")

def source_connection_check(args, directory, env_path, values, results):
    if not args.source_config:
        return
    if not args.source_type:
        add_result(results, False, "--source-type is required with --source-config")
        return
    if args.source_config == "-":
        try:
            raw = sys.stdin.buffer.read(MANAGEMENT_API_BODY_LIMIT + 1)
            if len(raw) > MANAGEMENT_API_BODY_LIMIT:
                raise ValueError("source configuration exceeds 1 MiB")
            config = json.loads(raw.decode("utf-8"))
        except (json.JSONDecodeError, ValueError):
            add_result(results, False, "source configuration on stdin is not valid JSON or exceeds 1 MiB")
            return
    else:
        try:
            config = secure_json_file(Path(args.source_config))
        except OnboardingError as exc:
            add_result(results, False, str(exc))
            return
        except (OSError, json.JSONDecodeError, UnicodeDecodeError):
            add_result(results, False, "source configuration could not be read safely; protect it with chmod 600 and verify its JSON")
            return
    if not isinstance(config, dict):
        add_result(results, False, "source configuration must be a JSON object")
        return
    token = os.environ.get(args.management_token_env, "")
    if not token:
        add_result(results, False, f"set {args.management_token_env} to a short-lived management token before testing a selected source")
        return
    if "\r" in token or "\n" in token:
        add_result(results, False, f"{args.management_token_env} contains an invalid line break; mint a new token")
        return
    try:
        port = int(values.get("API_PORT", "8080").strip() or "8080")
        if not 1 <= port <= 65535:
            raise ValueError
    except ValueError:
        add_result(results, False, "API_PORT must be a valid TCP port before testing a selected source")
        return
    try:
        body = source_request_body(config)
    except OnboardingError as exc:
        add_result(results, False, str(exc))
        return
    request_id = str(uuid.uuid4())
    url = f"http://127.0.0.1:{port}/api/v1/database/test-connection?type={urllib.parse.quote(args.source_type, safe='')}"
    request = urllib.request.Request(url, data=body, method="POST", headers={
        "Content-Type": "application/json", "Authorization": f"Bearer {token}", "X-Correlation-ID": request_id,
    })
    response_body = b""
    try:
        with urllib.request.urlopen(request, timeout=15) as response:
            code = response.status
            response_body = response.read(1_048_577)
    except urllib.error.HTTPError as exc:
        code = exc.code
    except (OSError, urllib.error.URLError, TimeoutError):
        add_result(results, False, f"selected-source request could not reach the loopback API; check the local API listener; correlation ID {request_id}")
        return
    ok, result = selected_source_result(code, response_body)
    add_result(results, ok, f"{result}; correlation ID {request_id}")


def parse_oidc_issuer_url(issuer):
    try:
        return urllib.parse.urlparse(issuer)
    except ValueError:
        # Python rejects some escaped IPv6 zone characters that Go accepts.
        match = re.match(r"^(https://)(\[([^\]]+?)%25([^\]]+)\])([^/?#]*)", issuer, re.IGNORECASE)
        if not match:
            raise
        ipaddress.IPv6Address(match.group(3))
        safe_host = f"[{match.group(3)}%25zone]"
        parsed = urllib.parse.urlparse(match.group(1) + safe_host + match.group(5) + issuer[match.end():])
        return parsed._replace(netloc=match.group(2) + match.group(5))


def issuer_url_has_valid_syntax(issuer, parsed):
    """Reject URL syntax accepted by urllib.parse but rejected by the server's Go parser."""
    authority = parsed.netloc
    if any(ord(char) < 32 or ord(char) == 127 for char in issuer):
        return False
    if re.search(r"%(?![0-9a-fA-F]{2})", issuer):
        return False
    host_chars = "!$&'()*+,;=:[]<>\"-._~%"
    if any(ord(char) < 128 and not (char.isalnum() or char in host_chars) for char in authority):
        return False
    # Go permits escaped non-ASCII bytes and %25 in a host. A scoped IPv6
    # zone may also escape host-valid ASCII characters and spaces.
    zone_start = authority.find("%25") if authority.startswith("[") else -1
    zone_end = authority.find("]", zone_start) if zone_start >= 0 else -1
    for match in re.finditer(r"%([0-9a-fA-F]{2})", authority):
        value = int(match.group(1), 16)
        if value < 128 and value != 0x25:
            in_zone = zone_start >= 0 and zone_start < match.start() < zone_end
            char = chr(value)
            if not in_zone or not (char == " " or char.isalnum() or char in host_chars):
                return False
    if authority.startswith("["):
        try:
            ipaddress.IPv6Address(parsed.hostname.split("%", 1)[0])
        except ValueError:
            return False
        suffix = authority.rsplit("]", 1)[-1]
        return not suffix or re.fullmatch(r":[0-9]*", suffix) is not None
    if authority.count(":") > 1:
        return False
    return ":" not in authority or re.fullmatch(r"[0-9]*", authority.rsplit(":", 1)[-1]) is not None


def command_doctor(args):
    directory, env_path, _ = env_paths(args.directory)
    results, values = [], {}
    if env_path.is_symlink() or not env_path.is_file():
        add_result(results, False, "deploy/mcp/.env is missing or not a regular file; run onboard.py init")
    else:
        try:
            values = parse_env(env_path)
            mode = stat.S_IMODE(env_path.stat().st_mode)
            add_result(results, mode == 0o600, ".env permissions are owner-only" if mode == 0o600 else ".env permissions must be 0600; run chmod 600 deploy/mcp/.env")
        except (OSError, OnboardingError) as exc:
            add_result(results, False, f".env could not be parsed safely: {exc}")
    for key in SECRET_KEYS:
        value = values.get(key, "")
        ok = not is_placeholder(value) and (key != "JWT_SECRET" or len(value.encode("utf-8")) >= 32)
        add_result(results, ok, f"{key} is configured" if ok else f"{key} is missing, a placeholder, or too short; run onboard.py init and review .env")
    active = values.get("DATA_FABRIC_CREDENTIAL_ACTIVE_KEY_ID", "").strip()
    try:
        keyring = json.loads(values.get("DATA_FABRIC_CREDENTIAL_KEYS", ""))
        if not isinstance(keyring, dict) or not active or active not in keyring:
            raise ValueError
        decoded = {name: base64.b64decode(encoded, validate=True) for name, encoded in keyring.items() if isinstance(encoded, str)}
        if len(decoded) != len(keyring) or any(len(key) != 32 for key in decoded.values()):
            raise ValueError
        add_result(results, True, "credential keyring is valid and its active AES-256 key is present")
    except (json.JSONDecodeError, ValueError, binascii.Error, TypeError):
        add_result(results, False, "credential keyring is invalid or lacks its active 32-byte key; do not replace an existing key without a verified backup")

    # Reject malformed issuer URLs and disallow embedded credentials, queries, and fragments.
    issuer = values.get("MCP_OIDC_ISSUER", "").strip()
    try:
        parsed_issuer = parse_oidc_issuer_url(issuer)
        issuer_ok = (
            parsed_issuer.scheme == "https"
            and bool(parsed_issuer.hostname)
            and parsed_issuer.username is None
            and parsed_issuer.password is None
            and not parsed_issuer.query
            and not parsed_issuer.fragment
            and issuer_url_has_valid_syntax(issuer, parsed_issuer)
        )
    except ValueError:
        issuer_ok = False

    add_result(
        results,
        issuer_ok,
        "MCP OIDC issuer uses HTTPS"
        if issuer_ok
        else (
            "MCP_OIDC_ISSUER must be a valid HTTPS issuer URL "
            "without credentials, query parameters, or fragments"
        ),
    )
    audience = values.get("MCP_OIDC_AUDIENCE", "").strip()
    add_result(results, bool(audience), "MCP OIDC audience is configured" if audience else "set MCP_OIDC_AUDIENCE to the resource audience registered with your identity provider")
    resource = values.get("DATA_FABRIC_MCP_OAUTH_RESOURCE", "")
    resource_ok = oauth_resource_matches_audience(resource, audience)
    if resource:
        add_result(results, resource_ok,
                   "MCP OAuth resource URL and audience match" if resource_ok else
                   "DATA_FABRIC_MCP_OAUTH_RESOURCE must be the exact public HTTPS /mcp URL and equal MCP_OIDC_AUDIENCE; check existing client audiences before changing it")
    legacy = values.get("MCP_OIDC_LEGACY_AUDIENCE", "")
    if legacy:
        legacy_ok = legacy_audience_is_valid(legacy, audience, resource)
        add_result(results, legacy_ok,
                   "temporary legacy audience is configured" if legacy_ok else
                   "MCP_OIDC_LEGACY_AUDIENCE requires matching resource discovery and one distinct non-wildcard audience")
    scopes = (values.get("MCP_OIDC_REQUIRED_SCOPES", "data-fabric.query").strip() or "data-fabric.query").split()
    add_result(results, bool(scopes), "MCP required scopes are configured" if scopes else "configure MCP_OIDC_REQUIRED_SCOPES")
    tls_dir = directory / "tls"
    cert, key = tls_dir / "tls.crt", tls_dir / "tls.key"
    tls_files = cert.is_file() and key.is_file() and not tls_dir.is_symlink() and not cert.is_symlink() and not key.is_symlink()
    key_access = False
    tls_error = "TLS files are missing or invalid; run onboard.py init or replace both with a matching pair"
    if tls_files:
        try:
            gid = int(values.get("DATA_FABRIC_TLS_GID", "10001") or "10001")
            key_mode, key_gid = stat.S_IMODE(key.stat().st_mode), key.stat().st_gid
            dir_mode, dir_gid = stat.S_IMODE(tls_dir.stat().st_mode), tls_dir.stat().st_gid
            key_access = (
                key_gid == gid and dir_gid == gid
                and (key_mode & 0o007) == 0 and (key_mode & 0o020) == 0 and bool(key_mode & 0o040)
                and (dir_mode & 0o007) == 0 and (dir_mode & 0o020) == 0 and bool(dir_mode & 0o010)
            )
        except (OSError, ValueError):
            key_access = False
        openssl = shutil.which("openssl")
        try:
            cert_ok = bool(openssl and subprocess.run([openssl, "x509", "-in", str(cert), "-noout", "-checkend", "0"], capture_output=True, timeout=10).returncode == 0)
            key_ok = bool(openssl and subprocess.run([openssl, "pkey", "-in", str(key), "-noout"], capture_output=True, timeout=10).returncode == 0)
        except (OSError, subprocess.TimeoutExpired):
            cert_ok = key_ok = False
        tls_files = cert_ok and key_ok
        if tls_files:
            try:
                validate_tls_pair(cert, key)
            except OnboardingError as exc:
                tls_files = False
                tls_error = str(exc)
    add_result(results, tls_files, "TLS certificate and private key are present, parseable and match" if tls_files else tls_error)
    add_result(results, key_access, "TLS key group/mode allow gateway read access without world access" if key_access else "TLS key must be group-readable by DATA_FABRIC_TLS_GID and not world-readable; use a restricted group and chmod 640")
    if args.probe_oidc:
        if not issuer_ok:
            add_result(results, False, "OIDC discovery was not probed because the issuer URL is invalid")
        else:
            try:
                probe_oidc(issuer)
                add_result(results, True, "OIDC discovery and HTTPS JWKS endpoint are reachable and match the configured issuer")
            except (OSError, TypeError, ValueError, urllib.error.URLError, TimeoutError, json.JSONDecodeError):
                add_result(results, False, "OIDC discovery failed; verify outbound HTTPS, issuer spelling, discovery metadata and JWKS certificate")
    check_identity(args, values, results)
    if values and env_path.is_file():
        try:
            compose = compose_command(directory, env_path, "config", "--quiet")
            compose_ok = compose.returncode == 0
        except (OSError, subprocess.TimeoutExpired):
            compose_ok = False
        add_result(results, compose_ok, "Docker Compose profile resolves without exposing environment values" if compose_ok else "Docker Compose configuration is invalid; run docker compose --env-file .env config and fix the named missing setting")
        if compose_ok:
            check_runtime(args, directory, env_path, values, results)
            source_connection_check(args, directory, env_path, values, results)
    failures = sum(not ok for ok, _ in results)
    print(f"Doctor completed: {len(results) - failures} passed, {failures} needs attention.")
    return 1 if failures else 0


def b64url(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def command_token(args):
    _, env_path, _ = env_paths(args.directory)
    if env_path.is_symlink() or not env_path.is_file():
        raise OnboardingError("deploy/mcp/.env is missing; run onboard.py init first")
    if stat.S_IMODE(env_path.stat().st_mode) & 0o077:
        raise OnboardingError(".env must be owner-only (chmod 600) before minting a token")
    values = parse_env(env_path)
    secret = values.get("JWT_SECRET", "")
    if is_placeholder(secret) or len(secret.encode("utf-8")) < 32:
        raise OnboardingError("JWT_SECRET is missing or too short; run onboard.py init and doctor")
    user, tenant = args.user.strip(), args.tenant.strip()
    username = (args.username or user).strip()
    if not user or len(user) > 128 or not username or len(username) > 128 or len(tenant) > 128:
        raise OnboardingError("user, username and tenant must be non-empty (except tenant) and at most 128 characters")
    now = int(time.time())
    # Realm binding: ValidateToken (internal/security/jwt.go) requires issuer
    # AND audience "data-fabric"; a token without `aud` is rejected with 401.
    claims = {"userId": user, "tenantId": tenant, "username": username, "roles": ["admin"] if args.admin else [], "iss": "data-fabric", "aud": "data-fabric", "sub": user, "iat": now, "nbf": now, "exp": now + args.ttl_minutes * 60}
    header = b64url(json.dumps({"alg": "HS256", "typ": "JWT"}, separators=(",", ":")).encode("utf-8"))
    payload = b64url(json.dumps(claims, separators=(",", ":")).encode("utf-8"))
    signing_input = f"{header}.{payload}".encode("ascii")
    signature = hmac.new(secret.encode("utf-8"), signing_input, hashlib.sha256).digest()
    print(f"{header}.{payload}.{b64url(signature)}")
    return 0


def build_parser():
    parser = argparse.ArgumentParser(description="Initialize and diagnose the self-hosted Data Fabric MCP profile.")
    sub = parser.add_subparsers(dest="command", required=True)
    init = sub.add_parser("init", help="create missing secrets and local TLS files without replacing existing values")
    init.add_argument("--directory", type=Path, default=DEFAULT_DEPLOY_DIR)
    init.set_defaults(handler=command_init)
    doctor = sub.add_parser("doctor", help="validate configuration and diagnose only this Compose profile")
    doctor.add_argument("--directory", type=Path, default=DEFAULT_DEPLOY_DIR)
    doctor.add_argument("--probe-oidc", action="store_true", help="make an HTTPS GET to the configured issuer discovery endpoint")
    doctor.add_argument("--api-user", help="expected API principal when inspecting unverified JWT claims")
    doctor.add_argument("--tenant", help="expected tenant claim for identity alignment")
    doctor.add_argument("--token-env", default="MCP_ACCESS_TOKEN", help="environment variable containing the provider JWT")
    doctor.add_argument("--mcp-host", default="localhost", help="host name on the MCP certificate")
    doctor.add_argument("--skip-mcp-tls", action="store_true", help="skip local HTTPS probe when a custom ingress terminates TLS")
    doctor.add_argument("--source-config", help="selected source JSON file (mode 0600) or - for stdin; sent only to loopback")
    doctor.add_argument("--source-type", help="driver type for the selected-source connectivity check")
    doctor.add_argument("--management-token-env", default="DF_MANAGEMENT_TOKEN", help="environment variable containing a short-lived API token")
    doctor.set_defaults(handler=command_doctor)
    token = sub.add_parser("token", help="mint a short-lived local management API JWT; stdout contains only the token")
    token.add_argument("--directory", type=Path, default=DEFAULT_DEPLOY_DIR)
    token.add_argument("--user", required=True, help="use the same principal as the MCP token sub")
    token.add_argument("--tenant", default="quickstart", help="shared tenant (default: quickstart)")
    token.add_argument("--username", help="display name (defaults to --user)")
    token.add_argument("--ttl-minutes", type=int, default=15, choices=range(1, 16), metavar="1..15")
    token.add_argument("--admin", action="store_true", help="add the admin role for explicitly requested admin operations")
    token.set_defaults(handler=command_token)
    return parser


def main():
    args = build_parser().parse_args()
    try:
        return args.handler(args)
    except OnboardingError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2
    except KeyboardInterrupt:
        print("error: interrupted; existing configuration was preserved", file=sys.stderr)
        return 130


if __name__ == "__main__":
    raise SystemExit(main())
