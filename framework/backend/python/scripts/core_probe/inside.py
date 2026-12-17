import http.client
import json
import os
import re
import secrets
import shutil
import signal
import sys
import time
from pathlib import Path

import yaml

os.umask(0o077)
ID = "org.example.demo"
BASE = "/api/v1/admin"
CREDENTIAL = Path("/tmp/test-user")
PID = Path("/tmp/core.pid")
HEADERS = {}


def event(**kw):
    print(json.dumps(kw), flush=True)


def check(reason, test):
    if not test:
        raise RuntimeError(reason)


def call_api(path, payload=None, method=None, allowed=(200,), auth=True, verbose=True):
    conn = http.client.HTTPConnection("127.0.0.1", 8080, timeout=110)
    try:
        raw = json.dumps(payload).encode() if payload is not None else None
        headers = {"Content-Type": "application/json", "Accept": "application/json"}
        if auth:
            headers.update(HEADERS)
        conn.request(
            method or ("POST" if raw is not None else "GET"),
            path,
            body=raw,
            headers=headers,
        )
        response = conn.getresponse()
        data = response.read()
        try:
            obj = json.loads(data)
        except ValueError:
            obj = {}
        if verbose:
            event(
                path=path,
                code=response.status,
                fields=list(obj)[:14] if isinstance(obj, dict) else [],
            )
        if response.status not in allowed:
            # Only stable diagnostic codes and identifiers may leave the temporary namespace.
            text = data.decode(errors="replace")
            values = sorted(set(re.findall(r"\b(?:[A-Z][A-Z0-9]+_){1,8}[A-Z0-9_]{2,64}\b", text)))[
                :12
            ]
            event(problem=path, status=response.status, reasons=values)
            raise RuntimeError("HTTP_" + str(response.status))
        return obj.get("data", obj)
    finally:
        conn.close()


def isolated():
    cfg = Path("/etc/powerx/config.yaml")
    val = yaml.safe_load(cfg.read_text())
    val["database"]["host"] = "127.0.0.1"
    val["cache"]["host"] = "127.0.0.1"
    val["server"]["host"] = "127.0.0.1"
    val["server"]["grpc"]["host"] = "127.0.0.1"
    cfg.write_text(yaml.safe_dump(val, allow_unicode=True).replace("redis:6379", "127.0.0.1:6379"))
    assert os.listdir("/sys/class/net") == ["lo"]


def health():
    end = time.monotonic() + 75
    while time.monotonic() < end:
        if PID.exists() and not Path("/proc/" + PID.read_text().strip()).exists():
            break
        try:
            call_api("/api/v1/health", verbose=False)
            status = call_api(BASE + "/setup/status", verbose=False)
            event(
                stage="up",
                core_pid=int(PID.read_text()),
                installation=status["install_status"],
                configured=status["configured"],
            )
            return
        except (OSError, RuntimeError, http.client.HTTPException):
            time.sleep(0.33)
    raise RuntimeError("CORE_NOT_UP")


def setup():
    cfg = call_api(BASE + "/setup/config")["config"]
    check("NOT_FRESH", call_api(BASE + "/setup/status")["configured"] is False)
    password = secrets.token_urlsafe(32) + "Aa8!"
    CREDENTIAL.write_text(password)
    cfg.update(
        deployment={"env": "dev"},
        domain={"domain": "127.0.0.1", "enable_cdn": False},
        https={"mode": "disable"},
        llm={"enabled": False},
        ports={"backend_port": 8080, "web_admin_port": 3000},
        storage={
            "type": "local",
            "local_path": "/data/uploads",
            "public_url": "http://127.0.0.1:8080/media",
        },
        database={"source": "instance"},
        cache={"source": "instance"},
    )
    cfg["admin"].update(
        username="demo-owner",
        email="demo-owner@example.com",
        password=password,
        display_name="Example",
    )
    call_api(BASE + "/setup/config", cfg, "PUT")
    call_api(BASE + "/setup/provision", {})
    call_api(BASE + "/setup/complete", {})
    event(stage="provisioned")


def stop():
    pid = int(PID.read_text())
    path = Path("/proc") / str(pid)
    if path.exists():
        check("WRONG_PID", os.readlink(path / "exe") == "/app/powerx-app")
        os.kill(pid, signal.SIGTERM)
        for _ in range(170):
            if not path.exists():
                break
            time.sleep(0.1)
    check("CORE_BUSY", not path.exists())
    PID.unlink()
    event(stopped=pid)


def current_plugin():
    entries = [json.loads(raw) for raw in Path("/tmp/probe-status.jsonl").read_text().splitlines()]
    return [item for item in entries if item["stage"] == "configured"][-1]


def confirm(adapter):
    state = call_api(BASE + "/plugins/" + ID + "/status")
    assert state["version"] == {"wsgi": "0.1.1", "flask": "0.1.2", "fastapi": "0.1.3"}[adapter]
    path = "/_p/" + ID + "/api/v1/demo"
    call_api(path, allowed=(401,), auth=False)
    response = call_api(path)
    assert response["actor"] == "staff" and response["trace_id"]
    proc = current_plugin()
    assert proc["kind"] == adapter
    conn = http.client.HTTPConnection("127.0.0.1", proc["port"], timeout=2)
    try:
        conn.request("GET", "/healthz")
        resp = conn.getresponse()
        assert resp.status == 200 and json.loads(resp.read()) == {"status": "ok"}
        conn.request("GET", "/api/v1/demo")
        resp = conn.getresponse()
        assert resp.status == 401 and json.loads(resp.read())["error"]["code"] == "PX_TRACE_MISSING"
    finally:
        conn.close()
    event(
        adapter=adapter,
        alive=proc["pid"],
        port=proc["port"],
        health=200,
        gateway=200,
        untrusted=401,
    )


