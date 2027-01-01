export const OFFICIAL_PERMISSIONS = Object.freeze([
  "admin.menu",
  "cloud.bridge",
  "library.read",
  "library.write",
  "media.read",
  "media.analyze",
  "metadata.read",
  "metadata.write",
  "network.http",
  "notification.send",
  "photos.faces.write",
  "playback.read",
  "scheduler.register",
  "storage.account",
  "storage.read",
  "storage.resolve",
  "storage.write",
  "storage.personal",
  "storage.pool",
  "storage.strm",
  "storage.relay",
  "storage.organize",
  "storage.move",
  "storage.trash",
  "storage.cleanup",
  "webhook.emit",
]);

export const OFFICIAL_HOOKS = Object.freeze([
  // Library scan (5)
  "library.scan.started",
  "library.scan.completed",
  "library.scan.failed",
  "library.scan.digest",
  "library.post_scan",
  // Media & missing episodes (9)
  "media.item.created",
  "media.item.updated",
  "media.item.deleted",
  "media.movie.added",
  "media.series.added",
  "media.episode.added",
  "media.library.digest",
  "media.download.started",
  "media.missing_episodes.detected",
  // Metadata & images (6)
  "metadata.refresh.completed",
  "metadata.refresh.failed",
  "metadata.provider.query",
  "image.provider.query",
  "media.marker.detect",
  "photo.face.detect",
  // Subtitle, lyrics & danmaku (4)
  "subtitle.provider.query",
  "subtitle.downloaded",
  "lyrics.provider.query",
  "danmaku.provider.query",
  // Online / music / novel / resource sources (4)
  "external.source.query",
  "music.source.query",
  "novel.source.query",
  "resource.source.action",
  // Notification & chart providers (2)
  "notification.provider",
  "chart.provider.fetch",
  // Scan & wash hot path (2, WASI-only)
  "scan.filename.resolve",
  "wash.evaluate",
  // Playback (7)
  "playback.before_start",
  "playback.started",
  "playback.paused",
  "playback.unpaused",
  "playback.progress",
  "playback.stopped",
  "playback.scrobble",
  // Transcode (4)
  "transcode.policy.resolve",
  "transcode.started",
  "transcode.completed",
  "transcode.failed",
  // Auth & storage (6)
  "auth.provider.authenticate",
  "storage.provider",
  "storage.sync.completed",
  "storage.account.expired",
  "storage.share.expired",
  "storage.share.check.completed",
  // User & security (14)
  "user.login",
  "user.authenticationfailed",
  "user.logout",
  "user.passwordchanged",
  "user.disabled",
  "user.enabled",
  "user.created",
  "user.deleted",
  "user.item.favorited",
  "user.item.played",
  "security.login.locked",
  "security.client.blocked",
  "security.quota.exceeded",
  "security.webhook.invalid_signature",
  // Scheduler & webhook (2)
  "scheduler.tick",
  "webhook.received",
  // Hosting & bot (11)
  "hosting.user.registered",
  "hosting.user.renewed",
  "hosting.user.expiring_soon",
  "hosting.user.expired",
  "hosting.user.kicked",
  "hosting.request.created",
  "hosting.request.approved",
  "hosting.request.dispatch",
  "hosting.request.fulfilled",
  "hosting.request.rejected",
  "telegram.bot.command",
]);

export const WASI_ONLY_HOOKS = Object.freeze([
  "scan.filename.resolve",
  "wash.evaluate",
]);

export const OFFICIAL_NATIVE_TARGETS = Object.freeze([
  "x86_64-unknown-linux-gnu",
  "aarch64-unknown-linux-gnu",
  "x86_64-unknown-linux-musl",
  "aarch64-unknown-linux-musl",
  "x86_64-apple-darwin",
  "aarch64-apple-darwin",
  "x86_64-pc-windows-msvc",
  "aarch64-pc-windows-msvc",
]);

const PERMISSION_SET = new Set(OFFICIAL_PERMISSIONS);
const HOOK_SET = new Set(OFFICIAL_HOOKS);
const WASI_ONLY_HOOK_SET = new Set(WASI_ONLY_HOOKS);
const NATIVE_TARGET_SET = new Set(OFFICIAL_NATIVE_TARGETS);

