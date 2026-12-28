import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  generateKeypair,
  sha256Hex,
  signPackage,
  verifyPackageSignature,
} from "../lib/crypto.mjs";
import {
  OFFICIAL_HOOKS,
  OFFICIAL_PERMISSIONS,
  WASI_ONLY_HOOKS,
  validateManifest,
} from "../lib/manifest-schema.mjs";
import { readZipEntries } from "../lib/zip.mjs";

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

test("manifest schema exposes exact 25 permissions, 75 hooks, and 2 WASI-only hooks", () => {
  assert.equal(OFFICIAL_PERMISSIONS.length, 25);
  assert.equal(new Set(OFFICIAL_PERMISSIONS).size, 25);
  assert.equal(OFFICIAL_HOOKS.length, 75);
  assert.equal(new Set(OFFICIAL_HOOKS).size, 75);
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

  // /admin/plugins/<id>/config collision
  const configCollision = structuredClone(base);
  configCollision.menu = [
    { key: "dev.09a.starter.cfg", title: "Cfg", path: "/admin/plugins/dev.09a.starter/config" },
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
