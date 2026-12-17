import asyncio
import hashlib

import httpx
import pytest
from conftest import OTHER, PLUGIN, TENANT, USER
from fastapi import FastAPI, Request
from providers import (
    CALLER,
    CAPABILITY,
    CUSTOMER,
    EMPLOYEE,
    PERMISSION,
    SERVICE,
    SERVICE_TICKET,
    TICKET,
    TRACE,
    invocation,
    membership,
    serve,
    staff,
    timestamp,
)
from werkzeug.test import Client
from werkzeug.wrappers import Response

from powerx_plugin import Actor, ASGIMiddleware, Auth, PowerXError, Rule, WSGIMiddleware, current
from powerx_plugin.client import Capability, CoreClient

RULE = Rule(Actor.SERVICE, PLUGIN + ".read", "example.read/v1", frozenset([CALLER]))
POLICY = {
    ("GET", "/api/v1/demo"): Rule(Actor.STAFF, PERMISSION),
    ("GET", "/shop"): Rule(Actor.CUSTOMER, PERMISSION),
    ("POST", "/service"): RULE,
}
CONTRACT = Capability(CAPABILITY, "catalog.query/v1", "catalog.result/v1", Actor.STAFF, PERMISSION)
BODY = b'{ "sample": 1 }'


def service():
    return dict(
        schema="powerx.iam.service-invocation/v1",
        actor_type="service_actor",
        caller_subject="client:" + CALLER + "." + TENANT,
        caller_plugin_id=CALLER,
        target_plugin_id=PLUGIN,
        capability_id=RULE.permission,
        capability_version=RULE.version,
        provider_version="0.0.1",
        capabilities_hash="a",
        protocol_hash="b",
        tenant_uuid=TENANT,
        method="POST",
        path="/service",
        body_sha256=hashlib.sha256(BODY).hexdigest(),
        request_id="request-1",
        trace_id="trace-1",
        expires_at=timestamp(60),
    )


@pytest.fixture(scope="module")
def gateway():
    from conftest import make_host_env

    with serve(make_host_env()) as stub:
        yield stub


@pytest.fixture
def bundle(gateway):
    gateway.seen.clear()
    data = dict(staff=staff(), customer=membership(), service=service())

    def reply(path, headers, body):
        if path.endswith("auth/validate"):
            return 200, {"item": data["customer"]}
        query = body["payload"]["body"]
        if query["operation"] == "resolve_request_identity":
            return 200, invocation("core_internal", {"result": data["staff"]})
        return 200, invocation("core_internal", {"result": data["service"]})

    gateway.response = reply
    with CoreClient(gateway.settings, allow=[CONTRACT]) as client:
        auth = Auth(
            client.settings,
            lambda method, path: POLICY.get((method, path)),
            host=client,
            api_prefix="/api/v1",
        )
        yield client, auth, data


def verify(auth, items=EMPLOYEE, method="GET", path="/api/v1/demo", body=b""):
    return auth.authenticate(auth.prepare(method, path, items.items()), body).authenticated()


def test_proof_wire(gateway, bundle):
    client, auth, data = bundle
    assert verify(auth).subject == USER
    path, h, body = gateway.seen[0]
    assert path == "/test/v2/tenant/invocations" and h["Authorization"] != "Bearer " + TICKET
    assert h["Authorization"] != EMPLOYEE["Authorization"] and not h.get(
        "X-PowerX-Identity-Context"
    )
    assert all(h[k] == v for k, v in TRACE.items())
    assert body == dict(
        capability_id="com.corex.iam.identity_context.service_read",
        preferred_protocol="core_internal",
        payload={
            "body": {
                "operation": "resolve_request_identity",
                "request": {
                    "schema": "powerx.iam.plugin-request-identity-query/v1",
                    "context_ticket": TICKET,
                },
            }
        },
    )
    assert verify(auth, CUSTOMER, path="/shop").actor is Actor.CUSTOMER
    assert verify(auth, SERVICE, "POST", "/service", BODY).actor is Actor.SERVICE
    query = gateway.seen[-1][2]["payload"]["body"]
    assert query == dict(
        operation="resolve_service_invocation",
        request=dict(
            schema="powerx.iam.service-invocation-query/v1",
            invocation_ticket=SERVICE_TICKET,
            capability_id=RULE.permission,
            capability_version=RULE.version,
            method="POST",
            path="/service",
            body_sha256=hashlib.sha256(BODY).hexdigest(),
        ),
    )
    for k in list(data["staff"]):
        value = data["staff"].pop(k)
        with pytest.raises(PowerXError):
            verify(auth)
        data["staff"][k] = value


