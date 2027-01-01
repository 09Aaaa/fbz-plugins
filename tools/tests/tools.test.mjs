import assert from "node:assert/strict";
import crypto from "node:crypto";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  createPluginServer,
  verifyDispatchSignature,
} from "../../sdk/index.mjs";
import {
  generateKeypair,
  sha256Hex,
  signPackage,
  verifyPackageSignature,
} from "../lib/crypto.mjs";
import {
  OFFICIAL_HOOKS,
  OFFICIAL_NATIVE_TARGETS,
  OFFICIAL_PERMISSIONS,
  WASI_ONLY_HOOKS,
  validateManifest,
} from "../lib/manifest-schema.mjs";
import {
  crc32,
  createDeterministicZip,
  readZipEntries,
  readZipEntryMetadata,
} from "../lib/zip.mjs";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(__dirname, "..", "..");
const CLI_PATH = path.join(REPO_ROOT, "tools", "fbz-plugin.mjs");
const STARTER_DIR = path.join(REPO_ROOT, "templates", "http-node-starter");

function readStarterManifest() {
  return JSON.parse(fs.readFileSync(path.join(STARTER_DIR, "manifest.json"), "utf8"));
}

function runCli(args, env = process.env) {
  return execFileSync(process.execPath, [CLI_PATH, ...args], {
    cwd: REPO_ROOT,
    env,
    encoding: "utf8",
  });
}

test("manifest schema exposes exact 26 permissions, 76 hooks, and 2 WASI-only hooks", () => {
  assert.equal(OFFICIAL_PERMISSIONS.length, 26);
  assert.equal(new Set(OFFICIAL_PERMISSIONS).size, 26);
  assert.equal(OFFICIAL_PERMISSIONS.includes("cloud.bridge"), true);
  assert.equal(OFFICIAL_HOOKS.length, 76);
  assert.equal(new Set(OFFICIAL_HOOKS).size, 76);
  assert.equal(OFFICIAL_HOOKS.includes("resource.source.action"), true);
  assert.deepEqual([...WASI_ONLY_HOOKS], ["scan.filename.resolve", "wash.evaluate"]);
});

test("validateManifest passes starter template and rejects required invalid cases", () => {
  const base = readStarterManifest();
  assert.equal(validateManifest(base).valid, true);

  // core. prefix
  const corePrefix = structuredClone(base);
  corePrefix.id = "core.forbidden";
  assert.equal(validateManifest(corePrefix).valid, false);

  // unknown permission
  const unknownPerm = structuredClone(base);
  unknownPerm.permissions = [{ key: "admin.super_root" }];
  assert.equal(validateManifest(unknownPerm).valid, false);

  // scan.filename.resolve on http runtime
  const wasiHookOnHttp = structuredClone(base);
  wasiHookOnHttp.hooks = [{ event: "scan.filename.resolve", handler: "resolveName" }];
  assert.equal(validateManifest(wasiHookOnHttp).valid, false);

  // unknown hook
  const unknownHook = structuredClone(base);
  unknownHook.hooks = [{ event: "library.made_up", handler: "nope" }];
  assert.equal(validateManifest(unknownHook).valid, false);

  // menu without admin.menu
  const menuNoPerm = structuredClone(base);
  menuNoPerm.permissions = [];
  assert.equal(validateManifest(menuNoPerm).valid, false);

  // menu missing label (using legacy "title")
  const menuNoLabel = structuredClone(base);
  menuNoLabel.menu = [
    { key: "dev.09a.starter.overview", title: "总览", path: "/admin/plugins/dev.09a.starter" },
  ];
  assert.equal(validateManifest(menuNoLabel).valid, false);

  // /admin/plugins/<id>/config collision
  const configCollision = structuredClone(base);
  configCollision.menu = [
    { key: "dev.09a.starter.cfg", label: "Cfg", path: "/admin/plugins/dev.09a.starter/config" },
  ];
  configCollision.uiBlocks = [];
  assert.equal(validateManifest(configCollision).valid, false);

  // action_button with javascript: URL
  const badButton = structuredClone(base);
  badButton.uiBlocks = [
    { id: "xss", type: "action_button", title: "Bad", props: { label: "Go", actionUrl: "javascript:alert(1)" } },
  ];
  assert.equal(validateManifest(badButton).valid, false);

  // select without options
  const selectNoOpts = structuredClone(base);
  selectNoOpts.configSchema = [{ key: "mode", type: "select" }];
  assert.equal(validateManifest(selectNoOpts).valid, false);

  // schedules without scheduler.register
  const scheduleNoPerm = structuredClone(base);
  scheduleNoPerm.schedules = [
    { key: "dev.09a.starter.daily", scheduleKind: "interval", scheduleValue: "3600", handler: "onTick" },
  ];
  assert.equal(validateManifest(scheduleNoPerm).valid, false);
});

test("deterministic pack produces identical hashes, rewrites SDK import, and preserves raw manifest.json", () => {
  const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "fbz-pack-test-"));
  const out1 = path.join(tmpRoot, "out1");
  const out2 = path.join(tmpRoot, "out2");
  try {
    const res1 = JSON.parse(runCli(["pack", STARTER_DIR, "--out-dir", out1]));
    const res2 = JSON.parse(runCli(["pack", STARTER_DIR, "--out-dir", out2]));

    assert.equal(res1.checksumSha256, res2.checksumSha256);
    assert.equal(res1.manifestHashSha256, res2.manifestHashSha256);
    assert.equal(res1.packagePath, "dev.09a.starter-0.1.0.zip");
    assert.equal(res1.archivePath, res1.zipPath);
    assert.equal(res1.installPayload.packagePath, "dev.09a.starter-0.1.0.zip");

    const diskPayload = JSON.parse(fs.readFileSync(res1.payloadPath, "utf8"));
    assert.equal(diskPayload.packagePath, "dev.09a.starter-0.1.0.zip");

    const zipBytes = fs.readFileSync(res1.zipPath);
    assert.equal(sha256Hex(zipBytes), res1.checksumSha256);

    const entries = readZipEntries(zipBytes);
    assert.equal(entries.has("manifest.json"), true);
    assert.equal(entries.has("sdk.mjs"), true);
    assert.equal(entries.has("server.mjs"), true);

    const serverSrc = entries.get("server.mjs").toString("utf8");
    assert.match(serverSrc, /from "\.\/sdk\.mjs"/);
    assert.doesNotMatch(serverSrc, /\.\.\/sdk\/index\.mjs/);

    const sourceManifestBytes = fs.readFileSync(path.join(STARTER_DIR, "manifest.json"));
    assert.equal(Buffer.compare(entries.get("manifest.json"), sourceManifestBytes), 0);
  } finally {
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  }
});

