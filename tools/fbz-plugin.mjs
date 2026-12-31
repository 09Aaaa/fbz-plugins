#!/usr/bin/env node
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  derivePublicKey,
  generateKeypair,
  sha256Hex,
  signPackage,
  verifyPackageSignature,
} from "./lib/crypto.mjs";
import { validateManifest } from "./lib/manifest-schema.mjs";
import { createDeterministicZip, readZipEntries, readZipEntryMetadata } from "./lib/zip.mjs";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, "..");
const TEMPLATE_DIR = path.join(REPO_ROOT, "templates", "http-node-starter");
const PLUGINS_DIR = path.join(REPO_ROOT, "plugins");
const SDK_ENTRY = path.join(REPO_ROOT, "sdk", "index.mjs");

const SLUG_RE = /^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$/;
const RELATIVE_SDK_SPEC_RE = /(?<quote>["'])((?:\.\.\/)+sdk\/index\.mjs)\k<quote>/g;

function printHelp() {
  console.log(`Usage: node tools/fbz-plugin.mjs <command> [options]

Commands:
  init <slug> [--name "..."] [--id dev.09a.<slug>] [--dir plugins/<slug>] [--force]
      Scaffold a new HTTP Node.js plugin from templates/http-node-starter.

  validate <pluginDir|manifest.json>
      Validate a plugin manifest against the official FBZ schema.

  validate-all
      Validate templates/http-node-starter and all plugins under plugins/.

  pack <pluginDir> [--out-dir dist] [--force] [--payload-only] [--sign-key-env ENV] [--key-id ID]
      Validate and pack a plugin into a deterministic ZIP + SHA256 + install payload.

  pack-all [--out-dir dist] [--force]
      Pack every plugin directory under plugins/.

  sync-checksums <pluginDir>
      Recompute exec.sha256 for a native plugin from its declared exec.binaries.

  sign <zipPath> [--key-env FBZ_PLUGIN_SIGNING_PRIVATE_KEY_HEX] [--key-file <path>] [--key-id <id>] [--out <path>]
      Sign a packaged ZIP using Ed25519 (fbz-plugin-package-v1).
      Note: private keys are read from --key-file or environment variable only.

  verify <zipPath> --signature <envelope|sig.json> --public-key <64hex>
      Verify archive SHA-256 and Ed25519 signature envelope.

  keygen [--out <path>]
      Generate an Ed25519 keypair (writes 0600 file when --out is given).
`);
}

function parseCliArgs(argv) {
  const positionals = [];
  const flags = {};
  for (let i = 0; i < argv.length; i += 1) {
    const token = argv[i];
    if (token === "--") {
      positionals.push(...argv.slice(i + 1));
      break;
    }
    if (token.startsWith("--")) {
      const eqIdx = token.indexOf("=");
      if (eqIdx !== -1) {
        flags[token.slice(2, eqIdx)] = token.slice(eqIdx + 1);
        continue;
      }
      const key = token.slice(2);
      const next = argv[i + 1];
      if (key === "force" || key === "payload-only" || key === "help") {
        flags[key] = true;
      } else if (next !== undefined && !next.startsWith("--")) {
        flags[key] = next;
        i += 1;
      } else {
        flags[key] = true;
      }
    } else if (token === "-h") {
      flags.help = true;
    } else {
      positionals.push(token);
    }
  }
  return { positionals, flags };
}

function fail(message, code = 1) {
  console.error(`Error: ${message}`);
  process.exit(code);
}

function readManifestFile(target) {
  const resolved = path.resolve(target);
  if (!fs.existsSync(resolved)) {
    throw new Error(`Path does not exist: ${resolved}`);
  }
  const stat = fs.statSync(resolved);
  const manifestPath = stat.isDirectory() ? path.join(resolved, "manifest.json") : resolved;
  if (!fs.existsSync(manifestPath)) {
    throw new Error(`manifest.json not found at: ${manifestPath}`);
  }
  const rawBuffer = fs.readFileSync(manifestPath);
  let manifest;
  try {
    manifest = JSON.parse(rawBuffer.toString("utf8"));
  } catch (err) {
    throw new Error(`Failed to parse JSON in ${manifestPath}: ${err.message}`);
  }
  return {
    pluginDir: path.dirname(manifestPath),
    manifestPath,
    rawBuffer,
    manifest,
  };
}

function validateTarget(target) {
  const info = readManifestFile(target);
  const result = validateManifest(info.manifest, { rawSizeBytes: info.rawBuffer.length });
  return { ...info, ...result };
}

function isExcludedRelativePath(relPosix) {
  const parts = relPosix.split("/");
  if (parts.some((p) => p === "node_modules" || p === "tests" || p === ".DS_Store")) {
    return true;
  }
  if (relPosix.endsWith(".test.mjs")) {
    return true;
  }
  return false;
}

function walkPluginFiles(rootDir) {
  const files = [];
  function walk(currentDir) {
    const dirents = fs.readdirSync(currentDir, { withFileTypes: true });
    dirents.sort((a, b) => a.name.localeCompare(b.name));
    for (const dirent of dirents) {
      const fullPath = path.join(currentDir, dirent.name);
      const lstat = fs.lstatSync(fullPath);
      if (lstat.isSymbolicLink()) {
        throw new Error(`Refusing to pack symlink: ${fullPath}`);
      }
      const relPosix = path.relative(rootDir, fullPath).split(path.sep).join("/");
      if (isExcludedRelativePath(relPosix)) continue;
      if (lstat.isDirectory()) {
        walk(fullPath);
      } else if (lstat.isFile()) {
        files.push({ fullPath, relPosix });
      }
    }
  }
  walk(rootDir);
  return files;
}

const POSIX_FILE_MODE = 0o100644;
const POSIX_EXEC_MODE = 0o100755;
const NATIVE_OPTIONAL_ROOT_FILES = ["README.md", "LICENSE"];

function isPathInside(parentDir, childDir) {
  const rel = path.relative(parentDir, childDir);
  return rel === "" || (!rel.startsWith("..") && !path.isAbsolute(rel));
}

function assertSafeRelativeFilePath(pluginDir, relPath, label) {
  if (typeof relPath !== "string" || relPath.length === 0 || relPath.includes("\0")) {
    throw new Error(`${label} must be a non-empty relative path`);
  }
  if (relPath.startsWith("/") || relPath.startsWith("\\") || relPath.includes("\\") || /^[A-Za-z]:/.test(relPath) || relPath.endsWith("/")) {
    throw new Error(`${label} "${relPath}" must be a safe POSIX relative path`);
  }
  if (relPath.split("/").some((seg) => !seg || seg === "." || seg === "..")) {
    throw new Error(`${label} "${relPath}" contains invalid path segment`);
  }
  const fullPath = path.resolve(pluginDir, relPath);
  if (!isPathInside(pluginDir, fullPath)) {
    throw new Error(`${label} "${relPath}" escapes plugin directory "${pluginDir}"`);
  }
  return fullPath;
}

function readRegularFileNoSymlink(fullPath, label, pluginDir) {
  const rootDir = pluginDir ? path.resolve(pluginDir) : null;
  if (rootDir) {
    if (!isPathInside(rootDir, fullPath)) {
      throw new Error(`${label} escapes plugin directory "${rootDir}"`);
    }
    const rel = path.relative(rootDir, fullPath);
    if (rel !== "") {
      let current = rootDir;
      for (const seg of rel.split(path.sep)) {
        current = path.join(current, seg);
        let segStat;
        try {
          segStat = fs.lstatSync(current);
        } catch (err) {
          if (err && err.code === "ENOENT") {
            throw new Error(`${label} not found: ${fullPath}`);
          }
          throw err;
        }
        if (segStat.isSymbolicLink()) {
          throw new Error(`Refusing symlink for ${label}: ${current}`);
        }
      }
    }
  }

  let lstat;
  try {
    lstat = fs.lstatSync(fullPath);
  } catch (err) {
    if (err && err.code === "ENOENT") {
      throw new Error(`${label} not found: ${fullPath}`);
    }
    throw err;
  }
  if (lstat.isSymbolicLink()) {
    throw new Error(`Refusing symlink for ${label}: ${fullPath}`);
  }
  if (!lstat.isFile()) {
    throw new Error(`${label} is not a regular file: ${fullPath}`);
  }
  if (rootDir) {
    const realRoot = fs.realpathSync(rootDir);
    const realFile = fs.realpathSync(fullPath);
    if (!isPathInside(realRoot, realFile)) {
      throw new Error(`${label} resolves outside plugin directory "${realRoot}": ${realFile}`);
    }
  }
  return fs.readFileSync(fullPath);
}

function readOptionalRootFileNoSymlink(pluginDir, filename) {
  const fullPath = path.join(pluginDir, filename);
  let lstat;
  try {
    lstat = fs.lstatSync(fullPath);
  } catch (err) {
    if (err && err.code === "ENOENT") return null;
    throw err;
  }
  if (lstat.isSymbolicLink()) {
    throw new Error(`Refusing to pack symlink: ${fullPath}`);
  }
  if (!lstat.isFile()) {
    return null;
  }
  return fs.readFileSync(fullPath);
}

function rewriteSdkImportsForEntry(source, entryDir, entryFullPath) {
  let rewritten = false;
  const output = source.replace(RELATIVE_SDK_SPEC_RE, (match, quote, specifier) => {
    const resolvedTarget = path.resolve(path.dirname(entryFullPath), specifier);
    const pointsToRepoSdk = resolvedTarget === SDK_ENTRY;
    const looksLikeRepoSdk = /^(?:\.\.\/)+sdk\/index\.mjs$/.test(specifier);
    if (!pointsToRepoSdk && !looksLikeRepoSdk) {
      return match;
    }
    rewritten = true;
    const relToRootSdk = path.posix.relative(entryDir || ".", "sdk.mjs");
    const nextSpec = relToRootSdk.startsWith(".") ? relToRootSdk : `./${relToRootSdk}`;
    return `${quote}${nextSpec}${quote}`;
  });
  return { output, rewritten };
}

function ensureSafeOutputFile(outPath, force) {
  if (fs.existsSync(outPath) && !force) {
    throw new Error(`Output file already exists: ${outPath} (use --force to overwrite)`);
  }
}

function listPluginSubdirs(parentDir) {
  if (!fs.existsSync(parentDir)) return [];
  const entries = fs.readdirSync(parentDir, { withFileTypes: true });
  return entries
    .filter((d) => d.isDirectory() && fs.existsSync(path.join(parentDir, d.name, "manifest.json")))
    .sort((a, b) => a.name.localeCompare(b.name))
    .map((d) => path.join(parentDir, d.name));
}

function readSigningKey({ keyEnv, keyFile }) {
  if (keyFile) {
    const resolved = path.resolve(keyFile);
    if (!fs.existsSync(resolved)) {
      throw new Error(`Signing key file does not exist: ${resolved}`);
    }
    const content = fs.readFileSync(resolved, "utf8").trim();
    if (content.startsWith("{")) {
      const parsed = JSON.parse(content);
      if (typeof parsed.privateKeyHex !== "string" || !parsed.privateKeyHex.trim()) {
        throw new Error(`Key file JSON missing privateKeyHex: ${resolved}`);
      }
      return {
        privateKeyHex: parsed.privateKeyHex.trim(),
        keyId: typeof parsed.keyId === "string" ? parsed.keyId.trim() : "",
      };
    }
    return { privateKeyHex: content, keyId: "" };
  }
  const envName = keyEnv || "FBZ_PLUGIN_SIGNING_PRIVATE_KEY_HEX";
  const fromEnv = process.env[envName];
  if (!fromEnv || !fromEnv.trim()) {
    throw new Error(`Signing private key not found in env var ${envName}`);
  }
  return { privateKeyHex: fromEnv.trim(), keyId: "" };
}

function packPlugin(pluginDirInput, options = {}) {
  const {
    outDir = path.join(REPO_ROOT, "dist"),
    force = false,
    signKeyEnv,
    keyId,
  } = options;

  const pluginDir = path.resolve(pluginDirInput);
  const resolvedOutDir = path.resolve(outDir);

  if (isPathInside(pluginDir, resolvedOutDir)) {
    throw new Error(`Output directory "${resolvedOutDir}" must be outside plugin directory "${pluginDir}"`);
  }

  const validated = validateTarget(pluginDir);
  if (!validated.valid) {
    throw new Error(`Manifest validation failed for ${pluginDir}:\n- ${validated.errors.join("\n- ")}`);
  }

  const { manifest } = validated;
  const isNative = manifest.exec?.kind === "native";

  let zipEntries;
  let zipOptions;

  if (isNative) {
    const entryMap = new Map();
    const binaryBufferCache = new Map();
    const declaredBinaryPaths = new Set();
    let sdkBundledNeeded = false;

    const manifestPath = path.join(pluginDir, "manifest.json");
    const manifestBytes = readRegularFileNoSymlink(manifestPath, "manifest.json", pluginDir);
    entryMap.set("manifest.json", { data: manifestBytes, mode: POSIX_FILE_MODE });

    for (const [targetKey, relBinary] of Object.entries(manifest.exec.binaries)) {
      const binPath = assertSafeRelativeFilePath(pluginDir, relBinary, `native binary (${targetKey})`);
      let binBuf = binaryBufferCache.get(relBinary);
      if (!binBuf) {
        binBuf = readRegularFileNoSymlink(binPath, `native binary "${relBinary}" (${targetKey})`, pluginDir);
        binaryBufferCache.set(relBinary, binBuf);
      }
      const actualDigest = sha256Hex(binBuf);
      const expectedDigest = manifest.exec.sha256[targetKey].toLowerCase();
      if (actualDigest !== expectedDigest) {
        throw new Error(`SHA-256 mismatch for native binary "${relBinary}" (${targetKey}): expected ${expectedDigest}, got ${actualDigest}`);
      }
      declaredBinaryPaths.add(relBinary);
      entryMap.set(relBinary, { data: binBuf, mode: POSIX_EXEC_MODE });
    }

    if (manifest.exec.fallback?.script) {
      const fallbackRel = manifest.exec.fallback.script;
      if (fallbackRel === "manifest.json" || declaredBinaryPaths.has(fallbackRel)) {
        throw new Error(`Fallback script "${fallbackRel}" conflicts with reserved or binary entry`);
      }
      const fallbackPath = assertSafeRelativeFilePath(pluginDir, fallbackRel, "fallback script");
      let data = readRegularFileNoSymlink(fallbackPath, `fallback script "${fallbackRel}"`, pluginDir);
      if (fallbackRel.endsWith(".mjs")) {
        const entryDir = path.posix.dirname(fallbackRel);
        const { output, rewritten } = rewriteSdkImportsForEntry(
          data.toString("utf8"),
          entryDir === "." ? "" : entryDir,
          fallbackPath,
        );
        if (rewritten) {
          sdkBundledNeeded = true;
          data = Buffer.from(output, "utf8");
        }
      }
      entryMap.set(fallbackRel, { data, mode: POSIX_FILE_MODE });
    }

    if (sdkBundledNeeded && !entryMap.has("sdk.mjs")) {
      if (!fs.existsSync(SDK_ENTRY)) {
        throw new Error(`Repository SDK not found at ${SDK_ENTRY}`);
      }
      entryMap.set("sdk.mjs", { data: fs.readFileSync(SDK_ENTRY), mode: POSIX_FILE_MODE });
    }

    for (const rootFile of NATIVE_OPTIONAL_ROOT_FILES) {
      if (entryMap.has(rootFile)) continue;
      const rootBuf = readOptionalRootFileNoSymlink(pluginDir, rootFile);
      if (rootBuf !== null) {
        entryMap.set(rootFile, { data: rootBuf, mode: POSIX_FILE_MODE });
      }
    }

    zipEntries = Array.from(entryMap.entries()).map(([name, item]) => ({
      name,
      data: item.data,
      mode: item.mode,
    }));
    zipOptions = { compressionLevel: 6 };
  } else {
    if (manifest.exec?.fallback?.script) {
      const fallbackPath = path.join(pluginDir, manifest.exec.fallback.script);
      if (!fs.existsSync(fallbackPath)) {
        throw new Error(`Declared fallback script "${manifest.exec.fallback.script}" not found in ${pluginDir}`);
      }
    }

    const walked = walkPluginFiles(pluginDir);
    const entryMap = new Map();
    let sdkBundledNeeded = false;

    for (const file of walked) {
      let data = fs.readFileSync(file.fullPath);
      if (file.relPosix.endsWith(".mjs")) {
        const entryDir = path.posix.dirname(file.relPosix);
        const { output, rewritten } = rewriteSdkImportsForEntry(
          data.toString("utf8"),
          entryDir === "." ? "" : entryDir,
          file.fullPath,
        );
        if (rewritten) {
          sdkBundledNeeded = true;
          data = Buffer.from(output, "utf8");
        }
      }
      entryMap.set(file.relPosix, data);
    }

    if (sdkBundledNeeded && !entryMap.has("sdk.mjs")) {
      if (!fs.existsSync(SDK_ENTRY)) {
        throw new Error(`Repository SDK not found at ${SDK_ENTRY}`);
      }
      entryMap.set("sdk.mjs", fs.readFileSync(SDK_ENTRY));
    }

    zipEntries = Array.from(entryMap.entries()).map(([name, data]) => ({ name, data }));
    zipOptions = undefined;
  }

  const zipBuffer = createDeterministicZip(zipEntries, zipOptions);

  // Re-read and verify archive integrity.
  const roundTripMeta = readZipEntryMetadata(zipBuffer);
  if (!roundTripMeta.has("manifest.json")) {
    throw new Error("Pack verification failed: manifest.json missing from ZIP root");
  }
  if (manifest.exec?.fallback?.script && !roundTripMeta.has(manifest.exec.fallback.script)) {
    throw new Error(`Pack verification failed: fallback script "${manifest.exec.fallback.script}" missing from ZIP`);
  }
  if (isNative) {
    for (const [targetKey, relBinary] of Object.entries(manifest.exec.binaries)) {
      const meta = roundTripMeta.get(relBinary);
      if (!meta) {
        throw new Error(`Pack verification failed: native binary "${relBinary}" (${targetKey}) missing from ZIP`);
      }
      const actualDigest = sha256Hex(meta.data);
      const expectedDigest = manifest.exec.sha256[targetKey].toLowerCase();
      if (actualDigest !== expectedDigest) {
        throw new Error(`Pack verification failed: SHA-256 mismatch for "${relBinary}" (${targetKey}) in ZIP: expected ${expectedDigest}, got ${actualDigest}`);
      }
      if ((meta.versionMadeBy >> 8) !== 3) {
        throw new Error(`Pack verification failed: "${relBinary}" (${targetKey}) missing Unix versionMadeBy header`);
      }
      if (meta.mode !== POSIX_EXEC_MODE) {
        throw new Error(`Pack verification failed: "${relBinary}" (${targetKey}) expected mode 0o100755, got 0o${meta.mode.toString(8)}`);
      }
    }
  }
  for (const [entryName, meta] of roundTripMeta.entries()) {
    if (entryName.endsWith(".mjs")) {
      const content = meta.data.toString("utf8");
      if (RELATIVE_SDK_SPEC_RE.test(content)) {
        RELATIVE_SDK_SPEC_RE.lastIndex = 0;
        throw new Error(`Pack verification failed: "${entryName}" still contains relative sdk/index.mjs import`);
      }
      RELATIVE_SDK_SPEC_RE.lastIndex = 0;
    }
  }

  const checksumSha256 = sha256Hex(zipBuffer);
  const manifestRawFromZip = roundTripMeta.get("manifest.json").data;
  const manifestHashSha256 = sha256Hex(manifestRawFromZip);
  const manifestFromZip = JSON.parse(manifestRawFromZip.toString("utf8"));

  fs.mkdirSync(resolvedOutDir, { recursive: true });
  const baseName = `${manifest.id}-${manifest.version}`;
  const zipFilename = `${baseName}.zip`;
  const zipPath = path.join(resolvedOutDir, zipFilename);
  const shaPath = path.join(resolvedOutDir, `${baseName}.sha256`);
  const payloadPath = path.join(resolvedOutDir, `${baseName}.install-payload.json`);
  const sigPath = path.join(resolvedOutDir, `${baseName}.sig.json`);

  ensureSafeOutputFile(zipPath, force);
  ensureSafeOutputFile(shaPath, force);
  ensureSafeOutputFile(payloadPath, force);

  let signatureEnvelope = null;
  let signedInfo = null;
  if (signKeyEnv && process.env[signKeyEnv] && process.env[signKeyEnv].trim()) {
    ensureSafeOutputFile(sigPath, force);
    const privateKeyHex = process.env[signKeyEnv].trim();
    const signed = signPackage({
      pluginId: manifest.id,
      version: manifest.version,
      archiveSha256: checksumSha256,
      manifestSha256: manifestHashSha256,
      privateKeyHex,
      keyId,
    });
    signatureEnvelope = signed.envelope;
    signedInfo = {
      pluginId: manifest.id,
      version: manifest.version,
      archive: zipFilename,
      archiveSha256: checksumSha256,
      manifestHashSha256,
      keyId: signed.keyId,
      publicKeyHex: signed.publicKeyHex,
      signature: signed.envelope,
    };
  }

  fs.writeFileSync(zipPath, zipBuffer);
  fs.writeFileSync(shaPath, `${checksumSha256}  ${zipFilename}\n`, "utf8");

  const installPayload = {
    packagePath: zipFilename,
    checksumSha256,
    manifestHashSha256,
    manifest: manifestFromZip,
    ...(signatureEnvelope ? { signature: signatureEnvelope } : {}),
  };
  fs.writeFileSync(payloadPath, `${JSON.stringify(installPayload, null, 2)}\n`, "utf8");

  if (signedInfo) {
    fs.writeFileSync(sigPath, `${JSON.stringify(signedInfo, null, 2)}\n`, "utf8");
  }

  return {
    pluginId: manifest.id,
    version: manifest.version,
    packagePath: zipFilename,
    archivePath: zipPath,
    zipPath,
    shaPath,
    payloadPath,
    sigPath: signedInfo ? sigPath : null,
    checksumSha256,
    manifestHashSha256,
    entryCount: roundTripMeta.size,
    installPayload,
  };
}

function cmdInit(positionals, flags) {
  const slug = positionals[0];
  if (!slug || !SLUG_RE.test(slug)) {
    fail("init requires a valid lowercase slug (letters, digits, hyphens; e.g. my-plugin)");
  }
  const pluginId = typeof flags.id === "string" && flags.id.trim() ? flags.id.trim() : `dev.09a.${slug}`;
  const pluginName = typeof flags.name === "string" && flags.name.trim() ? flags.name.trim() : `FBZ ${slug}`;
  const targetDir = typeof flags.dir === "string" && flags.dir.trim()
    ? path.resolve(flags.dir.trim())
    : path.join(PLUGINS_DIR, slug);

  if (fs.existsSync(targetDir)) {
    if (!flags.force) {
      fail(`Target directory already exists: ${targetDir} (use --force to overwrite)`);
    }
    fs.rmSync(targetDir, { recursive: true, force: true });
  }

  fs.cpSync(TEMPLATE_DIR, targetDir, { recursive: true });

  const manifestPath = path.join(targetDir, "manifest.json");
  const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
  const oldId = manifest.id;

  manifest.id = pluginId;
  manifest.name = pluginName;
  manifest.version = "0.1.0";

  if (Array.isArray(manifest.menu)) {
    manifest.menu = manifest.menu.map((item) => ({
      ...item,
      key: typeof item.key === "string" ? item.key.replace(`${oldId}.`, `${pluginId}.`) : item.key,
      path: typeof item.path === "string"
        ? item.path.replace(`/admin/plugins/${oldId}`, `/admin/plugins/${pluginId}`)
        : item.path,
      ...(item.parentKey
        ? { parentKey: item.parentKey.replace(`${oldId}.`, `${pluginId}.`) }
        : {}),
    }));
  }

  if (Array.isArray(manifest.uiBlocks)) {
    manifest.uiBlocks = manifest.uiBlocks.map((block) => {
      if (!block || typeof block.props !== "object" || block.props === null) return block;
      const nextProps = { ...block.props };
      if (typeof nextProps.menuKey === "string") {
        nextProps.menuKey = nextProps.menuKey.replace(`${oldId}.`, `${pluginId}.`);
      }
      if (typeof nextProps.actionUrl === "string") {
        nextProps.actionUrl = nextProps.actionUrl.replace(`/admin/plugins/${oldId}`, `/admin/plugins/${pluginId}`);
      }
      return { ...block, props: nextProps };
    });
  }

  const check = validateManifest(manifest);
  if (!check.valid) {
    fail(`Generated manifest failed validation:\n- ${check.errors.join("\n- ")}`);
  }

  fs.writeFileSync(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`, "utf8");

  const serverPath = path.join(targetDir, "server.mjs");
  if (fs.existsSync(serverPath)) {
    let serverSrc = fs.readFileSync(serverPath, "utf8");
    const relSdk = path.relative(targetDir, SDK_ENTRY).split(path.sep).join("/");
    const sdkImportSpec = relSdk.startsWith(".") ? relSdk : `./${relSdk}`;
    serverSrc = serverSrc.replace(
      /from\s+(["'])(?:\.\.\/)+sdk\/index\.mjs\1/,
      `from "${sdkImportSpec}"`,
    );
    serverSrc = serverSrc.replaceAll(oldId, pluginId);
    fs.writeFileSync(serverPath, serverSrc, "utf8");
  }

  console.log(JSON.stringify({ ok: true, slug, id: pluginId, name: pluginName, dir: targetDir }, null, 2));
}

function cmdValidate(positionals) {
  const target = positionals[0];
  if (!target) fail("validate requires <pluginDir|manifest.json>");
  const res = validateTarget(target);
  if (!res.valid) {
    console.error(`INVALID ${res.manifestPath}`);
    for (const err of res.errors) console.error(`  - ${err}`);
    process.exit(1);
  }
  console.log(`VALID ${res.manifestPath} (${res.manifest.id}@${res.manifest.version})`);
}

function cmdValidateAll() {
  const targets = [TEMPLATE_DIR, ...listPluginSubdirs(PLUGINS_DIR)];
  let failed = 0;
  for (const dir of targets) {
    const res = validateTarget(dir);
    if (!res.valid) {
      failed += 1;
      console.error(`INVALID ${res.manifestPath}`);
      for (const err of res.errors) console.error(`  - ${err}`);
    } else {
      console.log(`VALID ${res.manifestPath} (${res.manifest.id}@${res.manifest.version})`);
    }
  }
  if (failed > 0) process.exit(1);
  console.log(`Validated ${targets.length} plugin manifest(s).`);
}

function cmdPack(positionals, flags) {
  const pluginDir = positionals[0];
  if (!pluginDir) fail("pack requires <pluginDir>");
  const result = packPlugin(pluginDir, {
    outDir: typeof flags["out-dir"] === "string" ? flags["out-dir"] : path.join(REPO_ROOT, "dist"),
    force: Boolean(flags.force),
    signKeyEnv: typeof flags["sign-key-env"] === "string" ? flags["sign-key-env"] : undefined,
    keyId: typeof flags["key-id"] === "string" ? flags["key-id"] : undefined,
  });
  if (flags["payload-only"]) {
    console.log(JSON.stringify(result.installPayload, null, 2));
  } else {
    console.log(JSON.stringify(result, null, 2));
  }
}

function cmdPackAll(flags) {
  const pluginDirs = listPluginSubdirs(PLUGINS_DIR);
  if (pluginDirs.length === 0) {
    console.log("No plugins found under plugins/; nothing to pack.");
    return;
  }
  const results = [];
  for (const dir of pluginDirs) {
    results.push(packPlugin(dir, {
      outDir: typeof flags["out-dir"] === "string" ? flags["out-dir"] : path.join(REPO_ROOT, "dist"),
      force: Boolean(flags.force),
    }));
  }
  console.log(JSON.stringify(results, null, 2));
}

function cmdSyncChecksums(positionals) {
  const target = positionals[0];
  if (!target) fail("sync-checksums requires <pluginDir>");
  const info = readManifestFile(target);
  const manifestStat = fs.lstatSync(info.manifestPath);
  if (manifestStat.isSymbolicLink()) {
    throw new Error(`Refusing symlink for manifest.json: ${info.manifestPath}`);
  }
  const { manifest, pluginDir, manifestPath } = info;
  if (manifest.exec?.kind !== "native") {
    throw new Error(`sync-checksums requires exec.kind === "native" in ${manifestPath}`);
  }
  const binaries = manifest.exec.binaries;
  if (!binaries || typeof binaries !== "object" || Array.isArray(binaries) || Object.keys(binaries).length === 0) {
    throw new Error(`sync-checksums requires a non-empty exec.binaries object in ${manifestPath}`);
  }

  const digestCache = new Map();
  const nextSha256 = {};
  for (const [targetKey, relBinary] of Object.entries(binaries)) {
    const binPath = assertSafeRelativeFilePath(pluginDir, relBinary, `native binary (${targetKey})`);
    let digest = digestCache.get(relBinary);
    if (!digest) {
      const binBuf = readRegularFileNoSymlink(binPath, `native binary "${relBinary}" (${targetKey})`, pluginDir);
      digest = sha256Hex(binBuf).toLowerCase();
      digestCache.set(relBinary, digest);
    }
    nextSha256[targetKey] = digest;
  }

  manifest.exec.sha256 = nextSha256;
  fs.writeFileSync(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`, "utf8");

  console.log(JSON.stringify({
    ok: true,
    pluginId: manifest.id,
    version: manifest.version,
    manifestPath,
    sha256: nextSha256,
  }, null, 2));
}

function cmdSign(positionals, flags) {
  const zipPathArg = positionals[0];
  if (!zipPathArg) fail("sign requires <zipPath>");
  const zipPath = path.resolve(zipPathArg);
  if (!fs.existsSync(zipPath)) fail(`ZIP file not found: ${zipPath}`);

  const { privateKeyHex, keyId: fileKeyId } = readSigningKey({
    keyEnv: typeof flags["key-env"] === "string" ? flags["key-env"] : "FBZ_PLUGIN_SIGNING_PRIVATE_KEY_HEX",
    keyFile: typeof flags["key-file"] === "string" ? flags["key-file"] : undefined,
  });
  const keyId = typeof flags["key-id"] === "string" && flags["key-id"].trim()
    ? flags["key-id"].trim()
    : (fileKeyId || undefined);

  const zipBuffer = fs.readFileSync(zipPath);
  const entries = readZipEntries(zipBuffer);
  if (!entries.has("manifest.json")) {
    fail("ZIP archive is missing manifest.json at root");
  }
  const manifestRaw = entries.get("manifest.json");
  const manifest = JSON.parse(manifestRaw.toString("utf8"));
  const archiveSha256 = sha256Hex(zipBuffer);
  const manifestHashSha256 = sha256Hex(manifestRaw);

  const signed = signPackage({
    pluginId: manifest.id,
    version: manifest.version,
    archiveSha256,
    manifestSha256: manifestHashSha256,
    privateKeyHex,
    keyId,
  });

  const outPath = typeof flags.out === "string" && flags.out.trim()
    ? path.resolve(flags.out.trim())
    : path.join(path.dirname(zipPath), `${path.basename(zipPath, ".zip")}.sig.json`);

  const record = {
    pluginId: manifest.id,
    version: manifest.version,
    archive: path.basename(zipPath),
    archiveSha256,
    manifestHashSha256,
    keyId: signed.keyId,
    publicKeyHex: signed.publicKeyHex,
    signature: signed.envelope,
  };
  fs.writeFileSync(outPath, `${JSON.stringify(record, null, 2)}\n`, "utf8");
  console.log(JSON.stringify({ ...record, savedTo: outPath }, null, 2));
}

function cmdVerify(positionals, flags) {
  const zipPathArg = positionals[0];
  if (!zipPathArg) fail("verify requires <zipPath>");
  const sigInput = flags.signature;
  const publicKeyHex = flags["public-key"];
  if (typeof sigInput !== "string" || !sigInput.trim()) {
    fail("verify requires --signature <envelope|sig.json>");
  }
  if (typeof publicKeyHex !== "string" || !publicKeyHex.trim()) {
    fail("verify requires --public-key <64hex>");
  }

  const zipPath = path.resolve(zipPathArg);
  if (!fs.existsSync(zipPath)) fail(`ZIP file not found: ${zipPath}`);

  let signatureEnvelope = sigInput.trim();
  let expectedArchiveSha256 = null;
  if (!signatureEnvelope.startsWith("ed25519:") && fs.existsSync(path.resolve(signatureEnvelope))) {
    const parsed = JSON.parse(fs.readFileSync(path.resolve(signatureEnvelope), "utf8"));
    signatureEnvelope = parsed.signature || parsed.envelope || "";
    expectedArchiveSha256 = parsed.archiveSha256 || parsed.checksumSha256 || null;
  }

  const zipBuffer = fs.readFileSync(zipPath);
  const archiveSha256 = sha256Hex(zipBuffer);
  if (expectedArchiveSha256 && expectedArchiveSha256.toLowerCase() !== archiveSha256.toLowerCase()) {
    console.error(JSON.stringify({
      valid: false,
      reason: "archive SHA-256 mismatch",
      expectedArchiveSha256,
      actualArchiveSha256: archiveSha256,
    }, null, 2));
    process.exit(1);
  }

  const entries = readZipEntries(zipBuffer);
  if (!entries.has("manifest.json")) {
    fail("ZIP archive is missing manifest.json at root");
  }
  const manifestRaw = entries.get("manifest.json");
  const manifest = JSON.parse(manifestRaw.toString("utf8"));
  const manifestHashSha256 = sha256Hex(manifestRaw);

  const verification = verifyPackageSignature({
    pluginId: manifest.id,
    version: manifest.version,
    archiveSha256,
    manifestSha256: manifestHashSha256,
    signatureEnvelope,
    publicKeyHex: publicKeyHex.trim(),
  });

  console.log(JSON.stringify({
    ...verification,
    pluginId: manifest.id,
    version: manifest.version,
    archiveSha256,
    manifestHashSha256,
  }, null, 2));

  if (!verification.valid) {
    process.exit(1);
  }
}

function cmdKeygen(flags) {
  const pair = generateKeypair();
  // Sanity-check key derivation consistency.
  const derived = derivePublicKey(pair.privateKeyHex);
  if (derived.publicKeyHex !== pair.publicKeyHex) {
    throw new Error("Generated Ed25519 keypair failed round-trip check");
  }
  if (typeof flags.out === "string" && flags.out.trim()) {
    const outPath = path.resolve(flags.out.trim());
    fs.mkdirSync(path.dirname(outPath), { recursive: true });
    fs.writeFileSync(outPath, `${JSON.stringify(pair, null, 2)}\n`, { mode: 0o600 });
    fs.chmodSync(outPath, 0o600);
    console.log(JSON.stringify({
      publicKeyHex: pair.publicKeyHex,
      keyId: pair.keyId,
      savedTo: outPath,
    }, null, 2));
    return;
  }
  console.log(JSON.stringify(pair, null, 2));
}

function main() {
  const [command, ...rest] = process.argv.slice(2);
  if (!command || command === "help" || command === "--help" || command === "-h") {
    printHelp();
    process.exit(0);
  }
  const { positionals, flags } = parseCliArgs(rest);
  if (flags.help) {
    printHelp();
    process.exit(0);
  }

  switch (command) {
    case "init":
      cmdInit(positionals, flags);
      break;
    case "validate":
      cmdValidate(positionals);
      break;
    case "validate-all":
      cmdValidateAll();
      break;
    case "pack":
      cmdPack(positionals, flags);
      break;
    case "pack-all":
      cmdPackAll(flags);
      break;
    case "sync-checksums":
      cmdSyncChecksums(positionals);
      break;
    case "sign":
      cmdSign(positionals, flags);
      break;
    case "verify":
      cmdVerify(positionals, flags);
      break;
    case "keygen":
      cmdKeygen(flags);
      break;
    default:
      fail(`Unknown command: ${command}`);
  }
}

try {
  main();
} catch (err) {
  fail(err instanceof Error ? err.message : String(err));
}
