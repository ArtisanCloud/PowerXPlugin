"""Launch an installed example, not an in-process HTTP mock. Bind only to loopback."""

import http.client
import json
import os
import secrets
import socket
import subprocess
import sys
import time
from contextlib import contextmanager
from pathlib import Path

import pytest
from providers import EMPLOYEE, TRACE, invocation, record, serve, staff

PROGRAM = Path(__file__).resolve().parents[1] / "examples/serve.py"
LOOPBACK = "127.0.0.1"


def fetch(port, path, headers=None):
    client = http.client.HTTPConnection(LOOPBACK, port, timeout=5)
    try:
        client.request("GET", path, headers=headers or {})
        with client.getresponse() as response:
            return response.status, json.loads(response.read())
    finally:
        client.close()


def environment(config):
    return dict(
        PATH=os.environ["PATH"],
        PYTHONPATH=os.environ.get("PYTHONPATH", ""),
        PYTHONDONTWRITEBYTECODE="1",
        PADELU_BACKGROUND_WORKERS="0",
        **config,
    )


@contextmanager
def launch(adapter, config):
    with socket.socket() as probe:
        probe.bind((LOOPBACK, 0))
        port = probe.getsockname()[1]
    command = [sys.executable, "-sPB", str(PROGRAM), adapter]
    proc = subprocess.Popen(
        command,
        stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        env=environment(dict(config, PORT=str(port))),
    )
    record(
        kind="start",
        command=command,
        child=proc.pid,
        port=port,
        mode=config["POWERX_PROVIDER_MODE"],
    )
    try:
        end = time.monotonic() + 12
        while time.monotonic() < end:
            if proc.poll() is not None:
                break
            try:
                health = fetch(port, "/healthz")
            except ConnectionRefusedError:
                time.sleep(0.025)
                continue
            assert health == (200, {"status": "ok"})
            break
        assert proc.poll() is None and time.monotonic() < end
        yield port
    finally:
        if proc.poll() is None:
            proc.terminate()
        try:
            stdout, stderr = proc.communicate(timeout=6)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.communicate(timeout=3)
            raise
        for key in ("POWERX_STS_CLIENT_SECRET", "PX_EXAMPLE_SESSION"):
            if key in config:
                assert config[key].encode() not in stdout + stderr
        assert proc.returncode == 0, stderr.decode(errors="replace")[-800:]
        with socket.socket() as probe:
            probe.settimeout(0.5)
            assert probe.connect_ex((LOOPBACK, port)) != 0
        record(kind="exit", child=proc.pid, port=port, code=proc.returncode, released=True)


@pytest.mark.parametrize("adapter", ["wsgi", "flask", "fastapi"])
def test_local_process(local_env, adapter):
    key = secrets.token_urlsafe(32)
    with launch(adapter, dict(local_env, PX_EXAMPLE_SESSION=key)) as port:
        path = "/api/v1/demo"
        assert fetch(port, path)[0] == 401
        assert fetch(port, path, EMPLOYEE)[0] == 403
        assert fetch(port, path, TRACE | {"Authorization": "Bearer " + key}) == (
            200,
            {"actor": "staff", "trace_id": "trace-1"},
        )
        assert fetch(port, path, TRACE | {"Authorization": "Bearer invalid"})[0] == 401
        assert fetch(port, "/unknown")[0] == 403
        assert fetch(port, "/healthz") == (200, {"status": "ok"})


@pytest.mark.parametrize("adapter", ["wsgi", "flask", "fastapi"])
def test_delegated_process(host_env, adapter):
    with serve(host_env) as provider:
        provider.response = lambda *args: (200, invocation("core_internal", {"result": staff()}))
        host = provider.settings.host
        env = dict(
            host_env, PX_GATEWAY_BASE_URL=host.gateway, POWERX_GRPC_UPSTREAM_ADDRESS=host.upstream
        )
        with launch(adapter, env) as port:
            path = "/api/v1/demo"
            assert fetch(port, path, TRACE | {"Authorization": "Bearer invalid"})[0] == 401
            assert fetch(port, path, EMPLOYEE) == (200, {"actor": "staff", "trace_id": "trace-1"})
            provider.response = lambda *args: (
                200,
                invocation("core_internal", {"result": dict(staff(), permissions=[])}),
            )
            status, result = fetch(port, path, EMPLOYEE)
            assert status == 403 and result == {
                "error": {"code": "PX_PERMISSION_DENIED"},
                "request_id": "request-1",
                "trace_id": "trace-1",
            }
            assert provider.exchange_count == 1
            assert len(provider.seen) == 2


def test_bad_startup(local_env):
    for env in [local_env, dict(local_env, PORT="0")]:
        proc = subprocess.run(
            [sys.executable, "-sPB", str(PROGRAM), "wsgi"],
            env=environment(env),
            stdin=subprocess.DEVNULL,
            capture_output=True,
            timeout=4,
        )
        assert proc.returncode != 0 and proc.stderr.strip() in (
            b"PX_SECRET_MISSING",
            b"PX_PORT_INVALID",
        )
