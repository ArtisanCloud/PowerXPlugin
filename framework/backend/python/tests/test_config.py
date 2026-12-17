import os

import pytest
from conftest import OTHER, PLUGIN, TENANT

from powerx_plugin import Mode, PowerXError, Settings


def read(env):
    return Settings.read(env, expected_plugin=PLUGIN)


def test_local(local):
    assert local.mode is Mode.LOCAL and local.host is None and local.port == 19191
    assert local.log_fields() == dict(
        mode="local", plugin_id=PLUGIN, port=19191, tenant_uuid=TENANT
    )


def test_delegated(host_env):
    settings = read(host_env)
    assert settings.mode is Mode.DELEGATED and not settings.host.secure_grpc
    assert settings.host.prefix == "/test/v2"
    assert settings.host.secret.reveal() == host_env["POWERX_STS_CLIENT_SECRET"]
    assert settings.host.secret.reveal() not in repr(
        (settings, settings.host.secret, settings.log_fields())
    )
    for k in host_env:
        with pytest.raises(PowerXError) as ex:
            read({key: v for key, v in host_env.items() if key != k})
        assert settings.host.secret.reveal() not in repr(ex.value)


@pytest.mark.parametrize(
    ("key", "value"),
    [
        ("PORT", "0"),
        ("PORT", "+39"),
        ("PORT", "65536"),
        ("PORT", " 23"),
        ("PORT", "123\n"),
        ("POWERX_PLUGIN_ID", "org.other"),
        ("POWERX_PROXY", "0"),
        ("POWERX_PROVIDER_MODE", "local"),
        ("POWERX_LOCAL_TENANT_UUID", TENANT),
        ("POWERX_GRPC_UPSTREAM_TENANT_UUID", OTHER),
        ("POWERX_GRPC_UPSTREAM_TENANT_UUID", "1"),
        ("POWERX_GRPC_UPSTREAM_TENANT_UUID", TENANT.upper()),
        ("POWERX_GRPC_UPSTREAM_TENANT_UUID", "00000000-0000-0000-0000-000000000000"),
        ("POWERX_STS_CLIENT_ID", PLUGIN + ".1"),
        ("POWERX_STS_CLIENT_SECRET", " "),
        ("PX_GATEWAY_API_PREFIX", "/a/../bad"),
        ("PX_GATEWAY_API_PREFIX", "/a//b"),
        ("PX_GATEWAY_AUTH_SCHEME", "apikey"),
        ("PX_GATEWAY_BASE_URL", "http://outside.invalid"),
        ("PX_GATEWAY_BASE_URL", "https://user:secret@invalid.test"),
        ("PX_GATEWAY_BASE_URL", "https://test/api"),
        ("PX_GATEWAY_BASE_URL", "https://test?api"),
        ("PX_GATEWAY_BASE_URL", "https://[::1"),
        ("POWERX_GRPC_UPSTREAM_ADDRESS", "unix:///tmp/invalid"),
        ("POWERX_GRPC_UPSTREAM_ADDRESS", "127.0.0.1:0"),
        ("POWERX_GRPC_UPSTREAM_ADDRESS", "test.invalid:99999"),
    ],
)
def test_invalid_host(host_env, key, value):
    with pytest.raises(PowerXError):
        read(host_env | {key: value})


def test_secret_file(host_env, tmp_path):
    secret = host_env.pop("POWERX_STS_CLIENT_SECRET")
    p = tmp_path / "secret"
    p.write_text(secret + "\n")
    p.chmod(0o600)
    key = "POWERX_STS_CLIENT_SECRET_FILE"
    host_env[key] = str(p)
    assert read(host_env).host.secret.reveal() == secret
    alias = tmp_path / "alias"
    alias.symlink_to(p)
    pipe = tmp_path / "fifo"
    os.mkfifo(pipe)
    for path in [alias, pipe, tmp_path, p.name, tmp_path / "missing"]:
        with pytest.raises(PowerXError):
            read(host_env | {key: str(path)})
    with pytest.raises(PowerXError):
        read(host_env | {"POWERX_STS_CLIENT_SECRET": secret})
    p.chmod(0o644)
    with pytest.raises(PowerXError):
        read(host_env)


def test_no_cross_mode(local_env, host_env):
    for k in host_env.keys() - local_env.keys():
        with pytest.raises(PowerXError):
            read(local_env | {k: host_env[k]})
    assert read(host_env | {"POWERX_GRPC_UPSTREAM_ADDRESS": "core.invalid:8233"}).host.secure_grpc


@pytest.mark.parametrize(
    "plugin", ["single", "com.powerx.plugins.demo", "third-party.x-1", "acme" + "a" * 201 + ".demo"]
)
def test_id_schema(local_env, plugin):
    assert (
        Settings.read(local_env | {"POWERX_PLUGIN_ID": plugin}, expected_plugin=plugin).plugin_id
        == plugin
    )


@pytest.mark.parametrize(
    "plugin",
    [
        "com.powerx.plugin",
        "com.powerx.plugin.legacy",
        "com.powerx.plugins",
        "case.Upper",
        "under_score.demo",
        "-x.z",
        "demo.",
        "bad..demo",
    ],
)
def test_id_denied(local_env, plugin):
    with pytest.raises(PowerXError, match="PX_PLUGIN_INVALID"):
        Settings.read(local_env | {"POWERX_PLUGIN_ID": plugin}, expected_plugin=plugin)


def test_nested_config_is_opaque(host_env):
    from dataclasses import asdict

    settings = read(host_env)
    snapshot = asdict(settings)
    assert host_env["POWERX_STS_CLIENT_SECRET"] not in str(snapshot)
    assert snapshot["host"]["secret"] is settings.host.secret


def test_error_code_redaction():
    for value in ["sensitive-test-token", "PX_NAME:credential", None, "some text"]:
        err = PowerXError(value, 601)
        assert err.code == "PX_ERROR_INVALID" and err.status == 500
