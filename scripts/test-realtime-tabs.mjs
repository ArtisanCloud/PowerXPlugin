// Uses an intercepted HTTPS origin and in-process WS peer. No live services.
import assert from "node:assert/strict";
import { chromium } from "@playwright/test";
import { build } from "esbuild";

const result = await build({
  entryPoints: [process.argv[2] || "framework/frontend/nuxt/framework-client/index.ts"],
  bundle: true, format: "iife", globalName: "Framework", write: false,
});
const browser = await chromium.launch();
try {
  const context = await browser.newContext();
  await context.route("https://realtime.test/**", route =>
    route.fulfill({ status: 200, contentType: "text/html", body: "<!doctype html>" }));
  async function tab() {
    const page = await context.newPage();
    await page.routeWebSocket("wss://realtime.test/**", socket => {
      socket.onMessage(raw => {
        const { type, topics, req_id } = JSON.parse(String(raw));
        if (type === "subscribe") {
          socket.send(JSON.stringify({ type: "ack", payload: { message: "subscribed", topics, req_id } }));
        }
      });
    });
    await page.goto("https://realtime.test/");
    await page.addScriptTag({ content: result.outputFiles[0].text });
    return page;
  }
  const pages = await Promise.all([tab(), tab(), tab()]);
  const run = (page, tenantUuid = "tenant", memberUuid = "member") => page.evaluate(async identity => {
    if (!navigator.locks) throw Error("WEB_LOCKS_REQUIRED");
    const client = window.Framework.createRealtimeClient({
      pluginId: "fixture", insidePowerX: false, token: "secret-token", ...identity,
      apiBaseURL: "/api/v1", debounceMs: 1, minGrantIntervalMs: 250,
      apiClient: { post: async (_, { topics }) => {
        window.grantedAt = Date.now();
        return { data: { ok: true, topics } };
      } },
    });
    return new Promise((resolve, reject) => {
      client.subscribe({
        topics: ["private-topic"],
        onSubscribed: () => resolve(window.grantedAt),
        onError: () => reject(new Error("WS_TEST_FAILED")),
      });
    });
  }, { tenantUuid, memberUuid });
  const stamps = (await Promise.all(pages.map(page => run(page)))).sort((a, b) => a - b);
  const spacing = stamps.slice(1).map((time, i) => time - stamps[i]);
  assert.ok(spacing.every(ms => ms >= 225), JSON.stringify(spacing));
  await pages[1].close();
  await Promise.all([run(pages[0], "other"), run(pages[2], "tenant", "other")]);
  const replacement = await tab();
  await run(replacement);
  const shared = await replacement.evaluate(() => Object.entries(localStorage));
  assert.equal(shared.length, 3);
  for (const [key, value] of shared) {
    assert.ok(!key.includes("secret-token") && !key.includes("private-topic"));
    assert.match(value, /^\d+$/);
  }
  console.log({ spacing, isolatedScopes: shared.length, replacement: "ack" });
} finally {
  await browser.close();
}
