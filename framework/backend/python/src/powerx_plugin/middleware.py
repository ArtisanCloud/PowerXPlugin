"""Request adapters for WSGI, Flask and ASGI HTTP."""

import asyncio
import io
import json
import re
from http import HTTPStatus

from .auth import MAX_BODY, PRIVATE_HEADERS, Auth
from .config import Mode
from .context import Actor, Trace, _Scope
from .errors import PowerXError, require


def _private(key: str) -> bool:
    name = key.lower().replace("_", "-")
    return name in PRIVATE_HEADERS or name.startswith("x-powerx-")


def _error(exc: PowerXError, trace: Trace | None):
    ids = trace or Trace.new()
    data = json.dumps(
        {"error": {"code": exc.code}, "request_id": ids.request_id, "trace_id": ids.trace_id},
        separators=(",", ":"),
    ).encode("utf-8")
    headers = {
        "Content-Type": "application/json",
        "Content-Length": str(len(data)),
        "Cache-Control": "no-store",
        **ids.headers(),
    }
    return data, headers


class _Stream:
    """Do not leave request state bound between pulls, including interleaved iterators."""

    def __init__(self, response, state: _Scope):
        self._response = response
        self._state = state
        try:
            self._items = iter(response)
        except BaseException:
            self.close()
            raise

    def __iter__(self):
        return self

    def __next__(self):
        if not self._state.active:
            raise StopIteration
        try:
            with self._state.use():
                return next(self._items)
        except BaseException:
            self.close()
            raise

    def close(self):
        if not self._state.active:
            return
        try:
            with self._state.use():
                closer = getattr(self._response, "close", None)
                if closer is not None:
                    closer()
        finally:
            self._state.active = False


class WSGIMiddleware:
    def __init__(self, app, auth: Auth):
        self.app = app
        self.auth = auth

    def __call__(self, environ, start_response):
        items = [(k[5:], v) for k, v in environ.items() if k.startswith("HTTP_")]
        request = None
        child = environ.copy()
        try:
            request = self.auth.prepare(
                environ["REQUEST_METHOD"], environ.get("PATH_INFO", ""), items
            )
            body = b""
            if request.rule.actor is Actor.SERVICE and self.auth.settings.mode is Mode.DELEGATED:
                raw = environ.get("CONTENT_LENGTH", "")
                require(
                    re.fullmatch("[0-9]{1,10}", raw) and not environ.get("HTTP_TRANSFER_ENCODING"),
                    "PX_BODY_INVALID",
                    400,
                )
                length = int(raw)
                require(length <= MAX_BODY, "PX_BODY_TOO_LARGE", 413)
                body = environ["wsgi.input"].read(length)
                require(len(body) == length, "PX_BODY_INVALID", 400)
                child["wsgi.input"] = io.BytesIO(body)
            context = self.auth.authenticate(request, body)
        except PowerXError as exc:
            data, headers = _error(exc, request.trace if request else None)
            start_response(f"{exc.status} {HTTPStatus(exc.status).phrase}", list(headers.items()))
            return [data]
        for key, _ in items:
            if _private(key):
                del child["HTTP_" + key]
        state = _Scope(context)
        try:
            with state.use():
                return _Stream(self.app(child, start_response), state)
        except BaseException:
            state.active = False
            raise


def install_flask(app, auth: Auth) -> None:
    require("powerx_plugin" not in app.extensions, "PX_ALREADY_INSTALLED")
    app.wsgi_app = WSGIMiddleware(app.wsgi_app, auth)
    app.extensions["powerx_plugin"] = auth


async def _read_body(receive):
    data = bytearray()
    while True:
        message = await receive()
        require(message["type"] == "http.request", "PX_BODY_INVALID", 400)
        chunk = message.get("body", b"")
        require(len(chunk) + len(data) <= MAX_BODY, "PX_BODY_TOO_LARGE", 413)
        data.extend(chunk)
        if not message.get("more_body", False):
            return bytes(data)


def _replay(body, receive):
    first = True

    async def replay():
        nonlocal first
        if first:
            first = False
            return {"type": "http.request", "body": body, "more_body": False}
        return await receive()

    return replay


class ASGIMiddleware:
    def __init__(self, app, auth: Auth):
        self.app = app
        self.auth = auth

    async def __call__(self, scope, receive, send):
        if scope["type"] == "lifespan":
            return await self.app(scope, receive, send)
        if scope["type"] == "websocket":
            await send({"type": "websocket.close", "code": 1008})
            return
        require(scope["type"] == "http", "PX_ASGI_SCOPE_INVALID")
        original = scope["headers"]
        items = [(k.decode("latin1"), v.decode("latin1")) for k, v in original]
        request = None
        try:
            request = self.auth.prepare(scope["method"], scope["path"], items)
            body = b""
            if request.rule.actor is Actor.SERVICE and self.auth.settings.mode is Mode.DELEGATED:
                body = await _read_body(receive)
                receive = _replay(body, receive)
            context = await asyncio.to_thread(self.auth.authenticate, request, body)
        except PowerXError as exc:
            data, headers = _error(exc, request.trace if request else None)
            await send(
                {
                    "type": "http.response.start",
                    "status": exc.status,
                    "headers": [
                        (k.lower().encode("ascii"), v.encode("ascii")) for k, v in headers.items()
                    ],
                }
            )
            await send({"type": "http.response.body", "body": data})
            return
        child = dict(
            scope, headers=[(k, v) for k, v in original if not _private(k.decode("latin1"))]
        )
        state = _Scope(context)
        try:
            with state.use():
                await self.app(child, receive, send)
        finally:
            state.active = False