test("Ed25519 keygen, sign, and verify detect tampering and wrong public key", () => {
  const pair = generateKeypair();
  const wrongPair = generateKeypair();
  assert.match(pair.keyId, /^pub-[0-9a-f]{12}$/);

  const archiveSha256 = sha256Hex(Buffer.from("archive-v1"));
  const manifestSha256 = sha256Hex(Buffer.from('{"id":"dev.09a.starter"}'));
  const signed = signPackage({
    pluginId: "dev.09a.starter",
    version: "0.1.0",
    archiveSha256,
    manifestSha256,
    privateKeyHex: pair.privateKeyHex,
  });

  assert.equal(
    verifyPackageSignature({
      pluginId: "dev.09a.starter",
      version: "0.1.0",
      archiveSha256,
      manifestSha256,
      signatureEnvelope: signed.envelope,
      publicKeyHex: pair.publicKeyHex,
    }).valid,
    true,
  );

  // Tampered archive
  assert.equal(
    verifyPackageSignature({
      pluginId: "dev.09a.starter",
      version: "0.1.0",
      archiveSha256: sha256Hex(Buffer.from("archive-tampered")),
      manifestSha256,
      signatureEnvelope: signed.envelope,
      publicKeyHex: pair.publicKeyHex,
    }).valid,
    false,
  );

  // Tampered manifest
  assert.equal(
    verifyPackageSignature({
      pluginId: "dev.09a.starter",
      version: "0.1.0",
      archiveSha256,
      manifestSha256: sha256Hex(Buffer.from('{"id":"dev.09a.tampered"}')),
      signatureEnvelope: signed.envelope,
      publicKeyHex: pair.publicKeyHex,
    }).valid,
    false,
  );

  // Wrong public key
  assert.equal(
    verifyPackageSignature({
      pluginId: "dev.09a.starter",
      version: "0.1.0",
      archiveSha256,
      manifestSha256,
      signatureEnvelope: signed.envelope,
      publicKeyHex: wrongPair.publicKeyHex,
    }).valid,
    false,
  );
});

test("init creates a valid plugin directory that passes validate", () => {
  const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "fbz-init-test-"));
  const targetDir = path.join(tmpRoot, "my-sample");
  try {
    const initOut = JSON.parse(runCli([
      "init",
      "my-sample",
      "--name",
      "My Sample Plugin",
      "--id",
      "dev.09a.my-sample",
      "--dir",
      targetDir,
    ]));
    assert.equal(initOut.ok, true);
    assert.equal(initOut.id, "dev.09a.my-sample");

    const validateOut = runCli(["validate", targetDir]);
    assert.match(validateOut, /VALID .*dev\.09a\.my-sample@0\.1\.0/);
  } finally {
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  }
});

function buildRawZip(entries) {
  const localParts = [];
  const centralParts = [];
  let offset = 0;

  for (const { name, data = Buffer.alloc(0) } of entries) {
    const nameBuf = Buffer.from(name, "utf8");
    const checksum = crc32(data);
    const local = Buffer.alloc(30);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4);
    local.writeUInt16LE(0x0800, 6);
    local.writeUInt16LE(0, 8);
    local.writeUInt32LE(checksum, 14);
    local.writeUInt32LE(data.length, 18);
    local.writeUInt32LE(data.length, 22);
    local.writeUInt16LE(nameBuf.length, 26);
    localParts.push(local, nameBuf, data);

    const central = Buffer.alloc(46);
    central.writeUInt32LE(0x02014b50, 0);
    central.writeUInt16LE(20, 4);
    central.writeUInt16LE(20, 6);
    central.writeUInt16LE(0x0800, 8);
    central.writeUInt16LE(0, 10);
    central.writeUInt32LE(checksum, 16);
    central.writeUInt32LE(data.length, 20);
    central.writeUInt32LE(data.length, 24);
    central.writeUInt16LE(nameBuf.length, 28);
    central.writeUInt32LE(offset, 42);
    centralParts.push(central, nameBuf);
    offset += local.length + nameBuf.length + data.length;
  }

  const centralDir = Buffer.concat(centralParts);
  const eocd = Buffer.alloc(22);
  eocd.writeUInt32LE(0x06054b50, 0);
  eocd.writeUInt16LE(entries.length, 8);
  eocd.writeUInt16LE(entries.length, 10);
  eocd.writeUInt32LE(centralDir.length, 12);
  eocd.writeUInt32LE(offset, 16);
  return Buffer.concat([...localParts, centralDir, eocd]);
}

test("readZipEntries skips valid zero-byte directory entries and rejects unsafe ones", () => {
  const validZip = buildRawZip([
    { name: "sub/" },
    { name: "sub/hello.txt", data: Buffer.from("hello", "utf8") },
  ]);
  const parsed = readZipEntries(validZip);
  assert.equal(parsed.has("sub/"), false);
  assert.equal(parsed.get("sub/hello.txt").toString("utf8"), "hello");

  const unsafeDirZip = buildRawZip([{ name: "../bad/" }]);
  assert.throws(() => readZipEntries(unsafeDirZip), /invalid path segment/);

  const nonEmptyDirZip = buildRawZip([{ name: "sub/", data: Buffer.from("nope", "utf8") }]);
  assert.throws(() => readZipEntries(nonEmptyDirZip), /zero uncompressed size/);
});

function buildValidNativeManifest(overrides = {}) {
  const digestA = "a".repeat(64);
  const digestB = "b".repeat(64);
  return {
    id: "dev.09a.native-demo",
    name: "Native Demo Plugin",
    version: "1.0.0",
    apiVersion: "1",
    runtime: "http",
    entrypoint: "http://127.0.0.1:19280/hook",
    exec: {
      kind: "native",
      binaries: {
        "x86_64-unknown-linux-gnu": "bin/demo-linux-amd64",
        "aarch64-unknown-linux-gnu": "bin/demo-linux-arm64",
      },
      sha256: {
        "x86_64-unknown-linux-gnu": digestA,
        "aarch64-unknown-linux-gnu": digestB,
      },
    },
    permissions: [
      { key: "admin.menu" },
      { key: "network.http" },
    ],
    hooks: [
      { event: "hosting.request.dispatch", handler: "dispatchRequest", mode: "sync" },
    ],
    menu: [
      {
        key: "dev.09a.native-demo.requests",
        label: "求片队列",
        path: "/admin/plugins/dev.09a.native-demo/requests",
        weight: 10,
        requiredPermission: "admin.menu",
      },
    ],
    configSchema: [],
    uiBlocks: [],
    ...overrides,
  };
}

