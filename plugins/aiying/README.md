# 爱影 (AiYing) 资源补全与订阅 (`dev.09a.aiying`)

适用于 FBZ `0.2.75+` 原生资源源协议（`resource.source.action` + `cloud.bridge`）的 Go 原生 HTTP 插件（支持 Linux x86-64 / ARM64）。

## v0.2.1 迭代亮点

- **通用按钮与多行卡片元数据继承**：完整支持 `@ayclub_bot` 内联键盘 URL 按钮（`KeyboardButtonUrl`）与正文通用占位锚文字（如 `🔗 网盘链接`、`115网盘`、`点击获取`、`资源链接` 等）。在严格保持多资源块隔离、媒体类型与冲突 TMDB 校验的前提下，自动继承同块脱敏标题、分辨率/HDR/音轨/字幕标签、体积（含 `RawText` 体积补提）与季集/更至信息，且严格剥离任何 URL 与提取码，杜绝标题退化为 `"网盘链接"`。
- **双层月度额度保护缓存（`search_cache`）**：本地 WAL SQLite 新增 `search_cache`（默认命中结果缓存 24 小时、无匹配结果缓存 72 小时，可在「搜索与限流」配置 `search_cache_ttl_hours` / `empty_cache_ttl_hours`，填 `0` 关闭），支持 `payload.refresh: true` 强制刷新；命中缓存零 Telegram 调用、零月度额度消耗，瞬态故障（超时、限流、月度限额锁、鉴权失败）绝不写入缓存。`resource_cache` 有效期自动对齐至 `max(now + 24h, searchCacheExpiresAt + 1h)`，并在读缓存时逐项校验 `slug` 完整性，确保后续 `unlock` / `preview_files` 100% 可用。

## v0.2.0 架构说明

- **零 115 Cookie / 零目录 CID / 零 FBZ Admin Token**：移除独立 115 客户端与自建补缺状态机。插件通过 Telegram 个人号向 `@ayclub_bot` 检索资源并返回标准候选，由 FBZ 宿主复用已绑定的 115 / 光鸭 / 123 账号、默认存储路由与实时整理器完成拆包转存、115 免转存分享与 ED2K / 磁力离线入库。
- **原生资源源协议接入**：注册 `resource.source.action` 后可由 `GET /api/resource-sources/providers` 动态发现，接入 FBZ 资源源工作台及支持资源源的找源入口。
- **自动复用宿主代理**：`tg_proxy_url` 按密文字段存储，留空时自动沿用 FBZ 注入的 `_proxyUrl`。
- **媒体打标与本地 ED2K 文件解析**：自动提取分辨率、杜比视界/HDR、片源、音轨、字幕及季集范围结构化标签并排序；ED2K 资源支持本地无网络解析文件列表并按季集键（`SxxExx`）高亮匹配缺失集。
- **WAL 配额锁与资源缓存**：本地 WAL SQLite（`aiying_quota` + `resource_cache`）配合内存锁定状态持久化月度限额锁（次月 1 日 `00:05 Asia/Shanghai` 自动跨年恢复）与 24h 资源缓存；落盘失败时会记录脱敏告警、保持内存锁定并在后续请求前重试落盘。

## 配置步骤（仅需 Telegram 凭据）

在 FBZ 后台进入 **「爱影补集与订阅 → Telegram 配置」**，只需填写：

1. **Telegram API ID**（`tg_api_id`）
2. **Telegram API Hash**（`tg_api_hash`）
3. **Telegram StringSession**（`tg_session_string`，直接支持 Telethon `1...` 与 Gogram `1BvX...` 格式）

其余选项（`bot_username`、`tg_proxy_url`、`search_timeout_seconds`、`max_pages`、`min_interval_seconds`、`enable_magnet`、`search_cache_ttl_hours`、`empty_cache_ttl_hours`）均提供开箱即用默认值，且代理留空自动复用 FBZ 宿主代理。

也可以在可信终端使用内置 CLI 导出 StringSession：

```sh
fbz-aiying import-session --file /path/to/account.session
fbz-aiying login
```

`login` 支持 `--api-id`、`--api-hash`、`--phone` 与 `--proxy`，验证码与两步验证密码在终端交互输入（关闭回显），结果输出到 stdout 后粘贴至 FBZ 加密配置即可。

## 本地构建、打包与验签

从仓库根目录运行：

```sh
(cd plugins/aiying && ./build.sh)
node tools/fbz-plugin.mjs sync-checksums plugins/aiying
node tools/fbz-plugin.mjs pack plugins/aiying --out-dir /tmp/fbz-package
```

启用 Ed25519 签名时可使用 `--sign-key-env FBZ_PLUGIN_SIGNING_PRIVATE_KEY_HEX` 并通过 `verify <zip> --signature <sig.json> --public-key <64hex>` 校验，详见仓库根目录 [README.md](../../README.md)。

## 本地运行与安全说明

- FBZ 宿主启动时自动注入 `FBZ_PLUGIN_BIND`、`FBZ_PLUGIN_DATA_DIR`、`FBZ_PLUGIN_SECRET`（及可选 `PLUGIN_SECRET_KEY`），请求入口为 `POST /dispatch`（兼容 `POST /hook`）与 `GET /health`。
- 服务端强制仅绑定回环地址、限制请求体 `<= 2 MiB`、强制 `Content-Type: application/json`、支持 v1 HMAC 签名（兼容纯 64 位 hex 与 `sha256=` 前缀）与双密钥防绕过，默认 Fail-Closed：
  ```sh
  FBZ_PLUGIN_SECRET=replace-with-strong-secret fbz-aiying serve
  ```
  仅在本地受控调试时可通过 `FBZ_ALLOW_INSECURE_LOCAL_NO_AUTH=true` 关闭密钥校验（仍拒绝跨源 `Origin` / `Sec-Fetch-Site: cross-site` 与非 JSON 请求）。