const HOOK_MODES = new Set(["async", "sync", "filter"]);
const SCHEDULE_KINDS = new Set(["interval", "cron"]);
const CONFIG_TYPES = new Set([
  "string",
  "number",
  "boolean",
  "url",
  "select",
  "multiselect",
  "secret",
  "password",
]);
const UI_BLOCK_TYPES = new Set([
  "metrics",
  "table",
  "alert",
  "qr",
  "action_button",
  "form",
  "request_queue",
  "resource_source",
]);
const FILTER_COMBINATORS = new Set(["all", "any", "not"]);
const FILTER_LEAF_OPS = new Set([
  "eq",
  "neq",
  "in",
  "not_in",
  "contains",
  "starts_with",
  "ends_with",
  "gt",
  "gte",
  "lt",
  "lte",
  "exists",
]);

const PLUGIN_ID_RE = /^[a-z0-9](?:[a-z0-9._-]{1,126}[a-z0-9])$/;
const SEMVER_RE = /^(0|[1-9]\d*)\.(0|[1-9]\d*)(?:\.(0|[1-9]\d*))?(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/;
const MENU_SEGMENT_RE = /^[A-Za-z0-9._-]+$/;
const SHA256_HEX_RE = /^[0-9a-f]{64}$/i;
const WINDOWS_DRIVE_RE = /^[A-Za-z]:/;
const FIELD_SEGMENT_RE = /^[A-Za-z0-9_]+$/;
const MAX_MANIFEST_BYTES = 1024 * 1024;
const MAX_FILTER_DEPTH = 6;
const MAX_FILTER_CLAUSES = 32;
const MAX_FILTER_FIELD_SEGMENTS = 6;

function isPlainObject(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function hasControlOrWhitespace(str) {
  return /[\s\u0000-\u001f\u007f]/.test(str);
}

function isSafeRelativePath(value, maxLength = 256) {
  if (typeof value !== "string" || value.length === 0 || value.length > maxLength) return false;
  if (hasControlOrWhitespace(value)) return false;
  if (value.startsWith("/") || value.startsWith("\\")) return false;
  if (value.includes("\\")) return false;
  if (WINDOWS_DRIVE_RE.test(value)) return false;
  if (value.endsWith("/")) return false;
  const segments = value.split("/");
  for (const seg of segments) {
    if (!seg || seg === "." || seg === "..") return false;
  }
  return true;
}

function isValidPluginMenuPath(pathValue, pluginId) {
  if (typeof pathValue !== "string" || !pathValue) return { ok: false, reason: "must be a non-empty string" };
  if (hasControlOrWhitespace(pathValue)) return { ok: false, reason: "must not contain whitespace or control characters" };
  if (pathValue.includes("\\") || pathValue.includes("?") || pathValue.includes("#")) {
    return { ok: false, reason: "must be a clean path without backslashes, query, or fragment" };
  }
  if (/%2e|%2f|%5c/i.test(pathValue)) {
    return { ok: false, reason: "must not contain encoded path traversal" };
  }
  const base = `/admin/plugins/${pluginId}`;
  if (pathValue === `${base}/config` || pathValue.startsWith(`${base}/config/`)) {
    return { ok: false, reason: `reserved config path "${base}/config" is not allowed` };
  }
  if (pathValue === base) return { ok: true };
  if (!pathValue.startsWith(`${base}/`)) {
    return { ok: false, reason: `must equal "${base}" or be a subpath under "${base}/"` };
  }
  const rest = pathValue.slice(base.length + 1);
  if (!rest) return { ok: false, reason: "must not have a trailing slash" };
  const segments = rest.split("/");
  for (const seg of segments) {
    if (!seg || seg === "." || seg === ".." || !MENU_SEGMENT_RE.test(seg)) {
      return { ok: false, reason: `invalid path segment "${seg}"` };
    }
  }
  return { ok: true };
}

export function safePluginUrl(urlValue, pluginId) {
  if (typeof urlValue !== "string" || urlValue.length === 0 || urlValue.length > 2048) return false;
  if (hasControlOrWhitespace(urlValue)) return false;
  if (urlValue.startsWith("//")) return false;
  if (urlValue.startsWith("/")) {
    const cleanPath = urlValue.split(/[?#]/, 1)[0];
    if (/%2e|%2f|%5c/i.test(urlValue) || cleanPath.includes("\\")) return false;
    const base = `/admin/plugins/${pluginId}`;
    if (cleanPath === base) return true;
    if (!cleanPath.startsWith(`${base}/`)) return false;
    const rest = cleanPath.slice(base.length + 1);
    if (!rest) return false;
    return rest.split("/").every((seg) => seg && seg !== "." && seg !== ".." && MENU_SEGMENT_RE.test(seg));
  }
  try {
    const parsed = new URL(urlValue);
    return parsed.protocol === "https:";
  } catch {
    return false;
  }
}

function validateFilterClause(clause, pathLabel, state, depth, errors) {
  if (!isPlainObject(clause)) {
    errors.push(`${pathLabel} must be an object`);
    return;
  }
  if (depth > MAX_FILTER_DEPTH) {
    errors.push(`${pathLabel} exceeds maximum nesting depth of ${MAX_FILTER_DEPTH}`);
    return;
  }
  state.clauses += 1;
  if (state.clauses > MAX_FILTER_CLAUSES) {
    errors.push(`${pathLabel} exceeds maximum total clause count of ${MAX_FILTER_CLAUSES}`);
    return;
  }

  const keys = Object.keys(clause);
  const presentCombinators = keys.filter((k) => FILTER_COMBINATORS.has(k));
  const hasLeafKeys = keys.some((k) => k === "field" || k === "op" || k === "value");

  if (presentCombinators.length > 1 || (presentCombinators.length === 1 && hasLeafKeys)) {
    errors.push(`${pathLabel} must not mix filter combinators with leaf operators`);
    return;
  }

  if (presentCombinators.length === 1) {
    const comb = presentCombinators[0];
    if (comb === "not") {
      validateFilterClause(clause.not, `${pathLabel}.not`, state, depth + 1, errors);
      return;
    }
    const list = clause[comb];
    if (!Array.isArray(list) || list.length === 0) {
      errors.push(`${pathLabel}.${comb} must be a non-empty array`);
      return;
    }
    for (let i = 0; i < list.length; i += 1) {
      validateFilterClause(list[i], `${pathLabel}.${comb}[${i}]`, state, depth + 1, errors);
      if (state.clauses > MAX_FILTER_CLAUSES) return;
    }
    return;
  }

  const { field, op } = clause;
  if (typeof field !== "string" || field.length === 0) {
    errors.push(`${pathLabel}.field must be a non-empty string`);
  } else {
    const segments = field.split(".");
    if (segments.length > MAX_FILTER_FIELD_SEGMENTS) {
      errors.push(`${pathLabel}.field exceeds maximum of ${MAX_FILTER_FIELD_SEGMENTS} dotted segments`);
    } else if (!segments.every((seg) => FIELD_SEGMENT_RE.test(seg))) {
      errors.push(`${pathLabel}.field contains invalid segment in "${field}"`);
    }
  }

  if (typeof op !== "string" || !FILTER_LEAF_OPS.has(op)) {
    errors.push(`${pathLabel}.op "${String(op)}" is not a supported filter operator`);
    return;
  }

  if ((op === "in" || op === "not_in") && !Array.isArray(clause.value)) {
    errors.push(`${pathLabel}.value must be an array for operator "${op}"`);
  } else if (op === "exists" && clause.value !== undefined && typeof clause.value !== "boolean") {
    errors.push(`${pathLabel}.value must be a boolean for operator "exists"`);
  }
}

function detectMenuCycle(menuList) {
  const byKey = new Map();
  for (const item of menuList) {
    if (item && typeof item.key === "string") byKey.set(item.key, item);
  }
  const visiting = new Set();
  const visited = new Set();

  function dfs(key) {
    if (visiting.has(key)) return key;
    if (visited.has(key)) return null;
    visiting.add(key);
    const item = byKey.get(key);
    if (item && typeof item.parentKey === "string" && byKey.has(item.parentKey)) {
      const cycleKey = dfs(item.parentKey);
      if (cycleKey) return cycleKey;
    }
    visiting.delete(key);
    visited.add(key);
    return null;
  }

  for (const key of byKey.keys()) {
    const cycleKey = dfs(key);
    if (cycleKey) return cycleKey;
  }
  return null;
}

/**
 * Validates an FBZ plugin manifest object against the official schema.
 * @param {unknown} manifest
 * @param {{ rawSizeBytes?: number }} [options]
 * @returns {{ valid: boolean, errors: string[], warnings: string[] }}
 */
export function validateManifest(manifest, { rawSizeBytes } = {}) {
  const errors = [];
  const warnings = [];

  if (rawSizeBytes !== undefined) {
    if (typeof rawSizeBytes !== "number" || !Number.isFinite(rawSizeBytes) || rawSizeBytes > MAX_MANIFEST_BYTES) {
      errors.push(`manifest.json size exceeds limit of ${MAX_MANIFEST_BYTES} bytes (1 MiB)`);
    }
  }

  if (!isPlainObject(manifest)) {
    errors.push("manifest must be a plain JSON object");
    return { valid: false, errors, warnings };
  }

  // id
  const id = manifest.id;
  const hasValidIdShape =
    typeof id === "string" &&
    id.length >= 3 &&
    id.length <= 128 &&
    PLUGIN_ID_RE.test(id) &&
    !id.includes("..");
  if (!hasValidIdShape) {
    errors.push(`id must be 3-128 chars matching ${PLUGIN_ID_RE} without ".."`);
  } else if (id.startsWith("core.")) {
    errors.push(`id "${id}" must not start with reserved prefix "core."`);
  }

  // name
  if (typeof manifest.name !== "string" || manifest.name.trim().length < 1 || manifest.name.length > 128) {
    errors.push("name must be a non-empty string with length 1-128");
  }

  // version
  if (typeof manifest.version !== "string" || !SEMVER_RE.test(manifest.version)) {
    errors.push("version must be valid SemVer (MAJOR.MINOR[.PATCH][-pre][+build])");
  }

  // apiVersion
  if (manifest.apiVersion !== "1") {
    errors.push('apiVersion must equal "1"');
  }

  // runtime
  const runtime = manifest.runtime;
  if (runtime !== "http" && runtime !== "wasi") {
    errors.push('runtime must be "http" or "wasi"');
  }

  // entrypoint
  const entrypoint = manifest.entrypoint;
  if (runtime === "http") {
    if (typeof entrypoint !== "string" || entrypoint.length === 0 || entrypoint.length > 2048 || hasControlOrWhitespace(entrypoint)) {
      errors.push("entrypoint for http runtime must be a valid http:// or https:// URL (<= 2048 chars, no whitespace)");
    } else {
      try {
        const parsed = new URL(entrypoint);
        if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
          errors.push("entrypoint URL protocol must be http: or https:");
        }
      } catch {
        errors.push(`entrypoint "${entrypoint}" is not a valid URL`);
      }
    }
  } else if (runtime === "wasi") {
    if (!isSafeRelativePath(entrypoint, 256)) {
      errors.push("entrypoint for wasi runtime must be a safe relative path (<= 256 chars)");
    }
  }

  // permissions
  const declaredPermissions = new Set();
  if (manifest.permissions !== undefined) {
    if (!Array.isArray(manifest.permissions)) {
      errors.push("permissions must be an array");
    } else {
      if (manifest.permissions.length > 64) {
        errors.push("permissions must contain at most 64 entries");
      }
      const seenPermScope = new Set();
      manifest.permissions.forEach((entry, idx) => {
        let key;
        let scope = "";
        if (typeof entry === "string") {
          key = entry;
        } else if (isPlainObject(entry)) {
          key = entry.key;
          scope = entry.scope === undefined || entry.scope === null ? "" : entry.scope;
          if (typeof scope !== "string") {
            errors.push(`permissions[${idx}].scope must be a string when provided`);
            return;
          }
          if (entry.reason !== undefined && entry.reason !== null && typeof entry.reason !== "string") {
            errors.push(`permissions[${idx}].reason must be a string when provided`);
            return;
          }
        } else {
          errors.push(`permissions[${idx}] must be a permission string or an object`);
          return;
        }
        if (typeof key !== "string" || !PERMISSION_SET.has(key)) {
          errors.push(`permissions[${idx}].key "${String(key)}" is not an official permission`);
          return;
        }
        const composite = `${key}\0${scope}`;
        if (seenPermScope.has(composite)) {
          errors.push(`permissions[${idx}] duplicates permission "${key}" with scope "${scope}"`);
        } else {
          seenPermScope.add(composite);
        }
        declaredPermissions.add(key);
      });
    }
  }

  // hooks
  let requestDispatchCount = 0;
  let hasRequestDispatchHook = false;
  let resourceSourceActionCount = 0;
  let hasResourceSourceActionHook = false;
  if (manifest.hooks !== undefined) {
    if (!Array.isArray(manifest.hooks)) {
      errors.push("hooks must be an array");
    } else {
      if (manifest.hooks.length > 128) {
        errors.push("hooks must contain at most 128 entries");
      }
      const seenHookHandler = new Set();
      manifest.hooks.forEach((entry, idx) => {
        if (!isPlainObject(entry)) {
          errors.push(`hooks[${idx}] must be an object`);
          return;
        }
        const { event, handler, mode, priority, timeoutMs, filter } = entry;
        if (typeof event !== "string" || !HOOK_SET.has(event)) {
          errors.push(`hooks[${idx}].event "${String(event)}" is not an official hook`);
        } else if (WASI_ONLY_HOOK_SET.has(event) && runtime !== "wasi") {
          errors.push(`hooks[${idx}].event "${event}" is WASI-only and cannot be used with runtime "${String(runtime)}"`);
        }
        if (event === "hosting.request.dispatch") {
          hasRequestDispatchHook = true;
          requestDispatchCount += 1;
          if (mode !== "sync") {
            errors.push(`hooks[${idx}] for "hosting.request.dispatch" must explicitly set mode: "sync"`);
          }
        }
        if (event === "resource.source.action") {
          hasResourceSourceActionHook = true;
          resourceSourceActionCount += 1;
          if (mode !== "sync") {
            errors.push(`hooks[${idx}] for "resource.source.action" must explicitly set mode: "sync"`);
          }
        }
        if (typeof handler !== "string" || handler.trim().length === 0) {
          errors.push(`hooks[${idx}].handler must be a non-empty string`);
        }
        if (typeof event === "string" && typeof handler === "string") {
          const composite = `${event}\0${handler}`;
          if (seenHookHandler.has(composite)) {
            errors.push(`hooks[${idx}] duplicates (event="${event}", handler="${handler}")`);
          } else {
            seenHookHandler.add(composite);
          }
        }
        if (mode !== undefined && (typeof mode !== "string" || !HOOK_MODES.has(mode))) {
          errors.push(`hooks[${idx}].mode "${String(mode)}" must be one of async, sync, filter`);
        }
        if (priority !== undefined) {
          if (typeof priority !== "number" || !Number.isInteger(priority) || priority < -32768 || priority > 32767) {
            errors.push(`hooks[${idx}].priority must be an integer between -32768 and 32767`);
          }
        }
        if (timeoutMs !== undefined) {
          if (typeof timeoutMs !== "number" || !Number.isInteger(timeoutMs) || timeoutMs < 50 || timeoutMs > 30000) {
            errors.push(`hooks[${idx}].timeoutMs must be an integer between 50 and 30000`);
          }
        }
        if (filter !== undefined) {
          validateFilterClause(filter, `hooks[${idx}].filter`, { clauses: 0 }, 1, errors);
        }
      });

      if (hasRequestDispatchHook) {
        if (requestDispatchCount > 1) {
          errors.push('hooks must declare at most one "hosting.request.dispatch" entry');
        }
        if (runtime !== "http") {
          errors.push('hook "hosting.request.dispatch" requires runtime "http"');
        }
        if (!declaredPermissions.has("network.http")) {
          errors.push('hook "hosting.request.dispatch" requires declaring permission "network.http"');
        }
        if (manifest.exec === undefined) {
          errors.push('hook "hosting.request.dispatch" requires a valid manifest.exec declaration');
        }
      }

      if (hasResourceSourceActionHook) {
        if (resourceSourceActionCount > 1) {
          errors.push('hooks must declare at most one "resource.source.action" entry');
        }
        if (runtime !== "http") {
          errors.push('hook "resource.source.action" requires runtime "http"');
        }
        if (!declaredPermissions.has("cloud.bridge")) {
          errors.push('hook "resource.source.action" requires declaring permission "cloud.bridge"');
        }
        if (manifest.exec === undefined) {
          errors.push('hook "resource.source.action" requires a valid manifest.exec declaration');
        }
      }
    }
  }

  // schedules
  if (manifest.schedules !== undefined) {
    if (!Array.isArray(manifest.schedules)) {
      errors.push("schedules must be an array");
    } else {
      if (manifest.schedules.length > 32) {
        errors.push("schedules must contain at most 32 entries");
      }
      if (manifest.schedules.length > 0 && !declaredPermissions.has("scheduler.register")) {
        errors.push('schedules requires declaring permission "scheduler.register"');
      }
      const seenScheduleKeys = new Set();
      manifest.schedules.forEach((entry, idx) => {
        if (!isPlainObject(entry)) {
          errors.push(`schedules[${idx}] must be an object`);
          return;
        }
        const { key, scheduleKind, scheduleValue, handler } = entry;
        if (typeof key !== "string" || key.length === 0) {
          errors.push(`schedules[${idx}].key must be a non-empty string`);
        } else {
          if (typeof id === "string" && !key.startsWith(`${id}.`)) {
            errors.push(`schedules[${idx}].key "${key}" must start with "${id}."`);
          }
          if (seenScheduleKeys.has(key)) {
            errors.push(`schedules[${idx}].key "${key}" is duplicated`);
          } else {
            seenScheduleKeys.add(key);
          }
        }
        if (typeof scheduleKind !== "string" || !SCHEDULE_KINDS.has(scheduleKind)) {
          errors.push(`schedules[${idx}].scheduleKind must be "interval" or "cron"`);
        }
        if (typeof scheduleValue !== "string" || scheduleValue.trim().length === 0) {
          errors.push(`schedules[${idx}].scheduleValue must be a non-empty string`);
        }
        if (typeof handler !== "string" || handler.trim().length === 0) {
          errors.push(`schedules[${idx}].handler must be a non-empty string`);
        }
      });
    }
  }

  // menu
  const menuKeys = new Set();
  if (manifest.menu !== undefined) {
    if (!Array.isArray(manifest.menu)) {
      errors.push("menu must be an array");
    } else {
      if (manifest.menu.length > 32) {
        errors.push("menu must contain at most 32 entries");
      }
      if (manifest.menu.length > 0 && !declaredPermissions.has("admin.menu")) {
        errors.push('menu requires declaring permission "admin.menu"');
      }
      const seenPaths = new Set();
      manifest.menu.forEach((entry, idx) => {
        if (!isPlainObject(entry)) {
          errors.push(`menu[${idx}] must be an object`);
          return;
        }
        const { key, label, path: menuPath, parentKey, requiredPermission, weight } = entry;
        if (typeof label !== "string" || label.trim().length < 1 || label.length > 128) {
          errors.push(`menu[${idx}].label must be a non-empty string with length 1-128`);
        }
        if (weight !== undefined && (typeof weight !== "number" || !Number.isInteger(weight))) {
          errors.push(`menu[${idx}].weight must be a finite integer`);
        }
        if (typeof key !== "string" || key.length === 0) {
          errors.push(`menu[${idx}].key must be a non-empty string`);
        } else {
          if (typeof id === "string" && !key.startsWith(`${id}.`)) {
            errors.push(`menu[${idx}].key "${key}" must start with "${id}."`);
          }
          if (menuKeys.has(key)) {
            errors.push(`menu[${idx}].key "${key}" is duplicated`);
          } else {
            menuKeys.add(key);
          }
        }
        if (typeof id === "string") {
          const check = isValidPluginMenuPath(menuPath, id);
          if (!check.ok) {
            errors.push(`menu[${idx}].path "${String(menuPath)}" ${check.reason}`);
          }
        }
        if (typeof menuPath === "string") {
          if (seenPaths.has(menuPath)) {
            errors.push(`menu[${idx}].path "${menuPath}" is duplicated`);
          } else {
            seenPaths.add(menuPath);
          }
        }
        if (requiredPermission !== undefined) {
          if (typeof requiredPermission !== "string" || !declaredPermissions.has(requiredPermission)) {
            errors.push(`menu[${idx}].requiredPermission "${String(requiredPermission)}" must be declared in permissions`);
          }
        }
        if (parentKey !== undefined && parentKey !== null && typeof parentKey !== "string") {
          errors.push(`menu[${idx}].parentKey must be a string`);
        }
      });

      manifest.menu.forEach((entry, idx) => {
        if (!isPlainObject(entry) || !entry.parentKey) return;
        if (entry.parentKey === entry.key) {
          errors.push(`menu[${idx}].parentKey must not reference itself ("${entry.key}")`);
        } else if (!menuKeys.has(entry.parentKey)) {
          errors.push(`menu[${idx}].parentKey "${entry.parentKey}" does not exist in menu`);
        }
      });

      const cycleKey = detectMenuCycle(manifest.menu);
      if (cycleKey) {
        errors.push(`menu contains a parentKey cycle involving "${cycleKey}"`);
      }
    }
  }

  // configSchema
  if (manifest.configSchema !== undefined) {
    if (!Array.isArray(manifest.configSchema)) {
      errors.push("configSchema must be an array");
    } else {
      if (manifest.configSchema.length > 64) {
        errors.push("configSchema must contain at most 64 entries");
      }
      const seenConfigKeys = new Set();
      const pendingShowWhen = [];
      manifest.configSchema.forEach((entry, idx) => {
        if (!isPlainObject(entry)) {
          errors.push(`configSchema[${idx}] must be an object`);
          return;
        }
        const { key, type, group, helpText, options, allowCustom, showWhen } = entry;
        if (typeof key !== "string" || key.trim().length === 0) {
          errors.push(`configSchema[${idx}].key must be a non-empty string`);
        } else if (seenConfigKeys.has(key)) {
          errors.push(`configSchema[${idx}].key "${key}" is duplicated`);
        } else {
          seenConfigKeys.add(key);
        }
        if (typeof type !== "string" || !CONFIG_TYPES.has(type)) {
          errors.push(`configSchema[${idx}].type "${String(type)}" must be one of ${[...CONFIG_TYPES].join(", ")}`);
        }
        if (group !== undefined) {
          if (typeof group !== "string" || group.trim().length === 0 || group.length > 128) {
            errors.push(`configSchema[${idx}].group must be a non-empty string (<= 128 chars)`);
          }
        }
        if (helpText !== undefined) {
          if (typeof helpText !== "string" || helpText.length > 512) {
            errors.push(`configSchema[${idx}].helpText must be a string (<= 512 chars)`);
          }
        }
        if (type === "select") {
          if (!Array.isArray(options) || options.length === 0 || options.length > 64) {
            errors.push(`configSchema[${idx}] of type "select" requires a non-empty options array (<= 64)`);
          }
        } else if (type === "multiselect") {
          if (allowCustom !== true) {
            if (!Array.isArray(options) || options.length === 0 || options.length > 64) {
              errors.push(`configSchema[${idx}] of type "multiselect" requires a non-empty options array (<= 64) unless allowCustom is true`);
            }
          } else if (options !== undefined && (!Array.isArray(options) || options.length > 64)) {
            errors.push(`configSchema[${idx}].options must be an array of at most 64 items`);
          }
        } else if (options !== undefined && (!Array.isArray(options) || options.length > 64)) {
          errors.push(`configSchema[${idx}].options must be an array of at most 64 items`);
        }
        if (Array.isArray(options)) {
          options.forEach((opt, optIdx) => {
            const isValidString = typeof opt === "string" && opt.trim().length > 0;
            const isValidObj =
              isPlainObject(opt) &&
              typeof opt.value === "string" &&
              opt.value.trim().length > 0 &&
              typeof opt.label === "string" &&
              opt.label.trim().length > 0;
            if (!isValidString && !isValidObj) {
              errors.push(`configSchema[${idx}].options[${optIdx}] must be a non-empty string or { value, label } with non-empty strings`);
            }
          });
        }
        if (showWhen !== undefined) {
          if (
            !isPlainObject(showWhen) ||
            typeof showWhen.field !== "string" ||
            showWhen.field.length === 0 ||
            !Object.prototype.hasOwnProperty.call(showWhen, "equals")
          ) {
            errors.push(`configSchema[${idx}].showWhen must be an object with { field: string, equals: any }`);
          } else {
            pendingShowWhen.push({ idx, key, field: showWhen.field });
          }
        }
      });

      for (const ref of pendingShowWhen) {
        if (typeof ref.key === "string" && ref.field === ref.key) {
          errors.push(`configSchema[${ref.idx}].showWhen.field must not reference itself ("${ref.field}")`);
        } else if (!seenConfigKeys.has(ref.field)) {
          errors.push(`configSchema[${ref.idx}].showWhen.field "${ref.field}" does not exist in configSchema`);
        }
      }
    }
  }

  // uiBlocks
  if (manifest.uiBlocks !== undefined) {
    if (!Array.isArray(manifest.uiBlocks)) {
      errors.push("uiBlocks must be an array");
    } else {
      if (manifest.uiBlocks.length > 24) {
        errors.push("uiBlocks must contain at most 24 entries");
      }
      const seenBlockIds = new Set();
      manifest.uiBlocks.forEach((block, idx) => {
        if (!isPlainObject(block)) {
          errors.push(`uiBlocks[${idx}] must be an object`);
          return;
        }
        const { id: blockId, title, type, props } = block;
        if (typeof blockId !== "string" || blockId.trim().length === 0) {
          errors.push(`uiBlocks[${idx}].id must be a non-empty string`);
        } else if (seenBlockIds.has(blockId)) {
          errors.push(`uiBlocks[${idx}].id "${blockId}" is duplicated`);
        } else {
          seenBlockIds.add(blockId);
        }
        if (typeof title !== "string" || title.trim().length === 0) {
          errors.push(`uiBlocks[${idx}].title must be a non-empty string`);
        }
        if (typeof type !== "string" || !UI_BLOCK_TYPES.has(type)) {
          errors.push(`uiBlocks[${idx}].type "${String(type)}" must be one of ${[...UI_BLOCK_TYPES].join(", ")}`);
        }
        if (props !== undefined && !isPlainObject(props)) {
          errors.push(`uiBlocks[${idx}].props must be an object`);
          return;
        }
        if (props?.menuKey !== undefined) {
          if (typeof props.menuKey !== "string" || !menuKeys.has(props.menuKey)) {
            errors.push(`uiBlocks[${idx}].props.menuKey "${String(props.menuKey)}" does not exist in menu`);
          }
        }
        if (type === "action_button") {
          const actionUrl = props?.actionUrl;
          if (typeof id !== "string" || !safePluginUrl(actionUrl, id)) {
            errors.push(`uiBlocks[${idx}].props.actionUrl "${String(actionUrl)}" is not a safe plugin URL`);
          }
        }
        if (type === "form" && props?.globalOnly !== undefined && typeof props.globalOnly !== "boolean") {
          errors.push(`uiBlocks[${idx}].props.globalOnly must be a boolean`);
        }
        if (type === "request_queue") {
          if (props?.menuKey === undefined) {
            errors.push(`uiBlocks[${idx}].props.menuKey is required for type "request_queue"`);
          }
          if (typeof props?.actionLabel !== "string" || props.actionLabel.trim().length === 0) {
            errors.push(`uiBlocks[${idx}].props.actionLabel must be a non-empty string for type "request_queue"`);
          }
          if (props?.seasonSubscription !== undefined && typeof props.seasonSubscription !== "boolean") {
            errors.push(`uiBlocks[${idx}].props.seasonSubscription must be a boolean`);
          }
          if (!hasRequestDispatchHook) {
            errors.push(`uiBlocks[${idx}] of type "request_queue" requires declaring hook "hosting.request.dispatch"`);
          }
        }
        if (type === "resource_source") {
          if (typeof props?.pluginId !== "string" || props.pluginId.trim().length === 0) {
            errors.push(`uiBlocks[${idx}].props.pluginId must be a non-empty string for type "resource_source"`);
          } else if (typeof id === "string" && props.pluginId !== id) {
            errors.push(`uiBlocks[${idx}].props.pluginId "${props.pluginId}" must equal manifest.id "${id}"`);
          }
          if (!hasResourceSourceActionHook) {
            errors.push(`uiBlocks[${idx}] of type "resource_source" requires declaring hook "resource.source.action"`);
          }
        }
      });
    }
  }

  // exec
  if (manifest.exec !== undefined) {
    if (runtime !== "http") {
      errors.push('exec is only allowed when runtime is "http"');
    } else if (!isPlainObject(manifest.exec)) {
      errors.push("exec must be an object");
    } else {
      const { kind, binaries, sha256, fallback } = manifest.exec;
      if (kind !== "node" && kind !== "native") {
        errors.push('exec.kind must be "node" or "native"');
      }
      if (kind === "native") {
        if (!isPlainObject(binaries)) {
          errors.push('exec.binaries must be an object when exec.kind is "native"');
        } else {
          const binKeys = Object.keys(binaries);
          if (binKeys.length < 1 || binKeys.length > 16) {
            errors.push("exec.binaries must contain between 1 and 16 entries");
          }
          const binKeySet = new Set(binKeys);
          for (const key of binKeys) {
            if (!NATIVE_TARGET_SET.has(key)) {
              errors.push(`exec.binaries target "${key}" is not a supported target triple`);
            }
            if (!isSafeRelativePath(binaries[key], 256)) {
              errors.push(`exec.binaries["${key}"] must be a safe relative path`);
            }
          }
          if (!isPlainObject(sha256)) {
            errors.push('exec.sha256 must be an object when exec.kind is "native"');
          } else {
            for (const key of binKeys) {
              const digest = sha256[key];
              if (typeof digest !== "string" || !SHA256_HEX_RE.test(digest)) {
                errors.push(`exec.sha256["${key}"] must be a 64-character hex SHA-256 digest`);
              }
            }
            for (const key of Object.keys(sha256)) {
              if (!binKeySet.has(key)) {
                errors.push(`exec.sha256 contains orphan target "${key}" not declared in exec.binaries`);
              }
            }
          }
        }
      }
      if (fallback !== undefined) {
        if (!isPlainObject(fallback)) {
          errors.push("exec.fallback must be an object");
        } else {
          if (fallback.kind !== "node") {
            errors.push('exec.fallback.kind must be "node"');
          }
          if (!isSafeRelativePath(fallback.script, 256)) {
            errors.push("exec.fallback.script must be a safe relative path");
          }
        }
      }
    }
  }

  return {
    valid: errors.length === 0,
    errors,
    warnings,
  };
}