test("validateManifest validates exec.kind native targets, sha256 matching, and wasi incompatibility", () => {
  assert.equal(OFFICIAL_NATIVE_TARGETS.length, 8);

  // All 8 whitelisted targets accepted
  const allTargets = buildValidNativeManifest({
    exec: {
      kind: "native",
      binaries: Object.fromEntries(OFFICIAL_NATIVE_TARGETS.map((t, i) => [t, `bin/p-${i}`])),
      sha256: Object.fromEntries(OFFICIAL_NATIVE_TARGETS.map((t) => [t, "0".repeat(64)])),
    },
  });
  assert.equal(validateManifest(allTargets).valid, true);

  // Invalid target triple
  const badTarget = buildValidNativeManifest();
  badTarget.exec.binaries["riscv64-unknown-linux-gnu"] = "bin/demo-riscv64";
  badTarget.exec.sha256["riscv64-unknown-linux-gnu"] = "c".repeat(64);
  assert.equal(validateManifest(badTarget).valid, false);

  // Orphan sha256 key not present in binaries
  const orphanSha = buildValidNativeManifest();
  orphanSha.exec.sha256["x86_64-apple-darwin"] = "d".repeat(64);
  const orphanRes = validateManifest(orphanSha);
  assert.equal(orphanRes.valid, false);
  assert.ok(orphanRes.errors.some((e) => e.includes("orphan")));

  // Invalid sha256 length
  const shortSha = buildValidNativeManifest();
  shortSha.exec.sha256["x86_64-unknown-linux-gnu"] = "deadbeef";
  assert.equal(validateManifest(shortSha).valid, false);

  // Missing sha256 entry
  const missingSha = buildValidNativeManifest();
  delete missingSha.exec.sha256["aarch64-unknown-linux-gnu"];
  assert.equal(validateManifest(missingSha).valid, false);

  // wasi runtime paired with exec
  const wasiWithExec = buildValidNativeManifest({
    runtime: "wasi",
    entrypoint: "plugin.wasm",
    hooks: [],
  });
  assert.equal(validateManifest(wasiWithExec).valid, false);
});

test("validateManifest enforces hosting.request.dispatch constraints", () => {
  assert.equal(validateManifest(buildValidNativeManifest()).valid, true);

  // 1. Non-http runtime
  const badRuntime = buildValidNativeManifest({ runtime: "wasi", entrypoint: "plugin.wasm" });
  delete badRuntime.exec;
  assert.equal(validateManifest(badRuntime).valid, false);

  // 2. Missing exec
  const noExec = buildValidNativeManifest();
  delete noExec.exec;
  const noExecRes = validateManifest(noExec);
  assert.equal(noExecRes.valid, false);
  assert.ok(noExecRes.errors.some((e) => e.includes("manifest.exec")));

  // 3. Missing network.http permission
  const noNetPerm = buildValidNativeManifest({ permissions: [{ key: "admin.menu" }] });
  const noNetRes = validateManifest(noNetPerm);
  assert.equal(noNetRes.valid, false);
  assert.ok(noNetRes.errors.some((e) => e.includes("network.http")));

  // 4. Missing or non-sync mode
  const omittedMode = buildValidNativeManifest({
    hooks: [{ event: "hosting.request.dispatch", handler: "dispatchRequest" }],
  });
  assert.equal(validateManifest(omittedMode).valid, false);

  const asyncMode = buildValidNativeManifest({
    hooks: [{ event: "hosting.request.dispatch", handler: "dispatchRequest", mode: "async" }],
  });
  assert.equal(validateManifest(asyncMode).valid, false);

  // 5. Multiple hosting.request.dispatch hooks
  const dupDispatch = buildValidNativeManifest({
    hooks: [
      { event: "hosting.request.dispatch", handler: "dispatchA", mode: "sync" },
      { event: "hosting.request.dispatch", handler: "dispatchB", mode: "sync" },
    ],
  });
  assert.equal(validateManifest(dupDispatch).valid, false);
});

test("validateManifest enforces resource.source.action and resource_source UI block constraints", () => {
  function buildResourceSourceManifest(overrides = {}) {
    return buildValidNativeManifest({
      permissions: [{ key: "admin.menu" }, { key: "cloud.bridge" }],
      hooks: [{ event: "resource.source.action", handler: "source.action", mode: "sync", timeoutMs: 28000 }],
      menu: [
        {
          key: "dev.09a.native-demo.hub",
          label: "资源中心",
          path: "/admin/plugins/dev.09a.native-demo/hub",
          weight: 10,
        },
      ],
      uiBlocks: [
        {
          id: "workspace",
          type: "resource_source",
          title: "资源补全工作台",
          description: "原生资源源工作台",
          props: {
            menuKey: "dev.09a.native-demo.hub",
            pluginId: "dev.09a.native-demo",
          },
        },
      ],
      ...overrides,
    });
  }

  // Valid with menuKey
  assert.equal(validateManifest(buildResourceSourceManifest()).valid, true);

  // Valid without menuKey
  const noMenuKey = buildResourceSourceManifest({
    uiBlocks: [
      {
        id: "workspace",
        type: "resource_source",
        title: "资源补全工作台",
        props: { pluginId: "dev.09a.native-demo" },
      },
    ],
  });
  assert.equal(validateManifest(noMenuKey).valid, true);

  // Missing cloud.bridge permission
  const noCloudBridge = buildResourceSourceManifest({ permissions: [{ key: "admin.menu" }] });
  const noCloudBridgeRes = validateManifest(noCloudBridge);
  assert.equal(noCloudBridgeRes.valid, false);
  assert.ok(noCloudBridgeRes.errors.some((e) => e.includes("cloud.bridge")));

  // Missing or non-sync mode
  const omittedMode = buildResourceSourceManifest({
    hooks: [{ event: "resource.source.action", handler: "source.action" }],
  });
  assert.equal(validateManifest(omittedMode).valid, false);

  const asyncMode = buildResourceSourceManifest({
    hooks: [{ event: "resource.source.action", handler: "source.action", mode: "async" }],
  });
  assert.equal(validateManifest(asyncMode).valid, false);

  // Duplicate resource.source.action hooks
  const dupHook = buildResourceSourceManifest({
    hooks: [
      { event: "resource.source.action", handler: "source.a", mode: "sync" },
      { event: "resource.source.action", handler: "source.b", mode: "sync" },
    ],
  });
  assert.equal(validateManifest(dupHook).valid, false);

  // Non-http runtime
  const wasiRuntime = buildResourceSourceManifest({ runtime: "wasi", entrypoint: "plugin.wasm" });
  delete wasiRuntime.exec;
  assert.equal(validateManifest(wasiRuntime).valid, false);

  // Missing exec
  const noExec = buildResourceSourceManifest();
  delete noExec.exec;
  const noExecRes = validateManifest(noExec);
  assert.equal(noExecRes.valid, false);
  assert.ok(noExecRes.errors.some((e) => e.includes("manifest.exec")));

  // resource_source UI block with mismatched pluginId
  const wrongPluginId = buildResourceSourceManifest({
    uiBlocks: [
      {
        id: "workspace",
        type: "resource_source",
        title: "资源补全工作台",
        props: { menuKey: "dev.09a.native-demo.hub", pluginId: "dev.09a.other" },
      },
    ],
  });
  assert.equal(validateManifest(wrongPluginId).valid, false);

  // resource_source UI block missing pluginId
  const missingPluginId = buildResourceSourceManifest({
    uiBlocks: [
      {
        id: "workspace",
        type: "resource_source",
        title: "资源补全工作台",
        props: { menuKey: "dev.09a.native-demo.hub" },
      },
    ],
  });
  assert.equal(validateManifest(missingPluginId).valid, false);

  // resource_source UI block with undeclared menuKey
  const badMenuKey = buildResourceSourceManifest({
    uiBlocks: [
      {
        id: "workspace",
        type: "resource_source",
        title: "资源补全工作台",
        props: { menuKey: "dev.09a.native-demo.unknown", pluginId: "dev.09a.native-demo" },
      },
    ],
  });
  assert.equal(validateManifest(badMenuKey).valid, false);

  // resource_source UI block without resource.source.action hook
  const noHook = buildResourceSourceManifest({ hooks: [] });
  assert.equal(validateManifest(noHook).valid, false);

  // Permissions accept both string arrays and { key, reason } object arrays
  const stringPerms = buildResourceSourceManifest({
    permissions: ["admin.menu", "cloud.bridge"],
  });
  assert.equal(validateManifest(stringPerms).valid, true);

  const objectPermsWithReason = buildResourceSourceManifest({
    permissions: [
      { key: "admin.menu", reason: "展示管理后台工作台" },
      { key: "cloud.bridge", reason: "提供资源源同步检索与解锁" },
    ],
  });
  assert.equal(validateManifest(objectPermsWithReason).valid, true);

  const badReasonType = buildResourceSourceManifest({
    permissions: [{ key: "admin.menu", reason: 123 }, { key: "cloud.bridge" }],
  });
  assert.equal(validateManifest(badReasonType).valid, false);

  const dupMixedPerms = buildResourceSourceManifest({
    permissions: ["admin.menu", { key: "admin.menu", reason: "dup" }, "cloud.bridge"],
  });
  assert.equal(validateManifest(dupMixedPerms).valid, false);
});

