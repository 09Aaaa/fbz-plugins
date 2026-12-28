import { pathToFileURL } from "node:url";
import { createPluginServer } from "../../sdk/index.mjs";

export const handlers = {
  async onScanCompleted(ctx) {
    const enabledNotice = ctx.config?.enabled_notice !== false;
    const summary = {
      ok: true,
      pluginId: ctx.pluginId || "dev.09a.starter",
      event: ctx.hookEvent || "library.scan.completed",
      handler: "onScanCompleted",
      enabledNotice,
      dryRun: ctx.dryRun,
      readOnly: ctx.readOnly,
      received: ctx.request,
    };

    if (ctx.dryRun || ctx.readOnly) {
      return {
        ...summary,
        action: "noop",
        reason: ctx.dryRun ? "dry_run" : "read_only",
      };
    }

    return {
      ...summary,
      action: enabledNotice ? "notified" : "skipped",
    };
  },
};

export function createStarterServer(options = {}) {
  return createPluginServer({
    handlers,
    ...options,
  });
}

const isDirectRun = Boolean(process.argv[1]) && import.meta.url === pathToFileURL(process.argv[1]).href;
if (isDirectRun) {
  const instance = createStarterServer();
  const address = await instance.listen();
  const addrText = address && typeof address === "object"
    ? `${address.address}:${address.port}`
    : String(address);
  console.log(`FBZ starter plugin listening on http://${addrText}`);
}
