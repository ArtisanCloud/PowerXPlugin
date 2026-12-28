// node scripts/test-realtime-host.mjs /path/to/PowerX/backend [client/index.ts]
// Go's overlay keeps the fixture in PowerXPlugin. The Core checkout stays read-only.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";
import { build } from "esbuild";

if (process.argv[2] !== "--browser") {
  const core = resolve(process.argv[2]);
  const pkg = "internal/infra/plugin/manager/router";
  const dir = mkdtempSync(join(tmpdir(), "realtime-host-"));
  try {
    const overlay = join(dir, "overlay.json");
    writeFileSync(overlay, JSON.stringify({ Replace: {
      [join(core, pkg, "framework_realtime_ws_test.go")]:
        fileURLToPath(new URL("./contracts/testdata/realtime-host-ws_test.go", import.meta.url)),
    } }));
    execFileSync("go", ["test", "-mod=readonly", "-count=1", "-overlay=" + overlay,
      "-timeout=60s", "-v", "./" + pkg, "-run", "^TestFrameworkBrowserProtectedWS$"], {
      cwd: core, stdio: "inherit", env: {
        ...process.env, GOWORK: "off", PX_WS_BROWSER_SCRIPT: fileURLToPath(import.meta.url),
        PX_WS_SDK: resolve(process.argv[3] || "framework/frontend/nuxt/framework-client/index.ts"),
      },
    });
  } finally {
    rmSync(dir, { recursive: true });
  }
} else {
  const result = await build({ entryPoints: [process.argv[4]], bundle: true, format: "iife",
    globalName: "Framework", write: false });
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage();
    const routes = [];
    page.on("websocket", socket => routes.push(new URL(socket.url()).pathname));
    await page.goto(process.argv[3]);
    await page.addScriptTag({ content: result.outputFiles[0].text });
    const events = await page.evaluate(async () => {
      const pluginId = "com.example.fixture";
      const tenantUuid = "00000000-0000-4000-8000-000000000001";
      const memberUuid = "00000000-0000-4000-8000-000000000002";
      const host = window.Framework.getPowerXHostSession(pluginId);
      await host.apply({
        source: "powerx", type: "auth-token", protocolVersion: 2, pluginId,
        instanceId: "frame", sequence: 1, sessionId: "session", revision: 1,
        accessToken: "fixture", tokenType: "Bearer", expiresAt: Date.now() + 60_000,
        expiresIn: 60, scope: "powerx", tenantUuid,
      }, {
        readContext: async () => ({ tenantUuid, memberUuid }), validateContext: context => context,
        commitContext() {}, clearContext() {},
      });
      const client = window.Framework.createRealtimeClient({
        pluginId, insidePowerX: true, apiBaseURL: "/_p/" + pluginId + "/api/v1/",
        wsBaseURL: location.origin, wsPath: "/api/ws", token: "stale",
        tenantUuid: "stale", memberUuid: "stale", reconnectIntervalMs: 30,
      });
      const calls = [];
      try {
        return await new Promise((ok, fail) => {
          const timeout = setTimeout(() => fail(new Error("WS_TEST_TIMEOUT")), 10_000);
          client.subscribe({
            topics: ["fixture.session", "fixture.messages"],
            onConnected: () => calls.push("open"),
            onSubscribed: () => calls.push("ack"),
            onDisconnected: () => calls.push("closed"),
            onRecovered: () => { calls.push("recovered"); },
            onEvent({ payload }) {
              calls.push(payload);
              if (payload === 2) { clearTimeout(timeout); ok(calls); }
            },
            onError: () => fail(new Error("WS_TEST_FAILED")),
          });
        });
      } finally { client.close(); }
    });
    assert.deepEqual(routes, Array(2).fill("/_p/com.example.fixture/api/v1/ws"));
    assert.deepEqual(events, ["open", "ack", 1, "closed", "open", "partial", "ack", "recovered", 2]);
    console.log({ routes, events });
  } finally { await browser.close(); }
}
