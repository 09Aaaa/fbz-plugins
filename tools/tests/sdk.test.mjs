import assert from "node:assert/strict";
import crypto from "node:crypto";
import test from "node:test";
import {
  createPluginServer,
  filter,
  uiBlocks,
  verifyDispatchSignature,
  verifyInboundWebhook,
  verifyOutboundWebhookSignature,
} from "../../sdk/index.mjs";

function sha256Hex(buf) {
  return crypto.createHash("sha256").update(buf).digest("hex");
}

function hmacHex(secret, buf) {
  return crypto.createHmac("sha256", secret).update(buf).digest("hex");
}

function buildV1DispatchHeaders({ secret, rawBody, pluginId = "dev.09a.test", idempotencyKey = "idem-1", timestamp }) {
  const tsStr = String(timestamp ?? Math.floor(Date.now() / 1000));
  const bodySha = sha256Hex(rawBody);
  const canonical = ["v1", tsStr, pluginId, idempotencyKey, bodySha].join("\n");
  return {
    "Content-Type": "application/json",
    "X-FBZ-Plugin-Id": pluginId,
    "X-FBZ-Plugin-Idempotency-Key": idempotencyKey,
    "X-FBZ-Plugin-Signature-Version": "v1",
    "X-FBZ-Plugin-Signature-Timestamp": tsStr,
    "X-FBZ-Plugin-Body-Sha256": bodySha,
    "X-FBZ-Plugin-Signature": `sha256=${hmacHex(secret, Buffer.from(canonical, "utf8"))}`,
  };
}

async function withServer(options, fn) {
  const instance = createPluginServer({
    host: "127.0.0.1",
    port: 0,
    ...options,
  });
  const addr = await instance.listen();
  const baseUrl = `http://127.0.0.1:${addr.port}`;
  try {
    await fn(baseUrl);
  } finally {
    await instance.close();
  }
}

test("GET /health returns 200 without auth even when secret is set", async () => {
  await withServer({ secret: "top-secret", requireSignature: true, signatureSecret: "sig-secret" }, async (baseUrl) => {
    const res = await fetch(`${baseUrl}/health`);
    assert.equal(res.status, 200);
    assert.deepEqual(await res.json(), { ok: true });
  });
});

test("X-FBZ-Plugin-Secret validates matching and rejects missing/wrong secrets", async () => {
  await withServer({
    secret: "s3cr3t-token",
    handlers: {
      ping: async (ctx) => ({ ok: true, pluginId: ctx.pluginId }),
    },
  }, async (baseUrl) => {
    const body = JSON.stringify({ pluginId: "dev.09a.demo", handler: "ping" });

    const missingRes = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body,
    });
    assert.equal(missingRes.status, 401);
    assert.deepEqual(await missingRes.json(), { ok: false, error: "unauthorized" });

    const wrongRes = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-FBZ-Plugin-Secret": "nope" },
      body,
    });
    assert.equal(wrongRes.status, 401);

    const okRes = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-FBZ-Plugin-Secret": "s3cr3t-token" },
      body,
    });
    assert.equal(okRes.status, 200);
    assert.deepEqual(await okRes.json(), { ok: true, pluginId: "dev.09a.demo" });
  });
});

test("enforces maxBodyBytes and responds 413 payload_too_large", async () => {
  await withServer({
    allowUnauthenticated: true,
    maxBodyBytes: 64,
    handlers: { echo: async (ctx) => ctx.request },
  }, async (baseUrl) => {
    const oversized = JSON.stringify({ handler: "echo", request: { data: "x".repeat(256) } });
    const res = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: oversized,
    });
    assert.equal(res.status, 413);
    assert.deepEqual(await res.json(), { ok: false, error: "payload_too_large" });
  });
});