@pytest.mark.parametrize(
    ("kind", "key", "bad"),
    [
        ("staff", "tenant_uuid", OTHER),
        ("staff", "plugin_id", CALLER),
        ("staff", "user_uuid", "34"),
        ("staff", "source_method", "POST"),
        ("staff", "source_required_permission", "other"),
        # The host uses the business permission, not the route registration key.
        ("staff", "source_required_permission", "demo.sample_api:read"),
        ("staff", "source_trace_id", "wrong"),
        ("staff", "source_request_id", "wrong"),
        ("staff", "source_path", "/other"),
        ("staff", "transport", "ws_grant"),
        ("staff", "member_uuid", None),
        ("staff", "is_root", 1),
        ("staff", "roles", None),
        ("staff", "permissions", []),
        ("staff", "mode", "local"),
        ("staff", "proof_expires_at", "past"),
        ("staff", "user_session_expires_at", "past"),
        ("staff", "proof_expires_at", "2030-01-01"),
        ("staff", "perms_hash", ""),
        ("staff", "roles", [{}]),
        ("customer", "tenant_uuid", OTHER),
        ("customer", "customer_uuid", "11"),
        ("customer", "membership_uuid", ""),
        ("customer", "status", "disabled"),
        ("customer", "expires_at", "past"),
        ("customer", "scopes", []),
        ("service", "tenant_uuid", OTHER),
        ("service", "target_plugin_id", CALLER),
        ("service", "caller_plugin_id", PLUGIN),
        ("service", "actor_type", "staff"),
        ("service", "method", "GET"),
        ("service", "path", "/different"),
        ("service", "body_sha256", "bad"),
        ("service", "capability_version", "v0"),
        ("service", "capability_id", "other"),
        ("service", "trace_id", "wrong"),
        ("service", "request_id", "wrong"),
        ("service", "expires_at", "past"),
    ],
)
def test_mismatch(bundle, kind, key, bad):
    _, auth, data = bundle
    data[kind][key] = timestamp(-1) if bad == "past" else bad
    with pytest.raises(PowerXError):
        if kind == "staff":
            verify(auth)
        elif kind == "customer":
            verify(auth, CUSTOMER, path="/shop")
        else:
            verify(auth, SERVICE, "POST", "/service", BODY)


def test_auth_conflicts(gateway, bundle):
    _, auth, _ = bundle
    for headers in [
        EMPLOYEE | CUSTOMER,
        EMPLOYEE | SERVICE,
        TRACE,
        EMPLOYEE | {"X-PowerX-Tenant": OTHER},
        EMPLOYEE | {"X-PowerX-Identity-Context": "pxctx_v1_x"},
        EMPLOYEE | {"X-PowerX-CTX": "forged"},
        EMPLOYEE | {"tenant_uuid": OTHER},
    ]:
        with pytest.raises(PowerXError):
            verify(auth, headers)
    assert not gateway.seen


def test_body_replay_and_limit(bundle):
    _, auth, _ = bundle
    received = []

    def run(environ, start):
        assert not any(k.startswith("HTTP_X_POWERX") for k in environ)
        received.append((current().authenticated().subject, environ["wsgi.input"].read()))
        start("200 OK", [])
        return [b"ok"]

    c = Client(WSGIMiddleware(run, auth), Response)
    assert c.post("/service", headers=SERVICE, data=BODY).status_code == 200
    assert c.post("/service", headers=SERVICE, data=b"{}").status_code == 403
    assert c.post("/service", headers=SERVICE, data=b"x" * (2**20 + 1)).status_code == 413
    api = FastAPI()
    api.add_middleware(ASGIMiddleware, auth=auth)

    @api.post("/service")
    async def handler(req: Request):
        assert "x-powerx-service-invocation" not in req.headers
        received.append((current().authenticated().subject, await req.body()))
        return {}

    async def send():
        async def chunks():
            yield BODY[:3]
            yield BODY[3:]

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=api), base_url="http://test"
        ) as a:
            assert (await a.post("/service", headers=SERVICE, content=chunks())).status_code == 200
            assert (
                await a.post("/service", headers=SERVICE, content=b"x" * (2**20 + 1))
            ).status_code == 413

    asyncio.run(send())
    assert received == [(CALLER, BODY)] * 2


