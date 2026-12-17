import asyncio
import json
import time
from dataclasses import replace

import httpx
import pytest
from conftest import MEMBER, OTHER, TENANT, USER
from fastapi import FastAPI, Request
from flask import Flask, request
from werkzeug.test import Client, EnvironBuilder
from werkzeug.wrappers import Response

from powerx_plugin import (
    PUBLIC,
    Actor,
    ASGIMiddleware,
    Auth,
    PowerXError,
    Principal,
    Rule,
    WSGIMiddleware,
    current,
    install_flask,
)

READ = Rule(Actor.STAFF, "demo.sample:read")
PATH = "/demo"
AUTH = {"Authorization": "Bearer session", "X-Trace-ID": "test-1", "X-Request-ID": "test-2"}


def none_active():
    with pytest.raises(PowerXError, match="PX_NO_REQUEST"):
        current()


def staff():
    return Principal(
        Actor.STAFF, TENANT, USER, frozenset(["demo.sample:read"]), time.time() + 60, MEMBER
    )


def routes(method, path):
    return {("GET", PATH): READ, ("GET", "/health"): PUBLIC}.get((method, path))


@pytest.fixture
def auth(local):
    def lookup(credential):
        match credential.reveal():
            case "session":
                return staff()
            case "two":
                return replace(staff(), subject=OTHER)
            case "expired":
                return replace(staff(), expires_at=time.time() - 1)
            case "cross":
                return replace(staff(), tenant_uuid=OTHER)
            case "root":
                return replace(staff(), permissions=frozenset(), is_root=True, member_uuid=None)
            case "wrong":
                return replace(staff(), actor=Actor.CUSTOMER)
            case "failed":
                raise ValueError("sensitive-test")
            case _:
                return None

    return Auth(local, routes, local=lookup)


def app(environ, start_response):
    start_response("200 OK", [("Content-Type", "application/json")])
    assert "HTTP_AUTHORIZATION" not in environ
    if environ["PATH_INFO"] == "/health":
        assert current().principal is None
        return [b"{}"]
    return [json.dumps(current().log_fields()).encode()]


def client_set(auth):
    wsgi = Client(WSGIMiddleware(app, auth), Response)
    flask = Flask(__name__)
    flask.config.update(TESTING=True)
    install_flask(flask, auth)

    @flask.get(PATH)
    def index():
        assert "Authorization" not in request.headers
        return current().log_fields()

    api = FastAPI()
    api.add_middleware(ASGIMiddleware, auth=auth)

    @api.get(PATH)
    async def index_api(req: Request):
        assert "authorization" not in req.headers
        return current().log_fields()

    return wsgi, flask.test_client(), api


@pytest.mark.parametrize(
    ("token", "status", "error"),
    [
        ("session", 200, None),
        ("unknown", 401, "PX_IDENTITY_REQUIRED"),
        ("expired", 401, "PX_IDENTITY_EXPIRED"),
        ("cross", 403, "PX_TENANT_FORBIDDEN"),
        ("root", 403, "PX_PERMISSION_DENIED"),
        ("wrong", 403, "PX_ACTOR_FORBIDDEN"),
        ("failed", 503, "PX_VERIFIER_UNAVAILABLE"),
    ],
)
def test_parity(auth, token, status, error):
    headers = AUTH | {"Authorization": "Bearer " + token}
    wsgi, flask, api = client_set(auth)

    async def invoke():
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=api), base_url="http://test"
        ) as c:
            r = await c.get(PATH, headers=headers)
            none_active()
            return r.status_code, r.json()

    responses = [
        (r.status_code, r.json)
        for r in (wsgi.get(PATH, headers=headers), flask.get(PATH, headers=headers))
    ]
    responses.append(asyncio.run(invoke()))
    assert all(item == responses[0] for item in responses)
    assert responses[0][0] == status
    data = responses[0][1]
    assert "sensitive-test" not in str(data)
    assert data["trace_id"] == "test-1" and data["request_id"] == "test-2"
    if error:
        assert data["error"] == {"code": error}
    else:
        assert data["tenant_uuid"] == TENANT and data["actor"] == "staff"
    none_active()


@pytest.mark.parametrize(
    "header",
    [
        "X-PowerX-CTX",
        "X-PowerX-User-UUID",
        "X-Member-UUID",
        "X-PowerX-Service-Invocation",
        "tenant_uuid",
        "X-PowerX-Tenant",
        "X-Customer-Token",
        "X-PowerX-Identity-Context",
    ],
)
def test_local_no_host(auth, header):
    c = Client(WSGIMiddleware(app, auth), Response)
    assert c.get(PATH, headers=AUTH | {header: "forged"}).status_code in (400, 403)
    assert c.get(PATH).status_code == 401
    assert c.get("/health").status_code == 200
    assert c.post(PATH, headers=AUTH).status_code == 403
    assert c.get(PATH, headers=AUTH).status_code == 200
    none_active()


def test_bad_headers(auth):
    for items in [
        [("Authorization", "Bearer x"), ("AUTHORIZATION", "Bearer y")],
        [("X-Trace-ID", "invalid\r\n")],
        [("X-Trace-ID", "id,conflict")],
        [("X-Request-ID", "long" * 80)],
    ]:
        with pytest.raises(PowerXError):
            auth.prepare("GET", PATH, items)
    for path in ["/a//demo", "/a/../demo", "/./demo", "demo", "/demo?x"]:
        with pytest.raises(PowerXError, match="PX_PATH_INVALID"):
            auth.prepare("GET", path, [])