test("SDK createPluginServer aligns with Go sidecar: raw/prefixed HMAC, sync without secret header, fail-closed, event/payload", async () => {
  const sigSecret = "sdk-sync-hmac-secret";
  const bodyObj = {
    pluginId: "dev.09a.test",
    event: "resource.source.action",
    handler: "source.action",
    payload: { action: "checkin", actor: { fbzUserId: "u1" } },
  };
  const bodyBuf = Buffer.from(JSON.stringify(bodyObj), "utf8");

  function signHeaders(secret, rawBody, { rawHex = false } = {}) {
    const ts = String(Math.floor(Date.now() / 1000));
    const bodySha = crypto.createHash("sha256").update(rawBody).digest("hex");
    const canonical = ["v1", ts, "dev.09a.test", "idem-sdk", bodySha].join("\n");
    const hexDigest = crypto.createHmac("sha256", secret).update(canonical, "utf8").digest("hex");
    return {
      "Content-Type": "application/json",
      "X-FBZ-Plugin-Id": "dev.09a.test",
      "X-FBZ-Plugin-Idempotency-Key": "idem-sdk",
      "X-FBZ-Plugin-Signature-Version": "v1",
      "X-FBZ-Plugin-Signature-Timestamp": ts,
      "X-FBZ-Plugin-Body-Sha256": bodySha,
      "X-FBZ-Plugin-Signature": rawHex ? hexDigest : `sha256=${hexDigest}`,
    };
  }

  // Raw 64-hex and sha256= both verified; double prefix rejected.
  assert.equal(verifyDispatchSignature(sigSecret, bodyBuf, signHeaders(sigSecret, bodyBuf, { rawHex: true })), true);
  assert.equal(verifyDispatchSignature(sigSecret, bodyBuf, signHeaders(sigSecret, bodyBuf, { rawHex: false })), true);
  const dblPrefix = signHeaders(sigSecret, bodyBuf, { rawHex: false });
  dblPrefix["X-FBZ-Plugin-Signature"] = `sha256=${dblPrefix["X-FBZ-Plugin-Signature"]}`;
  assert.equal(verifyDispatchSignature(sigSecret, bodyBuf, dblPrefix), false);

  // 1. Server with only `secret` accepts pure v1 HMAC sync call WITHOUT X-FBZ-Plugin-Secret header.
  const s1 = createPluginServer({
    host: "127.0.0.1",
    port: 0,
    secret: sigSecret,
    handlers: {
      "source.action": async (ctx) => ({ ok: true, event: ctx.hookEvent, action: ctx.request.action }),
    },
  });
  const addr1 = await s1.listen();
  try {
    const base = `http://127.0.0.1:${addr1.port}`;
    const rawHexRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: signHeaders(sigSecret, bodyBuf, { rawHex: true }),
      body: bodyBuf,
    });
    assert.equal(rawHexRes.status, 200);
    assert.deepEqual(await rawHexRes.json(), { ok: true, event: "resource.source.action", action: "checkin" });

    // Conflicting top-level event and hookEvent rejected with 400.
    const conflictBody = Buffer.from(JSON.stringify({
      event: "resource.source.action",
      hookEvent: "scheduler.tick",
      handler: "source.action",
    }), "utf8");
    const conflictRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: signHeaders(sigSecret, conflictBody, { rawHex: true }),
      body: conflictBody,
    });
    assert.equal(conflictRes.status, 400);
  } finally {
    await s1.close();
  }

  // 2. Server with `signatureSecret` only fails closed on unsigned requests AND rejects any X-FBZ-Plugin-Secret header even with valid HMAC.
  const s2 = createPluginServer({
    host: "127.0.0.1",
    port: 0,
    signatureSecret: sigSecret,
    handlers: { "source.action": async () => ({ ok: true }) },
  });
  const addr2 = await s2.listen();
  try {
    const base = `http://127.0.0.1:${addr2.port}`;
    const unsignedRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: bodyBuf,
    });
    assert.equal(unsignedRes.status, 401);

    const signedRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: signHeaders(sigSecret, bodyBuf, { rawHex: true }),
      body: bodyBuf,
    });
    assert.equal(signedRes.status, 200);

    // Unexpected X-FBZ-Plugin-Secret header must be rejected even with valid HMAC
    const extraSecretRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: { ...signHeaders(sigSecret, bodyBuf, { rawHex: true }), "X-FBZ-Plugin-Secret": "anything" },
      body: bodyBuf,
    });
    assert.equal(extraSecretRes.status, 401);

    const emptySecretRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: { ...signHeaders(sigSecret, bodyBuf, { rawHex: true }), "X-FBZ-Plugin-Secret": "" },
      body: bodyBuf,
    });
    assert.equal(emptySecretRes.status, 401);
  } finally {
    await s2.close();
  }

  // 3. Default Fail-Closed when both secret and signatureSecret are empty (unless allowUnauthenticated: true)
  const sClosed = createPluginServer({
    host: "127.0.0.1",
    port: 0,
    handlers: { "source.action": async () => ({ ok: true }) },
  });
  const addrClosed = await sClosed.listen();
  try {
    const res = await fetch(`http://127.0.0.1:${addrClosed.port}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: bodyBuf,
    });
    assert.equal(res.status, 401);
  } finally {
    await sClosed.close();
  }

  // 4. Dual-secret matrix matches Go sidecar: valid pure secret, pure v1 HMAC, or dual pass; any invalid header rejected; requireSignature demands HMAC.
  const dualSecret = "shared-secret";
  const dualSig = "separate-hmac";
  const sDual = createPluginServer({
    host: "127.0.0.1",
    port: 0,
    secret: dualSecret,
    signatureSecret: dualSig,
    handlers: {
      "source.action": async (ctx) => ({ ok: true, dryRun: ctx.dryRun, readOnly: ctx.readOnly }),
    },
  });
  const addrDual = await sDual.listen();
  try {
    const base = `http://127.0.0.1:${addrDual.port}`;
    // Pure secret passes
    const pureSecretRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-FBZ-Plugin-Secret": dualSecret },
      body: bodyBuf,
    });
    assert.equal(pureSecretRes.status, 200);

    // Pure v1 HMAC (with sig key OR plugin secret) passes
    const pureHmacRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: signHeaders(dualSig, bodyBuf, { rawHex: true }),
      body: bodyBuf,
    });
    assert.equal(pureHmacRes.status, 200);

    // Both valid pass
    const bothValidRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: { ...signHeaders(dualSig, bodyBuf, { rawHex: false }), "X-FBZ-Plugin-Secret": dualSecret },
      body: bodyBuf,
    });
    assert.equal(bothValidRes.status, 200);

    // Valid secret + invalid HMAC rejected
    const badHmacRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-FBZ-Plugin-Secret": dualSecret, "X-FBZ-Plugin-Signature": "deadbeef" },
      body: bodyBuf,
    });
    assert.equal(badHmacRes.status, 401);

    // Valid HMAC + wrong secret rejected
    const wrongSecretRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: { ...signHeaders(dualSig, bodyBuf, { rawHex: true }), "X-FBZ-Plugin-Secret": "wrong" },
      body: bodyBuf,
    });
    assert.equal(wrongSecretRes.status, 401);

    // Outer dryRun:false / readOnly:false MUST NOT mask inner true!
    const nestedFlagsBody = Buffer.from(JSON.stringify({
      handler: "source.action",
      dryRun: false,
      readOnly: false,
      request: { dryRun: false, readOnly: true, payload: { dryRun: true, readOnly: false } },
    }), "utf8");
    const nestedFlagsRes = await fetch(`${base}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-FBZ-Plugin-Secret": dualSecret },
      body: nestedFlagsBody,
    });
    assert.equal(nestedFlagsRes.status, 200);
    assert.deepEqual(await nestedFlagsRes.json(), { ok: true, dryRun: true, readOnly: true });
  } finally {
    await sDual.close();
  }

  // requireSignature: true rejects pure secret even when secret is configured
  const sReqSig = createPluginServer({
    host: "127.0.0.1",
    port: 0,
    secret: dualSecret,
    signatureSecret: dualSig,
    requireSignature: true,
    handlers: { "source.action": async () => ({ ok: true }) },
  });
  const addrReqSig = await sReqSig.listen();
  try {
    const pureSecretDenied = await fetch(`http://127.0.0.1:${addrReqSig.port}/hook`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-FBZ-Plugin-Secret": dualSecret },
      body: bodyBuf,
    });
    assert.equal(pureSecretDenied.status, 401);
  } finally {
    await sReqSig.close();
  }

  // 5. P2-⑤: headersDistinct distinguishes legitimate comma-containing secret from duplicate raw HTTP headers!
  function sendRawHttp(port, headerLines, bodyBuffer) {
    return new Promise((resolve, reject) => {
      const sock = net.connect(port, "127.0.0.1", () => {
        const req = [
          "POST /hook HTTP/1.1",
          `Host: 127.0.0.1:${port}`,
          "Content-Type: application/json",
          `Content-Length: ${bodyBuffer.length}`,
          "Connection: close",
          ...headerLines,
          "",
          "",
        ].join("\r\n");
        sock.write(req);
        sock.write(bodyBuffer);
      });
      const chunks = [];
      sock.on("data", (c) => chunks.push(c));
      sock.on("end", () => {
        const text = Buffer.concat(chunks).toString("utf8");
        const statusLine = text.split("\r\n", 1)[0] || "";
        const code = Number(statusLine.split(" ")[1]);
        resolve(code);
      });
      sock.on("error", reject);
    });
  }

  const commaSecret = "sec, ret";
  const sComma = createPluginServer({
    host: "127.0.0.1",
    port: 0,
    secret: commaSecret,
    handlers: { "source.action": async () => ({ ok: true }) },
  });
  const addrComma = await sComma.listen();
  try {
    // Single header containing ", " passes
    const singleCommaCode = await sendRawHttp(addrComma.port, [`X-FBZ-Plugin-Secret: ${commaSecret}`], bodyBuf);
    assert.equal(singleCommaCode, 200);

    // Duplicate headers ("sec" + "ret", which Node req.headers joins as "sec, ret") MUST be rejected 401!
    const dupSecretCode = await sendRawHttp(
      addrComma.port,
      ["X-FBZ-Plugin-Secret: sec", "X-FBZ-Plugin-Secret: ret"],
      bodyBuf,
    );
    assert.equal(dupSecretCode, 401);

    // Duplicate X-FBZ-Plugin-Signature headers MUST be rejected 401!
    const h = signHeaders(commaSecret, bodyBuf, { rawHex: true });
    const dupSigLines = Object.entries(h)
      .filter(([k]) => k.toLowerCase() !== "content-type")
      .map(([k, v]) => `${k}: ${v}`);
    dupSigLines.push(`X-FBZ-Plugin-Signature: ${h["X-FBZ-Plugin-Signature"]}`);
    const dupSigCode = await sendRawHttp(addrComma.port, dupSigLines, bodyBuf);
    assert.equal(dupSigCode, 401);
  } finally {
    await sComma.close();
  }

  // 6. P2-⑥: Strict boolean validation for requireSignature & allowUnauthenticated + complete boolean matrix
  for (const invalidOpts of [
    { requireSignature: "true" },
    { requireSignature: "false" },
    { requireSignature: 1 },
    { requireSignature: 0 },
    { requireSignature: null },
    { allowUnauthenticated: "false" },
    { allowUnauthenticated: "true" },
    { allowUnauthenticated: 1 },
    { allowUnauthenticated: 0 },
    { allowUnauthenticated: null },
  ]) {
    assert.throws(
      () =>
        createPluginServer({
          host: "127.0.0.1",
          port: 0,
          ...invalidOpts,
          handlers: { "source.action": async () => ({ ok: true }) },
        }),
      TypeError,
      `expected TypeError for invalid options ${JSON.stringify(invalidOpts)}`,
    );
  }

  // Legal boolean matrix with dual-empty secrets:
  // - (false, false) -> 401 unauthorized
  // - (false, true)  -> 401 invalid_signature
  // - (true, true)   -> 401 invalid_signature
  // - (true, false)  -> 200 without auth headers, 401 when unexpected auth headers are sent
  for (const tc of [
    { allowUnauthenticated: false, requireSignature: false, wantStatus: 401, wantError: "unauthorized" },
    { allowUnauthenticated: false, requireSignature: true, wantStatus: 401, wantError: "invalid_signature" },
    { allowUnauthenticated: true, requireSignature: true, wantStatus: 401, wantError: "invalid_signature" },
    { allowUnauthenticated: true, requireSignature: false, wantStatus: 200, wantError: null },
  ]) {
    const sMatrix = createPluginServer({
      host: "127.0.0.1",
      port: 0,
      allowUnauthenticated: tc.allowUnauthenticated,
      requireSignature: tc.requireSignature,
      handlers: { "source.action": async () => ({ ok: true }) },
    });
    const addrMatrix = await sMatrix.listen();
    try {
      const base = `http://127.0.0.1:${addrMatrix.port}`;
      const res = await fetch(`${base}/hook`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: bodyBuf,
      });
      assert.equal(res.status, tc.wantStatus, `unexpected status for ${JSON.stringify(tc)}`);
      const payload = await res.json();
      if (tc.wantError) {
        assert.deepEqual(payload, { ok: false, error: tc.wantError });
      } else {
        assert.deepEqual(payload, { ok: true });
        // Even with allowUnauthenticated: true, unexpected auth headers on an unconfigured server fail closed.
        const unexpectedSecret = await fetch(`${base}/hook`, {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-FBZ-Plugin-Secret": "unexpected" },
          body: bodyBuf,
        });
        assert.equal(unexpectedSecret.status, 401);
      }
    } finally {
      await sMatrix.close();
    }
  }

  // Configured secret + allowUnauthenticated: true MUST still enforce authentication & requireSignature!
  for (const reqSig of [false, true]) {
    const sWithSecret = createPluginServer({
      host: "127.0.0.1",
      port: 0,
      secret: dualSecret,
      allowUnauthenticated: true,
      requireSignature: reqSig,
      handlers: { "source.action": async () => ({ ok: true }) },
    });
    const addrWithSecret = await sWithSecret.listen();
    try {
      const base = `http://127.0.0.1:${addrWithSecret.port}`;
      const noHeaderRes = await fetch(`${base}/hook`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: bodyBuf,
      });
      assert.equal(noHeaderRes.status, 401);

      const secretOnlyRes = await fetch(`${base}/hook`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-FBZ-Plugin-Secret": dualSecret },
        body: bodyBuf,
      });
      assert.equal(secretOnlyRes.status, reqSig ? 401 : 200);

      const hmacRes = await fetch(`${base}/hook`, {
        method: "POST",
        headers: signHeaders(dualSecret, bodyBuf, { rawHex: true }),
        body: bodyBuf,
      });
      assert.equal(hmacRes.status, 200);
    } finally {
      await sWithSecret.close();
    }
  }
});