def test_allowed_call(gateway, bundle):
    client, auth, _ = bundle
    provider = gateway.response
    executions = {}
    actions = []
    overrides = {}
    status = 200

    def reply(path, headers, body):
        if body is None or body["capability_id"] != CAPABILITY:
            return provider(path, headers, body)
        actions.append(body)
        if status != 200:
            return status, b""
        item = body["payload"]["body"]
        key = item["idempotency_key"]
        if key in executions and executions[key] != item:
            return 409, b""
        executions.setdefault(key, item)
        return 200, invocation(
            "rest", {"schema": "catalog.result/v1", "sample": item["sample"]}
        ) | overrides

    gateway.response = reply

    def invoke(payload=None, cap=CAPABILITY, key="same-action"):
        return client.invoke(
            cap, {"sample": "one"} if payload is None else payload, idempotency_key=key
        )

    with pytest.raises(PowerXError, match="PX_NO_REQUEST"):
        invoke()

    def app(environ, start):
        nonlocal status
        try:
            for cap in ["org.example.unapproved", "com.corex.iam.identity_context.service_read"]:
                with pytest.raises(PowerXError, match="PX_CAPABILITY_DENIED"):
                    invoke(cap=cap)
            with pytest.raises(PowerXError, match="PX_IDEMPOTENCY_REQUIRED"):
                invoke(key="")
            for key in ("tenant_uuid", "headers", "context", "schema", "idempotency_key"):
                with pytest.raises(PowerXError, match="PX_BODY_INVALID"):
                    invoke({key: "override"})
            assert not actions
            first = invoke()
            assert invoke() == first == {"schema": "catalog.result/v1", "sample": "one"}
            assert len(actions) == 2 and len(executions) == 1
            assert actions[0] == {
                "capability_id": CAPABILITY,
                "preferred_protocol": "rest",
                "trace_id": "trace-1",
                "idempotency_key": "same-action",
                "payload": {
                    "body": {
                        "schema": "catalog.query/v1",
                        "idempotency_key": "same-action",
                        "sample": "one",
                    }
                },
            }
            with pytest.raises(PowerXError, match="PX_UPSTREAM_CONFLICT"):
                invoke({"sample": "different"})
            assert len(actions) == 3 and len(executions) == 1
            for key, value, error in [
                ("protocol_used", "grpc", "PX_PROTOCOL_MISMATCH"),
                ("status", "failed", "PX_INVOCATION_INCOMPLETE"),
                ("fallback_used", True, "PX_PROTOCOL_MISMATCH"),
                ("trace_id", "other", "PX_TRACE_MISMATCH"),
                ("result", {"schema": "other/v2"}, "PX_VERSION_MISMATCH"),
            ]:
                overrides[key] = value
                with pytest.raises(PowerXError, match=error):
                    invoke()
                overrides.clear()
            for response_status, error in [
                (403, "PX_UPSTREAM_FORBIDDEN"),
                (504, "PX_UPSTREAM_TIMEOUT"),
            ]:
                status = response_status
                before = len(actions)
                with pytest.raises(PowerXError, match=error):
                    invoke()
                assert len(actions) == before + 1
        finally:
            status = 200
        start("200 OK", [])
        return [b"ok"]

    assert (
        Client(WSGIMiddleware(app, auth), Response)
        .get("/api/v1/demo", headers=EMPLOYEE)
        .status_code
        == 200
    )

    def wrong_actor(environ, start):
        with pytest.raises(PowerXError, match="PX_ACTOR_FORBIDDEN"):
            invoke()
        start("200 OK", [])
        return [b"ok"]

    assert (
        Client(WSGIMiddleware(wrong_actor, auth), Response)
        .get("/shop", headers=CUSTOMER)
        .status_code
        == 200
    )