@pytest.mark.parametrize("failure", ["app", "iter", "first", "body", "close", "abort", "success"])
def test_wsgi_lifetime(auth, failure):
    closed = []

    def fail(where):
        if failure == where:
            raise RuntimeError(where)

    class Stream:
        def __iter__(self):
            fail("iter")
            return self.chunks()

        def chunks(self):
            fail("first")
            yield current().authenticated().subject.encode()
            fail("body")
            yield b"!"

        def close(self):
            closed.append(current().trace.trace_id)
            fail("close")

    def streaming(environ, start_response):
        assert current().authenticated().subject == USER
        fail("app")
        return Stream()

    middleware = WSGIMiddleware(streaming, auth)
    env = EnvironBuilder(path=PATH, headers=AUTH).get_environ()
    try:
        it = middleware(env, None)
        none_active()
        if failure != "abort":
            assert next(it) == USER.encode()
            none_active()
            assert list(it) == [b"!"]
        it.close()
        it.close()
        assert failure in ("abort", "success")
    except RuntimeError as exc:
        assert str(exc) == failure
    assert closed == ([] if failure == "app" else ["test-1"])
    none_active()


def test_flask_teardown(auth):
    web = Flask(__name__)
    web.config.update(TESTING=True)
    install_flask(web, auth)
    with pytest.raises(PowerXError, match="PX_ALREADY_INSTALLED"):
        install_flask(web, auth)
    calls = []

    @web.get(PATH)
    def index():
        raise RuntimeError

    @web.teardown_request
    def teardown(exc):
        calls.append(current().authenticated().subject)

    with pytest.raises(RuntimeError):
        web.test_client().get(PATH, headers=AUTH)
    assert calls == [USER]
    none_active()


def test_asgi_interleaving(auth):
    async def run():
        loop = asyncio.get_running_loop()
        ready = asyncio.Event()
        ids = set()

        class Provider:
            def __call__(self, key):
                with pytest.raises(RuntimeError):
                    asyncio.get_running_loop()
                return auth.local(key)

        api = FastAPI()
        api.add_middleware(ASGIMiddleware, auth=Auth(auth.settings, routes, local=Provider()))

        @api.get(PATH)
        async def handle():
            ctx = current()
            ids.add(ctx.trace.request_id)
            if len(ids) == 24:
                ready.set()
            await asyncio.wait_for(ready.wait(), timeout=5)
            assert asyncio.get_running_loop() is loop
            return [current().authenticated().subject, current().trace.request_id]

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=api), base_url="http://test"
        ) as c:

            async def get(i):
                key = "session" if i % 2 else "two"
                r = await c.get(
                    PATH, headers={"Authorization": f"Bearer {key}", "X-Request-ID": str(i)}
                )
                assert r.json() == [USER if i % 2 else OTHER, str(i)]
                none_active()

            await asyncio.gather(*(get(i) for i in range(24)))

    asyncio.run(run())


def test_asgi_cancel_and_child_scope(auth):
    async def run():
        pending = asyncio.Event()
        done = asyncio.Event()
        children = []

        async def child():
            await done.wait()
            none_active()

        async def handler(scope, receive, send):
            children.append(asyncio.create_task(child()))
            pending.set()
            await done.wait()

        async def dispatch():
            try:
                await ASGIMiddleware(handler, auth)(
                    {
                        "type": "http",
                        "headers": [(b"authorization", b"Bearer session")],
                        "method": "GET",
                        "path": PATH,
                    },
                    None,
                    None,
                )
            finally:
                none_active()

        task = asyncio.create_task(dispatch())
        await asyncio.wait_for(pending.wait(), timeout=5)
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        done.set()
        await asyncio.gather(*children)

    asyncio.run(run())


def test_asgi_lifespan_and_websocket_boundary(auth):
    calls = []
    sent = []

    async def app(scope, receive, send):
        calls.append(scope["type"])
        none_active()
        await send({"type": "lifespan.startup.complete"})

    async def send(message):
        sent.append(message)

    async def run():
        middleware = ASGIMiddleware(app, auth)
        await middleware({"type": "lifespan"}, None, send)
        await middleware({"type": "websocket"}, None, send)
        with pytest.raises(PowerXError, match="PX_ASGI_SCOPE_INVALID"):
            await middleware({"type": "unclassified"}, None, send)
        none_active()

    asyncio.run(run())
    assert calls == ["lifespan"]
    assert sent == [
        {"type": "lifespan.startup.complete"},
        {"type": "websocket.close", "code": 1008},
    ]


def test_wsgi_interleaved_streams(auth):
    def stream(environ, start_response):
        for _ in range(2):
            yield current().authenticated().subject.encode()

    handler = WSGIMiddleware(stream, auth)
    first, second = (
        handler(
            EnvironBuilder(path=PATH, headers={"Authorization": "Bearer " + token}).get_environ(),
            None,
        )
        for token in ("session", "two")
    )
    for _ in range(2):
        assert next(first) == USER.encode()
        none_active()
        assert next(second) == OTHER.encode()
        none_active()
    first.close()
    second.close()
    assert list(second) == list(first) == []
    none_active()
