"""Core STS gRPC exchange, without globally registering generated proto packages."""

import base64
import math
import threading
import time
from collections.abc import Callable
from dataclasses import dataclass

import grpc
from google.protobuf import descriptor_pb2, descriptor_pool, message_factory, struct_pb2

from ._sts_contract import DESCRIPTOR
from .config import TOKEN, Settings
from .context import Trace
from .errors import PowerXError, Secret, require


def _messages():
    pool = descriptor_pool.DescriptorPool()
    pool.AddSerializedFile(struct_pb2.DESCRIPTOR.serialized_pb)
    for file in descriptor_pb2.FileDescriptorSet.FromString(base64.b64decode(DESCRIPTOR)).file:
        pool.Add(file)
    service = pool.FindServiceByName("powerx.auth.sts.v1.STSService")
    method = service.FindMethodByName("Exchange")
    return (
        f"/{service.full_name}/{method.name}",
        message_factory.GetMessageClass(method.input_type),
        message_factory.GetMessageClass(method.output_type),
    )


_METHOD, _Request, _Response = _messages()


def remaining(deadline: float) -> float:
    left = deadline - time.monotonic()
    require(math.isfinite(left) and left > 0, "PX_UPSTREAM_TIMEOUT", 504)
    return left


@dataclass(frozen=True, slots=True)
class Credential:
    value: Secret
    valid_until: float


class STS:
    """One scoped cache per instance. Invalidate on rejection, never replay an operation."""

    def __init__(self, settings: Settings, *, clock: Callable[[], float] = time.time):
        host = settings.delegated()
        self.settings = settings
        self._clock = clock
        self._lock = threading.Lock()
        self._cached: Credential | None = None
        self._closed = False
        options = [
            ("grpc.enable_retries", 0),
            ("grpc.enable_http_proxy", 0),
            ("grpc.max_receive_message_length", 65536),
        ]
        if host.secure_grpc:
            self._channel = grpc.secure_channel(
                host.upstream, grpc.ssl_channel_credentials(), options
            )
        else:
            self._channel = grpc.insecure_channel(host.upstream, options)
        self._rpc = self._channel.unary_unary(
            _METHOD,
            request_serializer=_Request.SerializeToString,
            response_deserializer=_Response.FromString,
        )

    def close(self) -> None:
        self._closed = True
        self._channel.close()
        with self._lock:
            self._cached = None

    def invalidate(self, used: Credential) -> None:
        with self._lock:
            if self._cached is used:
                self._cached = None

    def acquire(self, trace: Trace, deadline: float) -> Credential:
        require(self._lock.acquire(timeout=remaining(deadline)), "PX_UPSTREAM_TIMEOUT", 504)
        try:
            require(not self._closed, "PX_CLIENT_CLOSED", 503)
            if self._cached is None or self._clock() >= self._cached.valid_until:
                self._cached = None
                self._cached = self._exchange(trace, deadline)
            return self._cached
        finally:
            self._lock.release()

    def _exchange(self, trace, deadline):
        host = self.settings.delegated()
        req = _Request(
            client_id=host.client_id,
            client_secret=host.secret.reveal(),
            audience=host.audience,
            scope=host.scope,
            ttl_seconds=300,
        )
        req.ctx.tenant_uuid = self.settings.tenant_uuid
        req.ctx.request_id = trace.request_id
        try:
            result = self._rpc(
                req, timeout=remaining(deadline), metadata=(("x-trace-id", trace.trace_id),)
            )
        except grpc.RpcError as exc:
            if exc.code() == grpc.StatusCode.DEADLINE_EXCEEDED:
                raise PowerXError("PX_UPSTREAM_TIMEOUT", 504) from None
            if exc.code() in (grpc.StatusCode.UNAUTHENTICATED, grpc.StatusCode.PERMISSION_DENIED):
                raise PowerXError("PX_STS_DENIED", 403) from None
            raise PowerXError("PX_STS_UNAVAILABLE", 503) from None
        meta, data = result.meta, result.data
        require(meta.code not in (401, 403), "PX_STS_DENIED", 403)
        require(meta.code == 200, "PX_STS_UNAVAILABLE", 503)
        now = self._clock()
        require(
            meta.request_id == trace.request_id
            and data.token_type == "Bearer"
            and data.issuer == "powerx-sts"
            and data.subject == "client:" + host.client_id
            and data.audience == host.audience
            and data.scope == host.scope
            and 0 < data.expires_in <= req.ttl_seconds
            and 0 < data.issued_at <= now + 5
            and data.issued_at + data.expires_in > now
            and 0 < len(data.access_token) <= 16384
            and TOKEN.fullmatch(data.access_token),
            "PX_STS_INVALID",
            502,
        )
        expiry = data.issued_at + data.expires_in
        return Credential(Secret(data.access_token), expiry - min(30, data.expires_in / 10))
