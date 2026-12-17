"""Read only explicitly supplied plugin configuration, once at startup."""

import ipaddress
import json
import os
import re
import stat
from collections.abc import Mapping
from dataclasses import dataclass
from enum import StrEnum
from importlib.resources import files
from pathlib import Path
from urllib.parse import urlsplit
from uuid import UUID

from .errors import PowerXError, Secret, require

CAPABILITY_ID = re.compile(r"[a-zA-Z0-9]+(?:[._-][a-zA-Z0-9]+)+")
PREFIX = re.compile(r"(?:/[a-zA-Z0-9_-]+)+")
TOKEN = re.compile(r"[a-zA-Z0-9._~+/-]+={0,2}")


_ID_SCHEMA = json.loads(
    files(__package__).joinpath("plugin-id.schema.json").read_text(encoding="utf-8")
)


def plugin_id_ok(value: str) -> bool:
    return (
        isinstance(value, str)
        and bool(re.fullmatch(_ID_SCHEMA["pattern"], value))
        and not re.search(_ID_SCHEMA["not"]["pattern"], value)
    )


class Mode(StrEnum):
    LOCAL = "local"
    DELEGATED = "delegated"


def canonical(value: object, *, code: str = "PX_UUID_INVALID", status: int = 500) -> str:
    if isinstance(value, str) and len(value) == 36:
        try:
            parsed = UUID(value)
        except ValueError:
            pass
        else:
            if parsed.int and str(parsed) == value:
                return value
    raise PowerXError(code, status)


def required(env: Mapping[str, str], name: str) -> str:
    value = env.get(name, "")
    require(
        isinstance(value, str) and value and value.strip() == value and "\x00" not in value,
        "PX_CONFIG_MISSING",
    )
    return value


def read_secret(env: Mapping[str, str], key: str) -> Secret:
    ref = key + "_FILE"
    require((ref in env) != (key in env), "PX_SECRET_SOURCE_INVALID")
    if key in env:
        return Secret(required(env, key))
    path = Path(required(env, ref))
    require(path.is_absolute(), "PX_SECRET_FILE_INVALID")
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        with os.fdopen(fd, "rb") as source:
            file = os.fstat(source.fileno())
            require(
                stat.S_ISREG(file.st_mode)
                and not file.st_mode & 0o077
                and file.st_uid in (0, os.geteuid())
                and file.st_size <= 65536,
                "PX_SECRET_FILE_INVALID",
            )
            content = source.read(65537)
            require(len(content) <= 65536, "PX_SECRET_FILE_INVALID")
            return Secret(content.decode("utf-8").removesuffix("\n").removesuffix("\r"))
    except (OSError, UnicodeError):
        raise PowerXError("PX_SECRET_FILE_INVALID") from None


def loopback(host: str) -> bool:
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return host == "localhost"


def _host(value: str, *, grpc: bool) -> tuple[str, int | None]:
    require(re.fullmatch(r"[a-zA-Z0-9:/.\[\]_-]+", value), "PX_ENDPOINT_INVALID")
    try:
        url = urlsplit("//" + value if grpc else value)
        host, port = url.hostname, url.port
    except ValueError:
        raise PowerXError("PX_ENDPOINT_INVALID") from None
    if not host:
        raise PowerXError("PX_ENDPOINT_INVALID")
    require(
        url.path in ("", "/") and port != 0 and not url.netloc.endswith(":"),
        "PX_ENDPOINT_INVALID",
    )
    if grpc:
        require(port and not url.path, "PX_ENDPOINT_INVALID")
    else:
        require(
            url.scheme == "https" or (url.scheme == "http" and loopback(host)),
            "PX_ENDPOINT_INVALID",
        )
    return host, port


@dataclass(frozen=True, slots=True)
class HostConfig:
    gateway: str
    prefix: str
    upstream: str
    client_id: str
    secret: Secret
    audience: str
    scope: str

    def __post_init__(self) -> None:
        _host(self.gateway, grpc=False)
        _host(self.upstream, grpc=True)
        require(PREFIX.fullmatch(self.prefix), "PX_API_PREFIX_INVALID")
        require(self.audience and self.scope and isinstance(self.secret, Secret), "PX_STS_INVALID")

    @property
    def secure_grpc(self) -> bool:
        return not loopback(_host(self.upstream, grpc=True)[0])


@dataclass(frozen=True, slots=True)
class Settings:
    mode: Mode
    plugin_id: str
    port: int
    tenant_uuid: str
    host: HostConfig | None = None

    def __post_init__(self) -> None:
        require(plugin_id_ok(self.plugin_id), "PX_PLUGIN_INVALID")
        require(type(self.port) is int and 1 <= self.port <= 65535, "PX_PORT_INVALID")
        canonical(self.tenant_uuid)
        require(
            isinstance(self.mode, Mode)
            and (self.mode is Mode.DELEGATED) == (self.host is not None),
            "PX_MODE_INVALID",
        )
        if self.host is not None:
            require(
                self.host.client_id == self.plugin_id + "." + self.tenant_uuid,
                "PX_STS_BINDING_INVALID",
            )

    def delegated(self) -> HostConfig:
        if self.host is None:
            raise PowerXError("PX_HOST_REQUIRED")
        return self.host

    def log_fields(self) -> dict[str, str | int]:
        return {
            "mode": self.mode.value,
            "plugin_id": self.plugin_id,
            "port": self.port,
            "tenant_uuid": self.tenant_uuid,
        }

    @classmethod
    def read(cls, env: Mapping[str, str], *, expected_plugin: str) -> "Settings":
        port = required(env, "PORT")
        require(re.fullmatch(r"[1-9][0-9]{0,4}", port), "PX_PORT_INVALID")
        plugin = required(env, "POWERX_PLUGIN_ID")
        require(plugin == expected_plugin, "PX_PLUGIN_MISMATCH")
        mode = required(env, "POWERX_PROVIDER_MODE")
        proxy = required(env, "POWERX_PROXY")
        if (mode, proxy) == ("local", "0"):
            require(
                not any(
                    k.startswith(("POWERX_STS_", "PX_GATEWAY_", "POWERX_GRPC_UPSTREAM_"))
                    for k in env
                ),
                "PX_MODE_INVALID",
            )
            return cls(Mode.LOCAL, plugin, int(port), required(env, "POWERX_LOCAL_TENANT_UUID"))
        require(
            (mode, proxy) == ("delegated", "1") and "POWERX_LOCAL_TENANT_UUID" not in env,
            "PX_MODE_INVALID",
        )
        require(required(env, "PX_GATEWAY_AUTH_SCHEME") == "bearer", "PX_SCHEME_INVALID")
        return cls(
            Mode.DELEGATED,
            plugin,
            int(port),
            required(env, "POWERX_GRPC_UPSTREAM_TENANT_UUID"),
            HostConfig(
                required(env, "PX_GATEWAY_BASE_URL").rstrip("/"),
                required(env, "PX_GATEWAY_API_PREFIX"),
                required(env, "POWERX_GRPC_UPSTREAM_ADDRESS"),
                required(env, "POWERX_STS_CLIENT_ID"),
                read_secret(env, "POWERX_STS_CLIENT_SECRET"),
                required(env, "POWERX_STS_AUDIENCE"),
                required(env, "POWERX_STS_SCOPE"),
            ),
        )
