"""Bound Core gateway transport. No redirects, environment proxies or implicit retries."""

import http.client
import json
import math
import time
from urllib.parse import urlsplit

from .config import TOKEN, Settings
from .context import Trace
from .errors import PowerXError, Secret, deny, require
from .sts import STS, remaining

LIMIT = 1 << 20
BAD = "PX_UPSTREAM_INVALID"
PATHS = frozenset(
    (
        "/tenant/invocations",
        "/tenant/customer/auth/login",
        "/tenant/customer/auth/validate",
        "/tenant/customer/memberships:resolve",
    )
)


def _object(pairs):
    data = {}
    for k, v in pairs:
        require(k not in data, BAD, 502)
        data[k] = v
    return data


def _invalid(_):
    deny(BAD, 502)


def checked(data: object) -> dict:
    if not isinstance(data, dict):
        deny(BAD, 502)
    return data


def _parse(raw: bytes) -> dict:
    try:
        envelope = checked(
            json.loads(raw.decode("utf-8"), object_pairs_hook=_object, parse_constant=_invalid)
        )
    except (ValueError, RecursionError):
        raise PowerXError(BAD, 502) from None
    require(type(envelope.get("code")) is int and envelope["code"] == 200, BAD, 502)
    return checked(envelope.get("data"))


class Gateway:
    def __init__(self, settings: Settings, sts: STS, *, timeout: float):
        host = settings.delegated()
        require(sts.settings == settings, "PX_HOST_REQUIRED")
        require(math.isfinite(timeout) and 0 < timeout <= 60, "PX_TIMEOUT_INVALID")
        self.timeout = timeout
        self.sts = sts
        self._origin = urlsplit(host.gateway)
        self._prefix = host.prefix

    def post(
        self,
        path: str,
        trace: Trace,
        payload: dict | None = None,
        *,
        customer: Secret | None = None,
    ) -> dict:
        require(path in PATHS, "PX_ENDPOINT_INVALID")
        deadline = time.monotonic() + self.timeout
        headers = {"Accept": "application/json", **trace.headers()}
        body = None
        if payload is not None:
            try:
                body = json.dumps(payload, allow_nan=False, separators=(",", ":")).encode("utf-8")
            except (ValueError, TypeError, RecursionError):
                raise PowerXError("PX_BODY_INVALID", 400) from None
            require(len(body) <= LIMIT, "PX_BODY_TOO_LARGE", 413)
            headers["Content-Type"] = "application/json"
        if customer:
            value = customer.reveal()
            require(len(value) <= 16384 and TOKEN.fullmatch(value), "PX_CREDENTIAL_INVALID", 401)
            headers["X-PowerX-Customer-Authorization"] = "Bearer " + value
        credential = self.sts.acquire(trace, deadline)
        headers["Authorization"] = "Bearer " + credential.value.reveal()
        factory = (
            http.client.HTTPSConnection
            if self._origin.scheme == "https"
            else http.client.HTTPConnection
        )
        host = self._origin.hostname
        if not host:
            deny("PX_ENDPOINT_INVALID", 500)
        conn = factory(host, self._origin.port, timeout=remaining(deadline))
        try:
            conn.request("POST", self._prefix + path, body=body, headers=headers)
            conn.sock.settimeout(remaining(deadline))
            with conn.getresponse() as response:
                status = response.status
                if status == 401:
                    self.sts.invalidate(credential)
                    deny("PX_UPSTREAM_UNAUTHORIZED", 401)
                if status == 403:
                    deny("PX_UPSTREAM_FORBIDDEN", 403)
                if status in (408, 504):
                    deny("PX_UPSTREAM_TIMEOUT", 504)
                if status in (400, 404, 409, 422, 429):
                    deny(
                        {
                            400: "PX_UPSTREAM_INVALID_REQUEST",
                            404: "PX_UPSTREAM_NOT_FOUND",
                            409: "PX_UPSTREAM_CONFLICT",
                            422: "PX_UPSTREAM_UNPROCESSABLE",
                            429: "PX_UPSTREAM_LIMIT",
                        }[status],
                        status,
                    )
                require(status < 500, "PX_UPSTREAM_UNAVAILABLE", 503)
                require(
                    status == 200
                    and response.headers.get_content_type() == "application/json"
                    and not response.getheader("Content-Encoding"),
                    BAD,
                    502,
                )
                require(response.length is None or response.length <= LIMIT, BAD, 502)
                buffer = bytearray()
                while True:
                    budget = remaining(deadline)
                    if conn.sock is not None:
                        conn.sock.settimeout(budget)
                    chunk = response.read1(min(65536, LIMIT + 1 - len(buffer)))
                    if not chunk:
                        break
                    buffer.extend(chunk)
                    require(len(buffer) <= LIMIT, BAD, 502)
                require(response.length in (0, None), BAD, 502)
                remaining(deadline)
                return _parse(bytes(buffer))
        except TimeoutError:
            raise PowerXError("PX_UPSTREAM_TIMEOUT", 504) from None
        except (OSError, http.client.HTTPException):
            raise PowerXError("PX_UPSTREAM_UNAVAILABLE", 503) from None
        finally:
            conn.close()
