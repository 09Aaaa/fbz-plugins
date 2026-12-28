# FBZ HTTP Node.js 插件启动模板

这是一个零依赖的 FBZ HTTP 插件启动模板（Node.js 20+ ESM）。

## 文件说明

- `manifest.json`：插件清单，已声明 `admin.menu` 权限、`library.scan.completed` 钩子、总览/配置双菜单、`configSchema` 与 `uiBlocks`。
- `server.mjs`：基于 `sdk/index.mjs` 的 HTTP 插件服务，默认监听回环地址 `127.0.0.1:19180`（可通过 `FBZ_PLUGIN_BIND` 覆盖），支持 `dryRun` 与 `readOnly`。

## 本地运行

```bash
FBZ_PLUGIN_BIND=127.0.0.1:19180 FBZ_PLUGIN_SECRET=dev-secret node server.mjs
```

健康检查：

```bash
curl http://127.0.0.1:19180/health
```

## 打包与校验

在仓库根目录执行：

```bash
node tools/fbz-plugin.mjs validate templates/http-node-starter
node tools/fbz-plugin.mjs pack templates/http-node-starter --out-dir dist
```

打包时会自动将对仓库 `sdk/index.mjs` 的相对引用重写为 `./sdk.mjs`，并将 SDK 一并打入 ZIP 包根目录，保证产物可独立运行。