test("v1 HMAC dispatch signature verification: valid, tampered, expired, missing", async () => {
  const sigSecret = "dispatch-hmac-key";
  const bodyBuf = Buffer.from(JSON.stringify({ pluginId: "dev.09a.test", handler: "run" }), "utf8");

  const validHeaders = buildV1DispatchHeaders({ secret: sigSecret, rawBody: bodyBuf });
  assert.equal(verifyDispatchSignature(sigSecret, bodyBuf, validHeaders), true);

  const tamperedBody = Buffer.from(JSON.stringify({ pluginId: "dev.09a.test", handler: "evil" }), "utf8");
  assert.equal(verifyDispatchSignature(sigSecret, tamperedBody, validHeaders), false);

  const expiredHeaders = buildV1DispatchHeaders({
    secret: sigSecret,
    rawBody: bodyBuf,
    timestamp: Math.floor(Date.now() / 1000) - 600,
  });
  assert.equal(verifyDispatchSignature(sigSecret, bodyBuf, expiredHeaders, 300), false);

  await withServer({
    signatureSecret: sigSecret,
    requireSignature: true,
    handlers: { run: async () => ({ ok: true }) },
  }, async (baseUrl) => {
    const missingRes = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: bodyBuf,
    });
    assert.equal(missingRes.status, 401);
    assert.deepEqual(await missingRes.json(), { ok: false, error: "invalid_signature" });

    const expiredRes = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: expiredHeaders,
      body: bodyBuf,
    });
    assert.equal(expiredRes.status, 401);

    const tamperedRes = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: validHeaders,
      body: tamperedBody,
    });
    assert.equal(tamperedRes.status, 401);

    const okRes = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: validHeaders,
      body: bodyBuf,
    });
    assert.equal(okRes.status, 200);
    assert.deepEqual(await okRes.json(), { ok: true });
  });
});

test("propagates dryRun and readOnly from both top-level envelope and request", async () => {
  await withServer({
    allowUnauthenticated: true,
    handlers: {
      inspect: async (ctx) => ({ dryRun: ctx.dryRun, readOnly: ctx.readOnly }),
    },
  }, async (baseUrl) => {
    const fromTop = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        handler: "inspect",
        dryRun: true,
        readOnly: true,
        request: { dryRun: false, readOnly: false },
      }),
    });
    assert.deepEqual(await fromTop.json(), { dryRun: true, readOnly: true });

    const fromRequest = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        handler: "inspect",
        request: { dryRun: true, readOnly: true },
      }),
    });
    assert.deepEqual(await fromRequest.json(), { dryRun: true, readOnly: true });
  });
});

test("verifyInboundWebhook validates X-FBZ-Signature and X-Hub-Signature-256", () => {
  const secret = "inbound-secret";
  const body = Buffer.from('{"event":"ping"}', "utf8");
  const sig = `sha256=${hmacHex(secret, body)}`;

  assert.equal(verifyInboundWebhook(secret, body, { "x-fbz-signature": sig }), true);
  assert.equal(verifyInboundWebhook(secret, body, { "X-Hub-Signature-256": sig }), true);
  assert.equal(verifyInboundWebhook(secret, Buffer.from('{"event":"pong"}', "utf8"), { "X-FBZ-Signature": sig }), false);
});

test("verifyOutboundWebhookSignature prefers V2 over V1 and falls back only when V2 absent", () => {
  const secret = "outbound-secret";
  const body = Buffer.from('{"ok":true}', "utf8");
  const now = Math.floor(Date.now() / 1000);
  const v1Sig = `sha256=${hmacHex(secret, body)}`;
  const validV2Sig = `t=${now},v1=${hmacHex(secret, Buffer.concat([Buffer.from(`${now}.`, "utf8"), body]))}`;
  const expiredTs = now - 600;
  const expiredV2Sig = `t=${expiredTs},v1=${hmacHex(secret, Buffer.concat([Buffer.from(`${expiredTs}.`, "utf8"), body]))}`;

  assert.equal(verifyOutboundWebhookSignature(secret, body, { "X-FBZ-Signature-V2": validV2Sig }), true);
  // Expired V2 must fail even if valid V1 header is also present.
  assert.equal(
    verifyOutboundWebhookSignature(secret, body, {
      "X-FBZ-Signature-V2": expiredV2Sig,
      "X-FBZ-Signature": v1Sig,
    }),
    false,
  );
  // Tampered V2 must fail even if valid V1 header is present.
  assert.equal(
    verifyOutboundWebhookSignature(secret, Buffer.from('{"ok":false}', "utf8"), {
      "X-FBZ-Signature-V2": validV2Sig,
      "X-FBZ-Signature": v1Sig,
    }),
    false,
  );
  // Falls back to V1 only when V2 is absent.
  assert.equal(verifyOutboundWebhookSignature(secret, body, { "X-FBZ-Signature": v1Sig }), true);
});