test("validateManifest checks menu.weight, configSchema types/metadata/showWhen, and uiBlocks rules", () => {
  // menu.weight
  for (const okWeight of [0, 10, -5]) {
    const m = buildValidNativeManifest();
    m.menu[0].weight = okWeight;
    assert.equal(validateManifest(m).valid, true);
  }
  for (const badWeight of [1.5, Number.NaN, Number.POSITIVE_INFINITY, "10"]) {
    const m = buildValidNativeManifest();
    m.menu[0].weight = badWeight;
    assert.equal(validateManifest(m).valid, false);
  }

  // All 8 configSchema types + group/helpText/options shapes/valid showWhen
  const allConfig = buildValidNativeManifest({
    configSchema: [
      { key: "k_str", type: "string", group: "基础", helpText: "字符串说明" },
      { key: "k_num", type: "number", group: "基础" },
      { key: "k_bool", type: "boolean", group: "基础" },
      { key: "k_url", type: "url", showWhen: { field: "k_bool", equals: true } },
      { key: "k_sel", type: "select", options: ["fast", { value: "slow", label: "慢速" }] },
      { key: "k_multi", type: "multiselect", options: ["a", { value: "b", label: "B" }] },
      { key: "k_sec", type: "secret" },
      { key: "k_pwd", type: "password", helpText: "" },
    ],
  });
  assert.equal(validateManifest(allConfig).valid, true);

  // Invalid group / helpText / options / showWhen
  const badGroup = buildValidNativeManifest({ configSchema: [{ key: "a", type: "string", group: "   " }] });
  assert.equal(validateManifest(badGroup).valid, false);
  const longGroup = buildValidNativeManifest({ configSchema: [{ key: "a", type: "string", group: "g".repeat(129) }] });
  assert.equal(validateManifest(longGroup).valid, false);
  const longHelp = buildValidNativeManifest({ configSchema: [{ key: "a", type: "string", helpText: "h".repeat(513) }] });
  assert.equal(validateManifest(longHelp).valid, false);
  const badHelpType = buildValidNativeManifest({ configSchema: [{ key: "a", type: "string", helpText: 123 }] });
  assert.equal(validateManifest(badHelpType).valid, false);

  for (const badOpt of ["", "  ", { value: "v" }, { label: "L" }, { value: "", label: "L" }, { value: "v", label: "" }, 42]) {
    const m = buildValidNativeManifest({ configSchema: [{ key: "s", type: "select", options: [badOpt] }] });
    assert.equal(validateManifest(m).valid, false);
  }

  const missingShowWhenRef = buildValidNativeManifest({
    configSchema: [{ key: "a", type: "string", showWhen: { field: "nonexistent", equals: true } }],
  });
  assert.equal(validateManifest(missingShowWhenRef).valid, false);

  const selfShowWhenRef = buildValidNativeManifest({
    configSchema: [{ key: "a", type: "string", showWhen: { field: "a", equals: "x" } }],
  });
  assert.equal(validateManifest(selfShowWhenRef).valid, false);

  // All 7 uiBlocks types
  const allBlocks = buildValidNativeManifest({
    uiBlocks: [
      { id: "b1", type: "metrics", title: "指标", props: { items: [] } },
      { id: "b2", type: "table", title: "表格", props: { columns: ["A"], rows: [] } },
      { id: "b3", type: "alert", title: "提示", props: { tone: "info", message: "ok" } },
      { id: "b4", type: "qr", title: "二维码", props: { value: "https://example.com" } },
      { id: "b5", type: "action_button", title: "操作", props: { label: "运行", actionUrl: "/admin/plugins/dev.09a.native-demo/run" } },
      { id: "b6", type: "form", title: "配置", props: { globalOnly: true } },
      {
        id: "b7",
        type: "request_queue",
        title: "求片队列",
        props: {
          menuKey: "dev.09a.native-demo.requests",
          actionLabel: "立即求片",
          seasonSubscription: true,
        },
      },
    ],
  });
  assert.equal(validateManifest(allBlocks).valid, true);

  // Missing / duplicate block.id and missing title
  const missingId = buildValidNativeManifest({ uiBlocks: [{ type: "alert", title: "T" }] });
  assert.equal(validateManifest(missingId).valid, false);
  const dupId = buildValidNativeManifest({
    uiBlocks: [
      { id: "dup", type: "alert", title: "A" },
      { id: "dup", type: "alert", title: "B" },
    ],
  });
  assert.equal(validateManifest(dupId).valid, false);
  const missingTitle = buildValidNativeManifest({ uiBlocks: [{ id: "a", type: "alert", title: "  " }] });
  assert.equal(validateManifest(missingTitle).valid, false);

  // form.globalOnly must be boolean
  const badGlobalOnly = buildValidNativeManifest({
    uiBlocks: [{ id: "f1", type: "form", title: "Form", props: { globalOnly: "yes" } }],
  });
  assert.equal(validateManifest(badGlobalOnly).valid, false);

  // request_queue invalid cases
  const rqNoProps = buildValidNativeManifest({
    uiBlocks: [{ id: "q1", type: "request_queue", title: "Queue" }],
  });
  assert.equal(validateManifest(rqNoProps).valid, false);

  const rqBadMenu = buildValidNativeManifest({
    uiBlocks: [{ id: "q1", type: "request_queue", title: "Queue", props: { menuKey: "missing.key", actionLabel: "Go" } }],
  });
  assert.equal(validateManifest(rqBadMenu).valid, false);

  const rqEmptyLabel = buildValidNativeManifest({
    uiBlocks: [{ id: "q1", type: "request_queue", title: "Queue", props: { menuKey: "dev.09a.native-demo.requests", actionLabel: "  " } }],
  });
  assert.equal(validateManifest(rqEmptyLabel).valid, false);

  const rqBadSeasonSub = buildValidNativeManifest({
    uiBlocks: [{
      id: "q1",
      type: "request_queue",
      title: "Queue",
      props: { menuKey: "dev.09a.native-demo.requests", actionLabel: "Go", seasonSubscription: "true" },
    }],
  });
  assert.equal(validateManifest(rqBadSeasonSub).valid, false);

  const rqNoDispatch = buildValidNativeManifest({
    hooks: [],
    uiBlocks: [{
      id: "q1",
      type: "request_queue",
      title: "Queue",
      props: { menuKey: "dev.09a.native-demo.requests", actionLabel: "Go" },
    }],
  });
  assert.equal(validateManifest(rqNoDispatch).valid, false);
});

