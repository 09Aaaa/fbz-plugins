import crypto from "node:crypto";

const ED25519_PKCS8_PREFIX = Buffer.from("302e020100300506032b657004220420", "hex");
const ED25519_SPKI_PREFIX = Buffer.from("302a300506032b6570032100", "hex");
const HEX64_RE = /^[0-9a-f]{64}$/i;
const HEX128_RE = /^[0-9a-f]{128}$/i;

export function sha256Hex(data) {
  return crypto.createHash("sha256").update(data).digest("hex");
}

function keyIdFromPublicHex(publicKeyHex) {
  return `pub-${sha256Hex(publicKeyHex.toLowerCase()).slice(0, 12)}`;
}

function createPrivateKeyFromSeedHex(privateKeyHex) {
  if (typeof privateKeyHex !== "string" || !HEX64_RE.test(privateKeyHex.trim())) {
    throw new Error("privateKeyHex must be a 64-character hex Ed25519 seed");
  }
  const seed = Buffer.from(privateKeyHex.trim(), "hex");
  const der = Buffer.concat([ED25519_PKCS8_PREFIX, seed]);
  return crypto.createPrivateKey({ key: der, format: "der", type: "pkcs8" });
}

function createPublicKeyFromRawHex(publicKeyHex) {
  if (typeof publicKeyHex !== "string" || !HEX64_RE.test(publicKeyHex.trim())) {
    throw new Error("publicKeyHex must be a 64-character hex Ed25519 public key");
  }
  const raw = Buffer.from(publicKeyHex.trim(), "hex");
  const der = Buffer.concat([ED25519_SPKI_PREFIX, raw]);
  return crypto.createPublicKey({ key: der, format: "der", type: "spki" });
}

export function generateKeypair() {
  const { publicKey, privateKey } = crypto.generateKeyPairSync("ed25519");
  const pkcs8 = privateKey.export({ format: "der", type: "pkcs8" });
  const spki = publicKey.export({ format: "der", type: "spki" });
  const privateKeyHex = pkcs8.subarray(ED25519_PKCS8_PREFIX.length).toString("hex");
  const publicKeyHex = spki.subarray(ED25519_SPKI_PREFIX.length).toString("hex");
  const keyId = keyIdFromPublicHex(publicKeyHex);
  return { privateKeyHex, publicKeyHex, keyId };
}

export function derivePublicKey(privateKeyHex) {
  const privateKey = createPrivateKeyFromSeedHex(privateKeyHex);
  const publicKey = crypto.createPublicKey(privateKey);
  const spki = publicKey.export({ format: "der", type: "spki" });
  const publicKeyHex = spki.subarray(ED25519_SPKI_PREFIX.length).toString("hex");
  const keyId = keyIdFromPublicHex(publicKeyHex);
  return { publicKeyHex, keyId };
}

export function buildPackageSigningMessage({ pluginId, version, archiveSha256, manifestSha256 }) {
  return [
    "fbz-plugin-package-v1",
    String(pluginId).trim(),
    String(version).trim(),
    String(archiveSha256).trim().toLowerCase(),
    String(manifestSha256).trim().toLowerCase(),
  ].join("\n");
}

export function signPackage({ pluginId, version, archiveSha256, manifestSha256, privateKeyHex, keyId }) {
  if (!pluginId || !version || !HEX64_RE.test(String(archiveSha256 || "")) || !HEX64_RE.test(String(manifestSha256 || ""))) {
    throw new Error("signPackage requires pluginId, version, archiveSha256, and manifestSha256");
  }
  const privateKey = createPrivateKeyFromSeedHex(privateKeyHex);
  const derived = derivePublicKey(privateKeyHex);
  const resolvedKeyId = keyId && String(keyId).trim() ? String(keyId).trim() : derived.keyId;
  const message = buildPackageSigningMessage({ pluginId, version, archiveSha256, manifestSha256 });
  const sigHex = crypto.sign(null, Buffer.from(message, "utf8"), privateKey).toString("hex");
  return {
    envelope: `ed25519:${resolvedKeyId}:${sigHex}`,
    keyId: resolvedKeyId,
    publicKeyHex: derived.publicKeyHex,
    message,
  };
}

export function verifyPackageSignature({
  pluginId,
  version,
  archiveSha256,
  manifestSha256,
  signatureEnvelope,
  publicKeyHex,
}) {
  if (typeof signatureEnvelope !== "string" || !signatureEnvelope.trim()) {
    return { valid: false, keyId: null, reason: "missing signature envelope" };
  }
  const parts = signatureEnvelope.trim().split(":");
  if (parts.length !== 3 || parts[0] !== "ed25519") {
    return { valid: false, keyId: null, reason: "invalid signature envelope format" };
  }
  const [, keyId, sigHex] = parts;
  if (!keyId || !HEX128_RE.test(sigHex)) {
    return { valid: false, keyId: keyId || null, reason: "invalid signature keyId or hex length" };
  }
  let publicKey;
  try {
    publicKey = createPublicKeyFromRawHex(publicKeyHex);
  } catch (err) {
    return { valid: false, keyId, reason: err instanceof Error ? err.message : "invalid public key" };
  }
  const message = buildPackageSigningMessage({ pluginId, version, archiveSha256, manifestSha256 });
  const valid = crypto.verify(null, Buffer.from(message, "utf8"), publicKey, Buffer.from(sigHex, "hex"));
  return valid
    ? { valid: true, keyId }
    : { valid: false, keyId, reason: "signature verification failed" };
}
