import crypto from "node:crypto";
import http from "node:http";

const DEFAULT_HOST = "127.0.0.1";
const DEFAULT_PORT = 19180;
const DEFAULT_PATH = "/hook";
const DEFAULT_MAX_BODY_BYTES = 2 * 1024 * 1024;
const DEFAULT_MAX_SKEW_SECONDS = 300;
const IPV4_LOOPBACK_RE = /^127(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3}$/;

/**
 * Case-insensitive HTTP header lookup.
 * @param {Record<string, string | string[] | undefined>} headers
 * @param {string} name
 * @returns {string}
 */
function singleHeaderInfo(headers, name) {
  if (!headers || typeof headers !== "object") {
    return { value: "", present: false, valid: true };
  }
  const target = name.toLowerCase();
  for (const [key, raw] of Object.entries(headers)) {
    if (key.toLowerCase() === target && raw !== undefined) {
      if (typeof raw === "string") {
        const trimmed = raw.trim();
        return { value: trimmed, present: true, valid: trimmed.length > 0 };
      }
      if (Array.isArray(raw)) {
        if (raw.length !== 1 || typeof raw[0] !== "string") {
          return { value: "", present: true, valid: false };
        }
        const trimmed = raw[0].trim();
        return { value: trimmed, present: true, valid: trimmed.length > 0 };
      }
      return { value: "", present: true, valid: false };
    }
  }
  return { value: "", present: false, valid: true };
}

/**
 * Reads an HTTP request header using req.headersDistinct (or req.rawHeaders) first
 * so duplicate custom headers are detected before Node's req.headers comma-joining,
 * while preserving valid single header values that legitimately contain commas.
 */
function readRequestHeaderInfo(req, name, { allowEmpty = false } = {}) {
  const target = name.toLowerCase();
  if (req && req.headersDistinct && typeof req.headersDistinct === "object") {
    for (const [key, vals] of Object.entries(req.headersDistinct)) {
      if (key.toLowerCase() === target && Array.isArray(vals)) {
        if (vals.length === 0) return { value: "", present: false, valid: true };
        if (vals.length > 1) return { value: "", present: true, valid: false };
        const trimmed = String(vals[0] ?? "").trim();
        return { value: trimmed, present: true, valid: allowEmpty || trimmed.length > 0 };
      }
    }
    return { value: "", present: false, valid: true };
  }
  if (req && Array.isArray(req.rawHeaders)) {
    const found = [];
    for (let i = 0; i + 1 < req.rawHeaders.length; i += 2) {
      if (String(req.rawHeaders[i]).toLowerCase() === target) {
        found.push(String(req.rawHeaders[i + 1]));
      }
    }
    if (found.length === 0) return { value: "", present: false, valid: true };
    if (found.length > 1) return { value: "", present: true, valid: false };
    const trimmed = found[0].trim();
    return { value: trimmed, present: true, valid: allowEmpty || trimmed.length > 0 };
  }
  const info = singleHeaderInfo(req?.headers, name);
  if (allowEmpty && info.present && info.value === "") {
    return { value: "", present: true, valid: true };
  }
  return info;
}

function getHeader(headers, name) {
  return singleHeaderInfo(headers, name).value;
}

function toBuffer(rawBody) {
  if (Buffer.isBuffer(rawBody)) return rawBody;
  if (rawBody instanceof Uint8Array) return Buffer.from(rawBody.buffer, rawBody.byteOffset, rawBody.byteLength);
  if (typeof rawBody === "string") return Buffer.from(rawBody, "utf8");
  return Buffer.alloc(0);
}

function sha256Hex(data) {
  return crypto.createHash("sha256").update(data).digest("hex");
}

function hmacSha256Hex(secret, data) {
  return crypto.createHmac("sha256", secret).update(data).digest("hex");
}

function safeEqualStrings(a, b) {
  if (typeof a !== "string" || typeof b !== "string") return false;
  const bufA = Buffer.from(a, "utf8");
  const bufB = Buffer.from(b, "utf8");
  if (bufA.length !== bufB.length) return false;
  return crypto.timingSafeEqual(bufA, bufB);
}