test("createDeterministicZip supports POSIX mode, executable flag, compressionLevel, and readZipEntryMetadata", () => {
  const entries = [
    { name: "bin/plugin", data: Buffer.from("fake-elf-binary-payload-".repeat(20)), mode: 0o100755 },
    { name: "bin/helper", data: Buffer.from("helper-script"), executable: true },
    { name: "manifest.json", data: Buffer.from('{"id":"demo"}\n'), mode: 0o100644 },
    { name: "plain.txt", data: Buffer.from("compat") },
  ];

  const zipA = createDeterministicZip(entries, { compressionLevel: 6 });
  const zipB = createDeterministicZip([...entries].reverse(), { compressionLevel: 6 });
  assert.equal(Buffer.compare(zipA, zipB), 0);

  const meta = readZipEntryMetadata(zipA);
  assert.equal(meta.size, 4);

  const binMeta = meta.get("bin/plugin");
  assert.equal(binMeta.versionMadeBy, 0x0314);
  assert.equal(binMeta.externalAttributes, (0o100755 << 16) >>> 0);
  assert.equal(binMeta.mode, 0o100755);

  const helperMeta = meta.get("bin/helper");
  assert.equal(helperMeta.versionMadeBy, 0x0314);
  assert.equal(helperMeta.externalAttributes, (0o100755 << 16) >>> 0);
  assert.equal(helperMeta.mode, 0o100755);

  const manifestMeta = meta.get("manifest.json");
  assert.equal(manifestMeta.versionMadeBy, 0x0314);
  assert.equal(manifestMeta.externalAttributes, (0o100644 << 16) >>> 0);
  assert.equal(manifestMeta.mode, 0o100644);

  const plainMeta = meta.get("plain.txt");
  assert.equal(plainMeta.versionMadeBy, 20);
  assert.equal(plainMeta.externalAttributes, 0);
  assert.equal(plainMeta.mode, 0);

  // readZipEntries preserves Map<string, Buffer> contract
  const simple = readZipEntries(zipA);
  assert.equal(Buffer.isBuffer(simple.get("bin/plugin")), true);
  assert.equal(simple.get("plain.txt").toString("utf8"), "compat");

  // compressionLevel 0 (store)
  const storedZip = createDeterministicZip([{ name: "a.txt", data: Buffer.from("aaaa".repeat(50)) }], { compressionLevel: 0 });
  assert.equal(readZipEntries(storedZip).get("a.txt").length, 200);

  // Invalid modes and compressionLevel rejected
  assert.throws(() => createDeterministicZip([{ name: "x", data: Buffer.from("x"), mode: 0o755 }]), /Invalid POSIX/);
  assert.throws(() => createDeterministicZip([{ name: "x", data: Buffer.from("x"), mode: 0o040755 }]), /Invalid POSIX/);
  assert.throws(() => createDeterministicZip([{ name: "x", data: Buffer.from("x"), mode: 0o120777 }]), /Invalid POSIX/);
  assert.throws(() => createDeterministicZip([{ name: "x", data: Buffer.from("x") }], { compressionLevel: 12 }), /compressionLevel/);
});

