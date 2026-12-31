# 爱影资源自动补全

插件 ID 为 `dev.09a.aiying`，适用于 Linux x86-64 和 ARM64 的 FBZ 原生 HTTP 插件运行时。它通过 Telegram 个人号向 `@ayclub_bot` 查询，在 115 转存分享或提交离线下载。确认提交后的缺集会进入待入库状态，巡检将通过 FBZ 媒体库核验。SQLite 保存配额、派发幂等状态及资源占位。

## 安装与签名

从插件 Release 获取 ZIP 和同版本的 `.install-payload.json`，在 FBZ 后台导入。启用签名验证时，将发布公钥加入 FBZ 的受信任签名公钥配置，使用发布的 `.sig.json` 验证 ZIP。FBZ 开发者文档也在仓库根 README 中有链接。

本地构建和打包从仓库根目录运行：

```sh
plugins/aiying/build.sh
node tools/fbz-plugin.mjs sync-checksums plugins/aiying
node tools/fbz-plugin.mjs pack plugins/aiying --out-dir /tmp/fbz-package
```

配置签名时，用 `pack` 的 `--sign-key-env FBZ_PLUGIN_SIGNING_PRIVATE_KEY_HEX`，并用 `verify <zip> --signature <sig.json> --public-key <64hex>` 验证，详见仓库根 README。

## 导入 Telegram 会话

在 FBZ 的「爱影总览 → 参数配置」填写 Telegram API ID、API Hash、StringSession、115 Cookie 和转存目录 CID。可以直接粘贴 Telethon `1...` 或 Gogram `1BvX...` StringSession。也可以在可信终端运行：

```sh
fbz-aiying import-session --file /path/to/account.session
fbz-aiying login
```

`login` 支持 `--api-id`、`--api-hash`、`--phone` 与 `--proxy`，验证码及两步验证密码由终端提示输入。交互式输入 API Hash 可避免写入命令历史。两条命令都会把会话输出到 stdout，会话应只粘贴到 FBZ 加密配置。Telegram 代理可用 HTTP、SOCKS5 或 `direct`，留空使用宿主注入的代理。

## 派发与补缺

- 「求片队列」可手动派发。开启 `auto_dispatch` 后由 FBZ 自动派发。
- 缺集 Hook 和 30 分钟兜底巡检默认启用。115 选集、TMDB 锚点目录和待入库冷却可以在配置页调整。离线目录留空沿用转存目录。可分别关闭电驴、磁力或启用离线预览。
- 历史缺集拉取默认关闭。开启后填写 FBZ 的 API 基地址和管理员 API Token。
- FBZ 注入 `FBZ_PLUGIN_BIND`、`FBZ_PLUGIN_DATA_DIR`、`FBZ_PLUGIN_SECRET`（及可选 `PLUGIN_SECRET_KEY`）。本地手动运行时默认绑定 `127.0.0.1:19210`，状态目录回退到系统用户配置目录下的 `dev.09a.aiying`，并默认要求配置鉴权密钥：
  ```sh
  FBZ_PLUGIN_SECRET=replace-with-strong-secret fbz-aiying serve
  ```
  仅在本地受控调试时可通过 `FBZ_ALLOW_INSECURE_LOCAL_NO_AUTH=true` 关闭密钥校验（仍拒绝跨源 `Origin` / `Sec-Fetch-Site: cross-site` 与非 `application/json` 请求）。
- 遇到 `unconfirmed` 回执，请核对 115 与媒体库。重启后会保留尚未确认的占位。