function safeEqualSecret(expected, provided) {
  if (typeof expected !== "string" || typeof provided !== "string") return false;
  const hashA = crypto.createHash("sha256").update(expected, "utf8").digest();
  const hashB = crypto.createHash("sha256").update(provided, "utf8").digest();
  return crypto.timingSafeEqual(hashA, hashB);
}

function parseBindAddress(bindValue) {
  const raw = String(bindValue || "").trim();
  if (!raw) return null;

  if (raw.startsWith("[")) {
    const endBracket = raw.indexOf("]");
    if (endBracket === -1) {
      throw new Error(`Invalid FBZ_PLUGIN_BIND value (unclosed IPv6 bracket): ${raw}`);
    }
    const host = raw.slice(1, endBracket);
    const rest = raw.slice(endBracket + 1);
    if (!rest.startsWith(":")) {
      throw new Error(`Invalid FBZ_PLUGIN_BIND value (missing port): ${raw}`);
    }
    const portStr = rest.slice(1);
    const port = Number(portStr);
    if (!/^\d+$/.test(portStr) || !Number.isInteger(port) || port < 0 || port > 65535) {
      throw new Error(`Invalid FBZ_PLUGIN_BIND port: ${raw}`);
    }
    return { host, port };
  }

  const lastColon = raw.lastIndexOf(":");
  if (lastColon === -1) {
    throw new Error(`Invalid FBZ_PLUGIN_BIND value (expected host:port): ${raw}`);
  }
  const host = raw.slice(0, lastColon).trim();
  const portStr = raw.slice(lastColon + 1).trim();
  const port = Number(portStr);
  if (!host || !/^\d+$/.test(portStr) || !Number.isInteger(port) || port < 0 || port > 65535) {
    throw new Error(`Invalid FBZ_PLUGIN_BIND value: ${raw}`);
  }
  return { host, port };
}

function isLoopbackHost(host) {
  if (typeof host !== "string") return false;
  const normalized = host.trim().toLowerCase().replace(/^\[|\]$/g, "");
  return normalized === "127.0.0.1" || normalized === "::1" || normalized === "localhost" || IPV4_LOOPBACK_RE.test(normalized);
}

function isPlainObject(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function sendJson(res, statusCode, payload, extraHeaders = {}) {
  const body = Buffer.from(JSON.stringify(payload), "utf8");
  res.writeHead(statusCode, {
    "Content-Type": "application/json; charset=utf-8",
    "Content-Length": String(body.length),
    ...extraHeaders,
  });
  res.end(body);
}

function readRequestBody(req, maxBodyBytes) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let total = 0;
    let settled = false;

    const onData = (chunk) => {
      if (settled) return;
      total += chunk.length;
      if (total > maxBodyBytes) {
        settled = true;
        req.removeListener("data", onData);
        req.removeListener("end", onEnd);
        req.removeListener("error", onError);
        const err = new Error("Payload too large");
        err.code = "PAYLOAD_TOO_LARGE";
        // Drain remaining bytes so clients receive the 413 response cleanly.
        req.resume();
        reject(err);
        return;
      }
      chunks.push(chunk);
    };

    const onEnd = () => {
      if (settled) return;
      settled = true;
      resolve(Buffer.concat(chunks));
    };

    const onError = (err) => {
      if (settled) return;
      settled = true;
      reject(err);
    };

    req.on("data", onData);
    req.on("end", onEnd);
    req.on("error", onError);
  });
}

function verifySha256SignatureHeader(secret, payloadBuffer, signatureHeader, { allowRawHex = false } = {}) {
  if (typeof secret !== "string" || secret.length === 0) return false;
  if (typeof signatureHeader !== "string" || signatureHeader.length === 0) return false;
  const trimmed = signatureHeader.trim();
  const prefix = "sha256=";
  let providedHex = trimmed;
  if (trimmed.toLowerCase().startsWith(prefix)) {
    providedHex = trimmed.slice(prefix.length);
  } else if (!allowRawHex) {
    return false;
  }
  if (!/^[0-9a-f]{64}$/i.test(providedHex)) return false;
  const expectedHex = hmacSha256Hex(secret, payloadBuffer);
  return safeEqualStrings(expectedHex, providedHex.toLowerCase());
}