test("native Go plugin end-to-end: sync-checksums, whitelist pack, fallback sdk bundling, sign/verify, and error guards", () => {
  const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "fbz-native-e2e-"));
  const pluginDir = path.join(tmpRoot, "demo-native");
  const distDir = path.join(tmpRoot, "dist");
  const distDir2 = path.join(tmpRoot, "dist2");
  const keyFile = path.join(tmpRoot, "keypair.json");

  try {
    fs.mkdirSync(path.join(pluginDir, "bin"), { recursive: true });
    fs.mkdirSync(path.join(pluginDir, "cmd", "demo"), { recursive: true });
    fs.mkdirSync(path.join(pluginDir, "internal"), { recursive: true });

    const amd64Bin = Buffer.from("#!/bin/sh\necho amd64-binary-payload\n", "utf8");
    const arm64Bin = Buffer.from("#!/bin/sh\necho arm64-binary-payload\n", "utf8");
    fs.writeFileSync(path.join(pluginDir, "bin", "demo-linux-amd64"), amd64Bin);
    fs.writeFileSync(path.join(pluginDir, "bin", "demo-linux-arm64"), arm64Bin);
    fs.writeFileSync(path.join(pluginDir, "cmd", "demo", "main.go"), "package main\nfunc main() {}\n");
    fs.writeFileSync(path.join(pluginDir, "go.mod"), "module example.com/demo\n\ngo 1.24\n");
    fs.writeFileSync(path.join(pluginDir, "internal", "logic_test.go"), "package internal\n");
    fs.writeFileSync(path.join(pluginDir, "build.sh"), "#!/bin/sh\n");
    fs.writeFileSync(path.join(pluginDir, "README.md"), "# Demo Native Plugin\n");
    fs.writeFileSync(path.join(pluginDir, "LICENSE"), "MIT\n");

    // Start with stale sha256 + orphan key
    const manifest = buildValidNativeManifest();
    manifest.exec.sha256["x86_64-apple-darwin"] = "f".repeat(64);
    fs.writeFileSync(path.join(pluginDir, "manifest.json"), `${JSON.stringify(manifest, null, 2)}\n`);

    const syncOut = JSON.parse(runCli(["sync-checksums", pluginDir]));
    assert.equal(syncOut.ok, true);
    assert.equal(syncOut.sha256["x86_64-unknown-linux-gnu"], sha256Hex(amd64Bin));
    assert.equal(syncOut.sha256["aarch64-unknown-linux-gnu"], sha256Hex(arm64Bin));
    assert.equal("x86_64-apple-darwin" in syncOut.sha256, false);

    const syncedManifest = JSON.parse(fs.readFileSync(path.join(pluginDir, "manifest.json"), "utf8"));
    assert.deepEqual(Object.keys(syncedManifest.exec.sha256), [
      "x86_64-unknown-linux-gnu",
      "aarch64-unknown-linux-gnu",
    ]);

    // Deterministic whitelist pack
    const pack1 = JSON.parse(runCli(["pack", pluginDir, "--out-dir", distDir]));
    const pack2 = JSON.parse(runCli(["pack", pluginDir, "--out-dir", distDir2]));
    assert.equal(pack1.checksumSha256, pack2.checksumSha256);

    const meta = readZipEntryMetadata(fs.readFileSync(pack1.zipPath));
    assert.deepEqual(
      [...meta.keys()].sort(),
      [
        "LICENSE",
        "README.md",
        "bin/demo-linux-amd64",
        "bin/demo-linux-arm64",
        "manifest.json",
      ],
    );
    assert.equal(meta.has("sdk.mjs"), false);
    assert.equal(meta.has("go.mod"), false);
    assert.equal(meta.has("cmd/demo/main.go"), false);
    assert.equal(meta.has("internal/logic_test.go"), false);
    assert.equal(meta.has("build.sh"), false);

    for (const binRel of ["bin/demo-linux-amd64", "bin/demo-linux-arm64"]) {
      const m = meta.get(binRel);
      assert.equal((m.versionMadeBy >> 8), 3);
      assert.equal(m.mode, 0o100755);
    }
    for (const docRel of ["manifest.json", "README.md", "LICENSE"]) {
      assert.equal(meta.get(docRel).mode, 0o100644);
    }

    // Ed25519 sign + verify + tamper detection
    const keyInfo = JSON.parse(runCli(["keygen", "--out", keyFile]));
    const sigOut = JSON.parse(runCli(["sign", pack1.zipPath, "--key-file", keyFile]));
    const verifyOut = JSON.parse(runCli([
      "verify",
      pack1.zipPath,
      "--signature",
      sigOut.savedTo,
      "--public-key",
      keyInfo.publicKeyHex,
    ]));
    assert.equal(verifyOut.valid, true);

    const tamperedZip = path.join(tmpRoot, "tampered.zip");
    const tamperedBytes = Buffer.from(fs.readFileSync(pack1.zipPath));
    tamperedBytes[tamperedBytes.length - 1] ^= 0xff;
    fs.writeFileSync(tamperedZip, tamperedBytes);
    assert.throws(() => runCli([
      "verify",
      tamperedZip,
      "--signature",
      sigOut.savedTo,
      "--public-key",
      keyInfo.publicKeyHex,
    ]));

    // Optional exec.fallback.script (.mjs) bundles sdk.mjs
    const fallbackManifest = structuredClone(syncedManifest);
    fallbackManifest.exec.fallback = { kind: "node", script: "fallback.mjs" };
    fs.writeFileSync(path.join(pluginDir, "manifest.json"), `${JSON.stringify(fallbackManifest, null, 2)}\n`);
    fs.writeFileSync(
      path.join(pluginDir, "fallback.mjs"),
      'import { createPluginServer } from "../../sdk/index.mjs";\nexport { createPluginServer };\n',
    );
    const packFallback = JSON.parse(runCli(["pack", pluginDir, "--out-dir", distDir, "--force"]));
    const fallbackMeta = readZipEntryMetadata(fs.readFileSync(packFallback.zipPath));
    assert.equal(fallbackMeta.has("fallback.mjs"), true);
    assert.equal(fallbackMeta.has("sdk.mjs"), true);
    assert.equal(fallbackMeta.get("fallback.mjs").mode, 0o100644);
    assert.equal(fallbackMeta.get("sdk.mjs").mode, 0o100644);
    assert.match(fallbackMeta.get("fallback.mjs").data.toString("utf8"), /from "\.\/sdk\.mjs"/);

    // SHA-256 mismatch fails pack
    const badShaManifest = structuredClone(syncedManifest);
    badShaManifest.exec.sha256["x86_64-unknown-linux-gnu"] = "0".repeat(64);
    fs.writeFileSync(path.join(pluginDir, "manifest.json"), `${JSON.stringify(badShaManifest, null, 2)}\n`);
    assert.throws(() => runCli(["pack", pluginDir, "--out-dir", distDir, "--force"]));

    // Missing binary fails pack
    fs.writeFileSync(path.join(pluginDir, "manifest.json"), `${JSON.stringify(syncedManifest, null, 2)}\n`);
    fs.rmSync(path.join(pluginDir, "bin", "demo-linux-arm64"));
    assert.throws(() => runCli(["pack", pluginDir, "--out-dir", distDir, "--force"]));

    // Symlink binary refused by both sync-checksums and pack
    fs.symlinkSync(
      path.join(pluginDir, "bin", "demo-linux-amd64"),
      path.join(pluginDir, "bin", "demo-linux-arm64"),
    );
    assert.throws(() => runCli(["sync-checksums", pluginDir]));
    assert.throws(() => runCli(["pack", pluginDir, "--out-dir", distDir, "--force"]));

    // Intermediate directory symlink escaping pluginDir refused by both sync-checksums and pack
    const outsideBinDir = path.join(tmpRoot, "outside-bin");
    fs.mkdirSync(outsideBinDir, { recursive: true });
    fs.writeFileSync(path.join(outsideBinDir, "demo-linux-amd64"), amd64Bin);
    fs.writeFileSync(path.join(outsideBinDir, "demo-linux-arm64"), arm64Bin);
    fs.rmSync(path.join(pluginDir, "bin"), { recursive: true, force: true });
    fs.symlinkSync(outsideBinDir, path.join(pluginDir, "bin"));
    assert.throws(() => runCli(["sync-checksums", pluginDir]));
    assert.throws(() => runCli(["pack", pluginDir, "--out-dir", distDir, "--force"]));
  } finally {
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  }
});