def disable():
    proc = current_plugin()
    call_api(BASE + "/plugins/tenant-instances/" + ID + "/disable", {})
    call_api(BASE + "/plugins/" + ID + "/disable", {})
    for _ in range(50):
        if not Path("/proc/" + str(proc["pid"])).exists():
            break
        time.sleep(0.1)
    assert not Path("/proc/" + str(proc["pid"])).exists()
    import socket

    with socket.socket() as sock:
        assert sock.connect_ex(("127.0.0.1", proc["port"])) != 0
    event(disabled=proc["kind"], exit=proc["pid"], released=proc["port"])
    call_api("/_p/" + ID + "/api/v1/demo", allowed=(403, 404, 503))


def exercise():
    data = call_api(
        BASE + "/user/auth/login",
        dict(identifier="demo-owner@example.com", password=CREDENTIAL.read_text()),
    )
    HEADERS["Authorization"] = "Bearer " + data["access_token"]
    prev = None
    for seq, adapter in enumerate(["wsgi", "flask", "fastapi"], 1):
        dest = Path("/tmp/package-" + adapter)
        shutil.copytree("/p2lab/fixture", dest)
        (dest / "backend" / "bin").mkdir(parents=True)
        (dest / "entry.py").rename(dest / "backend" / "bin" / "plugin")
        shutil.copyfile("/p2lab/serve.py", dest / "backend" / "serve.py")
        (dest / "backend" / "bin" / "plugin").chmod(0o755)
        f = dest / "plugin.yaml"
        manifest = yaml.safe_load(f.read_text())
        manifest["version"] = "0.1." + str(seq)
        manifest["runtime"]["args"] = [adapter]
        f.write_text(yaml.safe_dump(manifest, allow_unicode=True, sort_keys=False))
        params = dict(src_dir=str(dest), enable=True)
        if prev is not None:
            params.update(force=True, expected_revision=prev)
        info = call_api(BASE + "/plugins/install/local", params, allowed=(200, 201))
        version = info["installed"]
        assert version["revision"] and version["version"] == manifest["version"]
        prev = version["revision"]
        event(installed=version["version"], kind=adapter, state=version["state"])
        confirm(adapter)
        if seq == 1:
            verify_users()
        disable()
    saved = Path("/tmp/package-wsgi")
    result = call_api(
        BASE + "/plugins/install/local",
        dict(src_dir=str(saved), enable=True, force=True, expected_revision=prev),
        allowed=(200, 201),
    )
    assert result["installed"]["version"] == "0.1.1"
    event(restored="0.1.1", method="original-package")
    confirm("wsgi")
    disable()
    call_api(BASE + "/plugins/" + ID + "/enable", {})
    call_api(BASE + "/plugins/tenant-instances/" + ID + "/enable", dict(enabled=True))
    confirm("wsgi")
    disable()


def verify_users():
    perms = call_api(BASE + "/iam/permissions?module=demo")
    event(
        permission_rows=[
            {k: v for k, v in row.items() if k in ("module", "resource", "action", "source")}
            for row in perms["items"]
        ][:4]
    )
    # Existing Core admin role creation accepts perm_ids only. No legacy IDs enter the SDK.
    allowed = [
        row["id"]
        for row in perms["items"]
        if row.get("source") == "plugin:" + ID
        and row["resource"] == "sample"
        and row["action"] == "read"
    ]
    assert len(allowed) == 1
    call_api(
        BASE + "/iam/roles",
        dict(scope="tenant", code="role_probe", name="P2-sample", perm_ids=allowed),
    )
    roles = call_api(BASE + "/iam/roles?scope=tenant&size=100")
    by_code = {item["code"]: item["uuid"] for item in roles["items"]}
    for role, expected in [("role_readonly", 403), ("role_probe", 200)]:
        password = secrets.token_urlsafe(32) + "aZ4!"
        account = "probe-" + role
        email = account + "@example.com"
        call_api(
            BASE + "/iam/members",
            dict(
                member=dict(username=account, display_name=account, status=1),
                user=dict(email=email, display_name=account, status=1),
                initial_password=password,
                role_uuids=[by_code[role]],
            ),
            allowed=(200, 201),
        )
        data = call_api(
            BASE + "/user/auth/login",
            dict(identifier=email, password=password),
            auth=False,
        )
        owner = HEADERS["Authorization"]
        try:
            HEADERS["Authorization"] = "Bearer " + data["access_token"]
            path = "/_p/" + ID + "/api/v1/demo"
            answer = call_api(path, allowed=(expected,))
            if expected == 200:
                assert answer["actor"] == "staff" and answer["trace_id"]
            event(staff=role, gateway=expected)
        finally:
            HEADERS["Authorization"] = owner


if __name__ == "__main__":
    if os.listdir("/sys/class/net") != ["lo"] or not Path("/.dockerenv").exists():
        raise SystemExit("PX_LAB_ISOLATION_REQUIRED")
    dict(isolated=isolated, health=health, setup=setup, stop=stop, exercise=exercise)[sys.argv[1]]()