/**
 * Verifies FBZ v1 HMAC dispatch signatures (supports both sha256=<64hex> and raw <64hex>).
 */
export function verifyDispatchSignature(secret, rawBodyBuffer, headers, maxSkewSeconds = DEFAULT_MAX_SKEW_SECONDS) {
  if (typeof secret !== "string" || secret.length === 0) return false;
  if (!Number.isFinite(maxSkewSeconds) || maxSkewSeconds < 0) return false;

  const version = getHeader(headers, "x-fbz-plugin-signature-version");
  if (version !== "v1") return false;

  const tsStr = getHeader(headers, "x-fbz-plugin-signature-timestamp");
  if (!/^-?\d+$/.test(tsStr)) return false;
  const ts = Number(tsStr);
  if (!Number.isSafeInteger(ts)) return false;
  const nowSeconds = Math.floor(Date.now() / 1000);
  if (Math.abs(nowSeconds - ts) > maxSkewSeconds) return false;

  const bodyBuf = toBuffer(rawBodyBuffer);
  const bodySha256 = sha256Hex(bodyBuf);
  const providedBodySha256 = getHeader(headers, "x-fbz-plugin-body-sha256");
  if (!/^[0-9a-f]{64}$/i.test(providedBodySha256)) return false;
  if (!safeEqualStrings(bodySha256, providedBodySha256.toLowerCase())) return false;

  const pluginId = getHeader(headers, "x-fbz-plugin-id");
  const idempotencyKey = getHeader(headers, "x-fbz-plugin-idempotency-key");
  const canonical = ["v1", tsStr, pluginId, idempotencyKey, bodySha256].join("\n");
  const signatureHeader = getHeader(headers, "x-fbz-plugin-signature");
  return verifySha256SignatureHeader(secret, Buffer.from(canonical, "utf8"), signatureHeader, { allowRawHex: true });
}

/**
 * Verifies inbound webhooks signed with X-FBZ-Signature or X-Hub-Signature-256.
 */
export function verifyInboundWebhook(secret, rawBodyBuffer, headers) {
  if (typeof secret !== "string" || secret.length === 0) return false;
  const bodyBuf = toBuffer(rawBodyBuffer);
  const sigHeader = getHeader(headers, "x-fbz-signature") || getHeader(headers, "x-hub-signature-256");
  return verifySha256SignatureHeader(secret, bodyBuf, sigHeader);
}

/**
 * Verifies outbound webhook signatures: prefers X-FBZ-Signature-V2 and falls back
 * to X-FBZ-Signature (v1) only when V2 header is absent.
 */
export function verifyOutboundWebhookSignature(secret, rawBodyBuffer, headers, maxSkewSeconds = DEFAULT_MAX_SKEW_SECONDS) {
  if (typeof secret !== "string" || secret.length === 0) return false;
  if (!Number.isFinite(maxSkewSeconds) || maxSkewSeconds < 0) return false;

  const bodyBuf = toBuffer(rawBodyBuffer);
  const v2Header = getHeader(headers, "x-fbz-signature-v2");
  if (v2Header) {
    const parts = v2Header.split(",").map((part) => part.trim()).filter(Boolean);
    let tsStr = "";
    let v1Hex = "";
    for (const part of parts) {
      const eqIdx = part.indexOf("=");
      if (eqIdx === -1) return false;
      const key = part.slice(0, eqIdx).trim();
      const val = part.slice(eqIdx + 1).trim();
      if (key === "t") tsStr = val;
      else if (key === "v1") v1Hex = val;
    }
    if (!/^-?\d+$/.test(tsStr)) return false;
    const ts = Number(tsStr);
    if (!Number.isSafeInteger(ts)) return false;
    const nowSeconds = Math.floor(Date.now() / 1000);
    if (Math.abs(nowSeconds - ts) > maxSkewSeconds) return false;
    if (!/^[0-9a-f]{64}$/i.test(v1Hex)) return false;

    const signedPayload = Buffer.concat([Buffer.from(`${tsStr}.`, "utf8"), bodyBuf]);
    const expectedHex = hmacSha256Hex(secret, signedPayload);
    return safeEqualStrings(expectedHex, v1Hex.toLowerCase());
  }

  const v1Header = getHeader(headers, "x-fbz-signature");
  return verifySha256SignatureHeader(secret, bodyBuf, v1Header);
}

