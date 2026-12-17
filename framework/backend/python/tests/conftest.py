"""Only generated test credentials. Never read operational runtime configuration."""

import secrets

import pytest

from powerx_plugin import Settings

PLUGIN = "org.example.demo"
TENANT = "30a90725-15ba-4f0a-bf89-b8c534be1a20"
OTHER = "606072e8-8589-458a-abc8-db86cddd05d1"
USER = "eee4dcef-bc82-4635-ab9f-275e56830fbe"
MEMBER = "5be5b9ad-d60d-44d0-8bae-a4cda025c194"


@pytest.fixture
def local_env():
    return dict(
        PORT="19191",
        POWERX_PROVIDER_MODE="local",
        POWERX_PLUGIN_ID=PLUGIN,
        POWERX_PROXY="0",
        POWERX_LOCAL_TENANT_UUID=TENANT,
    )


@pytest.fixture
def host_env():
    return make_host_env()


def make_host_env():
    return dict(
        PORT="19456",
        POWERX_PROVIDER_MODE="delegated",
        POWERX_PLUGIN_ID=PLUGIN,
        POWERX_PROXY="1",
        POWERX_GRPC_UPSTREAM_TENANT_UUID=TENANT,
        POWERX_STS_AUDIENCE="powerx:api",
        POWERX_STS_SCOPE="access",
        POWERX_STS_CLIENT_ID=PLUGIN + "." + TENANT,
        POWERX_STS_CLIENT_SECRET=secrets.token_urlsafe(32),
        PX_GATEWAY_AUTH_SCHEME="bearer",
        POWERX_GRPC_UPSTREAM_ADDRESS="127.0.0.1:19530",
        PX_GATEWAY_BASE_URL="http://127.0.0.1:19531",
        PX_GATEWAY_API_PREFIX="/test/v2",
    )


@pytest.fixture
def local(local_env):
    return Settings.read(local_env, expected_plugin=PLUGIN)


@pytest.fixture
def delegated(host_env):
    return Settings.read(host_env, expected_plugin=PLUGIN)