test("filter and uiBlocks builders produce expected shapes", () => {
  const expr = filter.all(
    filter.eq("item.type", "Movie"),
    filter.any(
      filter.notIn("library.name", ["Test", "Temp"]),
      filter.startsWith("item.path", "/media/"),
    ),
    filter.not(filter.exists("item.deletedAt")),
  );
  assert.deepEqual(expr, {
    all: [
      { field: "item.type", op: "eq", value: "Movie" },
      {
        any: [
          { field: "library.name", op: "not_in", value: ["Test", "Temp"] },
          { field: "item.path", op: "starts_with", value: "/media/" },
        ],
      },
      { not: { field: "item.deletedAt", op: "exists", value: true } },
    ],
  });

  const btn = uiBlocks.actionButton("b1", "Open", "Go", "/admin/plugins/dev.09a.demo/run");
  assert.deepEqual(btn, {
    id: "b1",
    type: "action_button",
    title: "Open",
    props: { label: "Go", actionUrl: "/admin/plugins/dev.09a.demo/run" },
  });

  const bound = uiBlocks.forMenu("dev.09a.demo.overview", uiBlocks.alert("a1", "Hi", "info", "Ready"));
  assert.equal(bound.props.menuKey, "dev.09a.demo.overview");
  assert.equal(bound.type, "alert");

  const queue = uiBlocks.requestQueue("q1", "Queue", "dev.09a.demo.overview", "Approve", true);
  assert.deepEqual(queue.props, {
    menuKey: "dev.09a.demo.overview",
    actionLabel: "Approve",
    seasonSubscription: true,
  });

  const formBlock = uiBlocks.form("f1", "Settings", { menuKey: "dev.09a.demo.settings", globalOnly: true });
  assert.deepEqual(formBlock.props, {
    menuKey: "dev.09a.demo.settings",
    globalOnly: true,
  });

  const metricsBlock = uiBlocks.metrics("m1", "Stats", [{ label: "Items", value: 42 }], "Summary text");
  assert.deepEqual(metricsBlock, {
    id: "m1",
    type: "metrics",
    title: "Stats",
    description: "Summary text",
    props: { items: [{ label: "Items", value: 42 }] },
  });
  assert.equal("description" in metricsBlock.props, false);

  const metricsNoDesc = uiBlocks.metrics("m2", "Stats", []);
  assert.equal("description" in metricsNoDesc, false);

  const tableBlock = uiBlocks.table("t1", "Rows", ["A"], [["1"]], "Table note");
  assert.deepEqual(tableBlock, {
    id: "t1",
    type: "table",
    title: "Rows",
    description: "Table note",
    props: { columns: ["A"], rows: [["1"]] },
  });
  assert.equal("description" in tableBlock.props, false);

  const tableNoDesc = uiBlocks.table("t2", "Rows", [], []);
  assert.equal("description" in tableNoDesc, false);

  const rsFull = uiBlocks.resourceSource("workspace", "爱影工作台", "dev.09a.aiying", {
    menuKey: "dev.09a.aiying.hub",
    description: "原生资源源工作台",
  });
  assert.deepEqual(rsFull, {
    id: "workspace",
    type: "resource_source",
    title: "爱影工作台",
    description: "原生资源源工作台",
    props: {
      pluginId: "dev.09a.aiying",
      menuKey: "dev.09a.aiying.hub",
    },
  });

  const rsMinimal = uiBlocks.resourceSource("workspace2", "工作台", "dev.09a.aiying");
  assert.deepEqual(rsMinimal, {
    id: "workspace2",
    type: "resource_source",
    title: "工作台",
    props: {
      pluginId: "dev.09a.aiying",
    },
  });
  assert.equal("description" in rsMinimal, false);
  assert.equal("menuKey" in rsMinimal.props, false);
});