/**
 * Calls the FBZ host JSON API using ctx.hostBaseUrl and ctx.hostToken.
 */
export async function hostJson(ctx, path, init = {}) {
  if (!ctx || typeof ctx !== "object") {
    throw new Error("hostJson requires a valid plugin context");
  }
  const baseUrl = typeof ctx.hostBaseUrl === "string" ? ctx.hostBaseUrl.trim() : "";
  const hostToken = typeof ctx.hostToken === "string" ? ctx.hostToken.trim() : "";
  if (!baseUrl) {
    throw new Error("hostJson requires ctx.hostBaseUrl");
  }
  if (!hostToken) {
    throw new Error("hostJson requires ctx.hostToken");
  }
  if (typeof path !== "string" || !path.startsWith("/") || path.startsWith("//")) {
    throw new Error(`hostJson path must be a relative path starting with '/': ${path}`);
  }

  const normalizedBase = baseUrl.replace(/\/+$/, "");
  const url = `${normalizedBase}${path}`;
  const headers = new Headers(init.headers || {});
  headers.set("X-FBZ-Plugin-Token", hostToken);

  let body = init.body;
  if (body !== undefined && body !== null && typeof body === "object" && !(body instanceof Uint8Array) && !(body instanceof ArrayBuffer)) {
    body = JSON.stringify(body);
    if (!headers.has("Content-Type")) {
      headers.set("Content-Type", "application/json");
    }
  } else if (body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  const response = await fetch(url, {
    ...init,
    headers,
    body,
  });

  const text = await response.text();
  if (!response.ok) {
    throw new Error(`FBZ host API ${init.method || "GET"} ${path} failed (${response.status}): ${text}`);
  }
  if (!text) return null;
  try {
    return JSON.parse(text);
  } catch {
    throw new Error(`FBZ host API ${init.method || "GET"} ${path} returned invalid JSON`);
  }
}

/**
 * Loads plugin configuration by merging defaults with ctx.config (when populated)
 * or fetching /api/plugin/config from the host.
 */
export async function loadPluginConfig(ctx, defaults = {}) {
  const baseDefaults = isPlainObject(defaults) ? { ...defaults } : {};
  if (ctx && isPlainObject(ctx.config) && Object.keys(ctx.config).length > 0) {
    return { ...baseDefaults, ...ctx.config };
  }
  if (ctx && ctx.hostBaseUrl && ctx.hostToken) {
    const result = await hostJson(ctx, "/api/plugin/config");
    const values = isPlainObject(result) && isPlainObject(result.values)
      ? result.values
      : (isPlainObject(result) ? result : {});
    return { ...baseDefaults, ...values };
  }
  return baseDefaults;
}

/**
 * Declarative, ReDoS-free hook filter builders.
 */
export const filter = Object.freeze({
  all: (...clauses) => ({ all: clauses }),
  any: (...clauses) => ({ any: clauses }),
  not: (clause) => ({ not: clause }),
  eq: (field, value) => ({ field, op: "eq", value }),
  neq: (field, value) => ({ field, op: "neq", value }),
  in: (field, values) => ({ field, op: "in", value: values }),
  notIn: (field, values) => ({ field, op: "not_in", value: values }),
  contains: (field, value) => ({ field, op: "contains", value }),
  startsWith: (field, value) => ({ field, op: "starts_with", value }),
  endsWith: (field, value) => ({ field, op: "ends_with", value }),
  gt: (field, value) => ({ field, op: "gt", value }),
  gte: (field, value) => ({ field, op: "gte", value }),
  lt: (field, value) => ({ field, op: "lt", value }),
  lte: (field, value) => ({ field, op: "lte", value }),
  exists: (field, value = true) => ({ field, op: "exists", value }),
});

/**
 * Builders for the 8 official FBZ plugin UI block types plus menu binding helper.
 */
export const uiBlocks = Object.freeze({
  alert: (id, title, tone, message, extra = {}) => ({
    id,
    type: "alert",
    title,
    props: { tone, message, ...extra },
  }),
  metrics: (id, title, items, description) => ({
    id,
    type: "metrics",
    title,
    ...(description === undefined ? {} : { description }),
    props: { items },
  }),
  table: (id, title, columns, rows, description) => ({
    id,
    type: "table",
    title,
    ...(description === undefined ? {} : { description }),
    props: { columns, rows },
  }),
  qr: (id, title, content, hint) => ({
    id,
    type: "qr",
    title,
    props: hint === undefined ? { content } : { content, hint },
  }),
  actionButton: (id, title, label, actionUrl) => ({
    id,
    type: "action_button",
    title,
    props: { label, actionUrl },
  }),
  form: (id, title, options = {}) => {
    const props = {};
    if (options.menuKey !== undefined) props.menuKey = options.menuKey;
    if (options.globalOnly !== undefined) props.globalOnly = options.globalOnly;
    return {
      id,
      type: "form",
      title,
      props,
    };
  },
  requestQueue: (id, title, menuKey, actionLabel, seasonSubscription = false) => ({
    id,
    type: "request_queue",
    title,
    props: {
      menuKey,
      actionLabel,
      seasonSubscription,
    },
  }),
  resourceSource: (id, title, pluginId, { menuKey, description } = {}) => {
    const props = { pluginId };
    if (menuKey !== undefined) props.menuKey = menuKey;
    return {
      id,
      type: "resource_source",
      title,
      ...(description === undefined ? {} : { description }),
      props,
    };
  },
  forMenu: (menuKey, block) => ({
    ...block,
    props: {
      ...(isPlainObject(block?.props) ? block.props : {}),
      menuKey,
    },
  }),
});

function normalizePluginServerBooleans(options) {
  if (options === null || typeof options !== "object" || Array.isArray(options)) {
    throw new TypeError("createPluginServer options must be a plain object");
  }
  if (options.requireSignature !== undefined && typeof options.requireSignature !== "boolean") {
    throw new TypeError("createPluginServer option 'requireSignature' must be a boolean");
  }
  if (options.allowUnauthenticated !== undefined && typeof options.allowUnauthenticated !== "boolean") {
    throw new TypeError("createPluginServer option 'allowUnauthenticated' must be a boolean");
  }
  if (options.allowNonLoopback !== undefined && typeof options.allowNonLoopback !== "boolean") {
    throw new TypeError("createPluginServer option 'allowNonLoopback' must be a boolean");
  }
  return {
    requireSignature: options.requireSignature ?? false,
    allowUnauthenticated: options.allowUnauthenticated ?? false,
    allowNonLoopback: options.allowNonLoopback ?? false,
  };
}

/**
 * Creates a zero-dependency HTTP server for FBZ plugins.
 */
export function createPluginServer(options = {}) {
  const {
    requireSignature,
    allowUnauthenticated,
    allowNonLoopback,
  } = normalizePluginServerBooleans(options);
  const {
    host,
    port,
    path = DEFAULT_PATH,
    secret,
    signatureSecret,
    maxBodyBytes = DEFAULT_MAX_BODY_BYTES,
    handlers = {},
    handleDispatch,
  } = options;
  const fromEnvBind = parseBindAddress(process.env.FBZ_PLUGIN_BIND);
  const resolvedHost = fromEnvBind
    ? fromEnvBind.host
    : (host || process.env.HOST || DEFAULT_HOST);
  const resolvedPort = fromEnvBind
    ? fromEnvBind.port
    : (port ?? Number(process.env.PORT || DEFAULT_PORT));

  if (!Number.isInteger(resolvedPort) || resolvedPort < 0 || resolvedPort > 65535) {
    throw new Error(`Invalid plugin server port: ${resolvedPort}`);
  }

  if (!allowNonLoopback && !isLoopbackHost(resolvedHost)) {
    throw new Error(
      `Refusing to bind non-loopback host "${resolvedHost}" without allowNonLoopback: true`,
    );
  }

  const hookPath = typeof path === "string" && path.startsWith("/") ? path : `/${path || "hook"}`;
  const resolvedSecret = String(secret ?? process.env.FBZ_PLUGIN_SECRET ?? "").trim();
  const explicitSigSecret = String(signatureSecret ?? process.env.PLUGIN_SECRET_KEY ?? "").trim();
  const resolvedSignatureSecret = explicitSigSecret || resolvedSecret;

  const server = http.createServer(async (req, res) => {
    try {
      const reqUrl = new URL(req.url || "/", "http://127.0.0.1");
      const pathname = reqUrl.pathname;
      const method = (req.method || "GET").toUpperCase();

      if (pathname === "/health") {
        if (method !== "GET") {
          sendJson(res, 405, { ok: false, error: "method_not_allowed" }, { Allow: "GET" });
          return;
        }
        sendJson(res, 200, { ok: true });
        return;
      }

      if (pathname !== hookPath) {
        sendJson(res, 404, { ok: false, error: "not_found" });
        return;
      }

      if (method !== "POST") {
        sendJson(res, 405, { ok: false, error: "method_not_allowed" }, { Allow: "POST" });
        return;
      }

      let rawBody;
      try {
        rawBody = await readRequestBody(req, maxBodyBytes);
      } catch (err) {
        if (err && err.code === "PAYLOAD_TOO_LARGE") {
          sendJson(res, 413, { ok: false, error: "payload_too_large" });
          return;
        }
        throw err;
      }

      const sigInfo = readRequestHeaderInfo(req, "x-fbz-plugin-signature");
      const verInfo = readRequestHeaderInfo(req, "x-fbz-plugin-signature-version");
      const tsInfo = readRequestHeaderInfo(req, "x-fbz-plugin-signature-timestamp");
      const bodyShaInfo = readRequestHeaderInfo(req, "x-fbz-plugin-body-sha256");
      const secretInfo = readRequestHeaderInfo(req, "x-fbz-plugin-secret");
      const pluginIdInfo = readRequestHeaderInfo(req, "x-fbz-plugin-id");
      const idemInfo = readRequestHeaderInfo(req, "x-fbz-plugin-idempotency-key", { allowEmpty: true });

      const hasSigHeader = sigInfo.present || verInfo.present || tsInfo.present || bodyShaInfo.present;
      const sigHeadersWellFormed =
        sigInfo.valid &&
        verInfo.valid &&
        tsInfo.valid &&
        bodyShaInfo.valid &&
        (!pluginIdInfo.present || pluginIdInfo.valid) &&
        idemInfo.valid;
      const hasSecretHeader = secretInfo.present;
      const allowNoAuth = allowUnauthenticated === true && !requireSignature;

      if (!resolvedSecret && !resolvedSignatureSecret) {
        if (!allowNoAuth || hasSigHeader || hasSecretHeader) {
          sendJson(res, 401, {
            ok: false,
            error: requireSignature || hasSigHeader ? "invalid_signature" : "unauthorized",
          });
          return;
        }
      } else {
        // Whenever X-FBZ-Plugin-Secret is present, validate it unconditionally
        // (even alongside valid HMAC or when only signatureSecret is configured).
        if (hasSecretHeader) {
          if (!resolvedSecret || !secretInfo.valid || !safeEqualSecret(resolvedSecret, secretInfo.value)) {
            sendJson(res, 401, { ok: false, error: "unauthorized" });
            return;
          }
        }
        if (hasSigHeader) {
          if (!sigHeadersWellFormed) {
            sendJson(res, 401, { ok: false, error: "invalid_signature" });
            return;
          }
          let validSig = resolvedSignatureSecret
            ? verifyDispatchSignature(resolvedSignatureSecret, rawBody, req.headers)
            : false;
          if (!validSig && resolvedSecret && resolvedSecret !== resolvedSignatureSecret) {
            validSig = verifyDispatchSignature(resolvedSecret, rawBody, req.headers);
          }
          if (!validSig) {
            sendJson(res, 401, { ok: false, error: "invalid_signature" });
            return;
          }
        } else {
          if (requireSignature || !resolvedSecret) {
            sendJson(res, 401, { ok: false, error: "invalid_signature" });
            return;
          }
          if (!hasSecretHeader) {
            sendJson(res, 401, { ok: false, error: "unauthorized" });
            return;
          }
        }
      }

      let envelope;
      try {
        envelope = JSON.parse(rawBody.toString("utf8"));
      } catch {
        sendJson(res, 400, { ok: false, error: "invalid_json" });
        return;
      }

      if (!isPlainObject(envelope)) {
        sendJson(res, 400, { ok: false, error: "invalid_json" });
        return;
      }

      const topEvent = typeof envelope.event === "string" ? envelope.event : "";
      const topHookEvent = typeof envelope.hookEvent === "string" ? envelope.hookEvent : "";
      if (topEvent && topHookEvent && topEvent !== topHookEvent) {
        sendJson(res, 400, { ok: false, error: "conflicting_event" });
        return;
      }

      const request = isPlainObject(envelope.request)
        ? envelope.request
        : (isPlainObject(envelope.source?.payload)
          ? envelope.source.payload
          : (isPlainObject(envelope.payload) ? envelope.payload : {}));

      const ctx = {
        pluginId: envelope.pluginId || getHeader(req.headers, "x-fbz-plugin-id") || "",
        packageId: envelope.packageId || null,
        hookId: envelope.hookId ?? null,
        hookEvent: topHookEvent || topEvent || "",
        handler: envelope.handler || "",
        invocation: envelope.invocation || getHeader(req.headers, "x-fbz-plugin-invocation") || "async",
        idempotencyKey: envelope.idempotencyKey || getHeader(req.headers, "x-fbz-plugin-idempotency-key") || "",
        hostBaseUrl: envelope.hostBaseUrl || getHeader(req.headers, "x-fbz-host-base-url") || process.env.FBZ_HOST_BASE_URL || "",
        hostToken: getHeader(req.headers, "x-fbz-plugin-token") || envelope.hostToken || "",
        config: isPlainObject(envelope.config) ? envelope.config : {},
        request,
        rawEnvelope: envelope,
        dryRun: Boolean(envelope.dryRun) || Boolean(request?.dryRun) || Boolean(request?.payload?.dryRun),
        readOnly: Boolean(envelope.readOnly) || Boolean(request?.readOnly) || Boolean(request?.payload?.readOnly),
      };

      let result;
      if (ctx.handler && Object.prototype.hasOwnProperty.call(handlers, ctx.handler) && typeof handlers[ctx.handler] === "function") {
        result = await handlers[ctx.handler](ctx);
      } else if (typeof handleDispatch === "function") {
        result = await handleDispatch(envelope, ctx);
      } else {
        sendJson(res, 404, { ok: false, error: "handler_not_found", handler: ctx.handler });
        return;
      }

      sendJson(res, 200, result === undefined ? { ok: true } : result);
    } catch (err) {
      if (!res.headersSent) {
        sendJson(res, 500, {
          ok: false,
          error: "internal_error",
          message: err instanceof Error ? err.message : String(err),
        });
      }
    }
  });

  function listen() {
    return new Promise((resolve, reject) => {
      const onError = (err) => {
        server.removeListener("listening", onListening);
        reject(err);
      };
      const onListening = () => {
        server.removeListener("error", onError);
        resolve(server.address());
      };
      server.once("error", onError);
      server.once("listening", onListening);
      server.listen(resolvedPort, resolvedHost);
    });
  }

  function close() {
    if (!server.listening) return Promise.resolve();
    return new Promise((resolve, reject) => {
      server.close((err) => {
        if (err) reject(err);
        else resolve();
      });
    });
  }

  return { server, listen, close };
}
