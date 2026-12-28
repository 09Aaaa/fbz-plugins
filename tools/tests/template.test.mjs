import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { readZipEntries } from "../lib/zip.mjs";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(__dirname, "..", "..");
const CLI_PATH = path.join(REPO_ROOT, "tools", "fbz-plugin.mjs");
const STARTER_DIR = path.join(REPO_ROOT, "templates", "http-node-starter");

function getFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      const port = addr.port;
      srv.close(() => resolve(port));
    });
  });
}

async function waitForHealth(url, timeoutMs = 5000) {
  const deadline = Date.now() + timeoutMs;
  let lastErr;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url);
      if (res.ok) return res;
    } catch (err) {
      lastErr = err;
    }
    await new Promise((r) => setTimeout(r, 50));
  }
  throw lastErr || new Error(`Timed out waiting for ${url}`);
}

test("packed starter template runs standalone from isolated temp directory", async () => {
  const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "fbz-template-e2e-"));
  const distDir = path.join(tmpRoot, "dist");
  const extractDir = path.join(tmpRoot, "extracted");
  let child = null;

  try {
    const packOut = JSON.parse(
      execFileSync(process.execPath, [CLI_PATH, "pack", STARTER_DIR, "--out-dir", distDir], {
        cwd: REPO_ROOT,
        encoding: "utf8",
      }),
    );

    const zipBuffer = fs.readFileSync(packOut.zipPath);
    const entries = readZipEntries(zipBuffer);
    fs.mkdirSync(extractDir, { recursive: true });
    for (const [name, data] of entries.entries()) {
      const dest = path.join(extractDir, name);
      fs.mkdirSync(path.dirname(dest), { recursive: true });
      fs.writeFileSync(dest, data);
    }

    const port = await getFreePort();
    const secret = "e2e-starter-secret";
    child = spawn(process.execPath, ["server.mjs"], {
      cwd: extractDir,
      env: {
        PATH: process.env.PATH,
        FBZ_PLUGIN_BIND: `127.0.0.1:${port}`,
        FBZ_PLUGIN_SECRET: secret,
      },
      stdio: ["ignore", "pipe", "pipe"],
    });

    const baseUrl = `http://127.0.0.1:${port}`;
    const healthRes = await waitForHealth(`${baseUrl}/health`);
    assert.equal(healthRes.status, 200);
    assert.deepEqual(await healthRes.json(), { ok: true });

    const hookRes = await fetch(`${baseUrl}/hook`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-FBZ-Plugin-Secret": secret,
      },
      body: JSON.stringify({
        pluginId: "dev.09a.starter",
        hookEvent: "library.scan.completed",
        handler: "onScanCompleted",
        dryRun: true,
        config: { enabled_notice: true },
        request: { libraryId: "lib-1" },
      }),
    });
    assert.equal(hookRes.status, 200);
    const body = await hookRes.json();
    assert.equal(body.ok, true);
    assert.equal(body.pluginId, "dev.09a.starter");
    assert.equal(body.handler, "onScanCompleted");
    assert.equal(body.dryRun, true);
    assert.equal(body.action, "noop");
    assert.equal(body.reason, "dry_run");
    assert.deepEqual(body.received, { libraryId: "lib-1" });
  } finally {
    if (child && child.exitCode === null) {
      await new Promise((resolve) => {
        const timer = setTimeout(() => {
          child.kill("SIGKILL");
          resolve();
        }, 2000);
        child.once("exit", () => {
          clearTimeout(timer);
          resolve();
        });
        child.kill("SIGTERM");
      });
    }
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  }
});
