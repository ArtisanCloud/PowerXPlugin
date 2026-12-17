"""Synthetic providers on ephemeral loopback ports. No runtime environment input."""

import json
import os
import secrets
import socket
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from datetime import UTC, datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import grpc
from conftest import MEMBER, PLUGIN, TENANT, USER

from powerx_plugin import Settings
from powerx_plugin.sts import _Request, _Response

CAPABILITY = "org.example.catalog.query"
CALLER = "org.example.consumer"
PERMISSION = "demo.sample:read"
TICKET = "pxctx_v1_" + secrets.token_urlsafe(32)
SERVICE_TICKET = "pxsvc_v1_" + secrets.token_urlsafe(32)
CUSTOMER_TOKEN = secrets.token_urlsafe(24)
TRACE = {"X-Request-ID": "request-1", "X-Trace-ID": "trace-1"}
EMPLOYEE = {
    **TRACE,
    "X-PowerX-Tenant": TENANT,
    "tenant_uuid": TENANT,
    "X-PowerX-Plugin-Id": PLUGIN,
    "X-PowerX-Identity-Context": TICKET,
    "Authorization": "Bearer " + secrets.token_urlsafe(20),
}
SERVICE = {**TRACE, "X-PowerX-Service-Invocation": SERVICE_TICKET}
CUSTOMER = {**TRACE, "X-Customer-Token": CUSTOMER_TOKEN}


def timestamp(offset):
    return datetime.fromtimestamp(time.time() + offset, tz=UTC).isoformat().replace("+00:00", "Z")


def record(**fields):
    target = os.environ.get("PX_TEST_REPORT")
    if target:
        with open(target, "a") as stream:
            stream.write(json.dumps(dict(pid=os.getpid(), ppid=os.getppid(), **fields)) + "\n")


def staff():
    return dict(
        schema="powerx.iam.plugin-request-identity/v1",
        mode="delegated",
        plugin_id=PLUGIN,
        tenant_uuid=TENANT,
        user_uuid=USER,
        member_uuid=MEMBER,
        is_root=False,
        roles=["reader"],
        permissions=[PERMISSION],
        policy_version="v1",
        perms_hash="abc",
        source_method="GET",
        source_path="/demo",
        source_required_permission=PERMISSION,
        source_request_id="request-1",
        source_trace_id="trace-1",
        trace_id="trace-internal",
        transport="http",
        proof_expires_at=timestamp(30),
        user_session_expires_at=timestamp(600),
    )


def membership():
    return dict(
        tenant_uuid=TENANT,
        customer_uuid=USER,
        membership_uuid=MEMBER,
        status="active",
        roles=["member"],
        scopes=[PERMISSION],
    )


def invocation(protocol, result):
    return dict(
        status="completed",
        protocol_used=protocol,
        fallback_used=False,
        trace_id="trace-1",
        result=result,
    )


class Stub:
    def __init__(self, env):
        self.env = env
        self.exchange_count = 0
        self.token = None
        self.rpc_code = 200
        self.rpc_fields = {}
        self.rpc_delay = 0
        self.seen = []
        self.observed = {}
        self.clock = time.time()
        self.response = None
        self.http_delay = 0

    def exchange(self, req, context):
        self.exchange_count += 1
        if self.rpc_delay:
            time.sleep(self.rpc_delay)
        if (
            req.client_secret != self.env["POWERX_STS_CLIENT_SECRET"]
            or req.client_id != PLUGIN + "." + TENANT
        ):
            context.abort(grpc.StatusCode.UNAUTHENTICATED, "PX_MOCK_DENIED")
        if (
            req.ctx.tenant_uuid != TENANT
            or not req.ctx.request_id
            or req.HasField("actor")
            or req.subject_token
        ):
            context.abort(grpc.StatusCode.PERMISSION_DENIED, "PX_MOCK_ACTOR")
        self.token = secrets.token_urlsafe(30)
        response = _Response()
        response.meta.code = self.rpc_code
        response.meta.request_id = req.ctx.request_id
        data = response.data
        data.access_token = self.token
        data.token_type = "Bearer"
        data.expires_in = req.ttl_seconds
        data.issued_at = int(self.clock)
        data.issuer = "powerx-sts"
        data.subject = "client:" + req.client_id
        data.audience = req.audience
        data.scope = req.scope
        for key, value in self.rpc_fields.items():
            setattr(data, key, value)
        return response

    def handler(self):
        stub = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_POST(self):
                n = int(self.headers.get("Content-Length", 0))
                body = self.rfile.read(n)
                request = (self.path, self.headers, json.loads(body) if body else None)
                stub.seen.append(request)
                if stub.http_delay:
                    time.sleep(stub.http_delay)
                if (
                    stub.token is None
                    or self.headers.get("Authorization") != "Bearer " + stub.token
                ):
                    result = 401, b""
                elif self.path.startswith("/test/v2/") and stub.response:
                    result = stub.response(*request)
                else:
                    result = 404, b""
                status, payload = result
                data = (
                    payload
                    if isinstance(payload, bytes)
                    else json.dumps({"code": 200, "data": payload}).encode()
                )
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                if status == 307:
                    self.send_header("Location", "/redirected")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                try:
                    self.wfile.write(data)
                except (BrokenPipeError, ConnectionResetError):
                    pass

        return Handler


@contextmanager
def serve(env):
    stub = Stub(env)
    with (
        ThreadPoolExecutor(max_workers=4) as pool,
        ThreadingHTTPServer(("127.0.0.1", 0), stub.handler()) as server,
    ):
        server.daemon_threads = False
        worker = threading.Thread(target=server.serve_forever, args=(0.02,))
        rpc = grpc.server(pool)
        rpc.add_generic_rpc_handlers(
            [
                grpc.method_handlers_generic_handler(
                    "powerx.auth.sts.v1.STSService",
                    {
                        "Exchange": grpc.unary_unary_rpc_method_handler(
                            stub.exchange,
                            request_deserializer=_Request.FromString,
                            response_serializer=_Response.SerializeToString,
                        )
                    },
                )
            ]
        )
        port = rpc.add_insecure_port("127.0.0.1:0")
        stub.settings = Settings.read(
            dict(
                env,
                PX_GATEWAY_BASE_URL=f"http://127.0.0.1:{server.server_port}",
                POWERX_GRPC_UPSTREAM_ADDRESS=f"127.0.0.1:{port}",
            ),
            expected_plugin=PLUGIN,
        )
        rpc.start()
        worker.start()
        record(kind="synthetic", http=server.server_port, grpc=port)
        try:
            yield stub
        finally:
            server.shutdown()
            worker.join(3)
            assert not worker.is_alive()
            assert rpc.stop(0).wait(3)
    for released in (port, server.server_port):
        with socket.socket() as probe:
            probe.settimeout(1)
            assert probe.connect_ex(("127.0.0.1", released)) != 0
    record(kind="released", http=server.server_port, grpc=port)
