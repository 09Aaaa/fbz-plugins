# fbz-plugins

零依赖 Node.js 20+ ESM 的 FBZ HTTP 插件 Monorepo 脚手架，严格对齐 [FBZ 开发者文档](https://doc.videohack.shop/developers/) 与 Plugin Hub 包签名规范（`fbz-plugin-package-v1`）。

## 目录结构

```text
.
├── sdk/
│   ├── index.mjs              # 零依赖 HTTP 插件运行时 SDK（服务端、验签、Host API、Filter、UI Blocks）
│   └── index.d.ts             # TypeScript 类型声明
├── tools/
│   ├── fbz-plugin.mjs         # CLI：init / validate / validate-all / pack / pack-all / sign / verify / keygen
│   ├── lib/
│   │   ├── manifest-schema.mjs # manifest.json 校验（26 权限 / 76 钩子 / WASI-only / 菜单 / 配置 / UI / exec）
│   │   ├── crypto.mjs          # Ed25519 密钥与 fbz-plugin-package-v1 签名/验签
│   │   └── zip.mjs             # 确定性纯 Node ZIP 打包与解包（CRC32 + deflateRaw）
│   └── tests/                  # node:test 单元与端到端冒烟测试
├── templates/
│   └── http-node-starter/      # HTTP Node.js 插件启动模板
├── plugins/                    # 实际业务插件目录（如 plugins/aiying 原生资源源插件）
└── .github/workflows/
    ├── ci.yml                  # CI：测试、校验、冒烟打包
    └── release-plugin.yml      # 发布：按 plugin/<slug>/v<version> 打包、签名并创建 Release
```

## 快速开始

### 环境要求

- Node.js `>= 20.0.0`
- 零外部 npm 依赖，无需执行 `npm install`

### 创建新插件

```bash
npm run plugin:init -- my-plugin --name "My Plugin" --id dev.09a.my-plugin
```

命令会复制 `templates/http-node-starter/` 到 `plugins/my-plugin/`，自动重写 `manifest.json`（`id`、`name`、`menu`、`uiBlocks`）以及 `server.mjs` 中的 SDK 引用路径。

### 本地测试与校验

```bash
npm test
npm run validate
```

## 打包与 Ed25519 签名

### 打包单个或全部插件

```bash
node tools/fbz-plugin.mjs pack plugins/my-plugin --out-dir dist
npm run pack:all
```

打包产物包括：
- `<id>-<version>.zip`（确定性 ZIP，自动将 `../sdk/index.mjs` 等相对引用重写并内置为 `sdk.mjs`）
- `<id>-<version>.sha256`（归档 SHA-256）
- `<id>-<version>.install-payload.json`（包含 `packagePath`、`checksumSha256`、`manifestHashSha256`、`manifest`，若已签名则包含 `signature`）

### 生成密钥与签名/验签

```bash
# 生成 Ed25519 密钥对并写入 0600 文件（切勿提交私钥到仓库！）
npm run plugin:keygen -- --out ~/.config/fbz/plugin-signing.key.json

# 使用密钥文件签名（CLI 不接受明文私钥参数，避免泄漏到 shell 历史）
node tools/fbz-plugin.mjs sign dist/dev.09a.my-plugin-0.1.0.zip \
  --key-file ~/.config/fbz/plugin-signing.key.json

# 使用环境变量签名
FBZ_PLUGIN_SIGNING_PRIVATE_KEY_HEX=<64hex> \
  node tools/fbz-plugin.mjs sign dist/dev.09a.my-plugin-0.1.0.zip

# 验签
node tools/fbz-plugin.mjs verify dist/dev.09a.my-plugin-0.1.0.zip \
  --signature dist/dev.09a.my-plugin-0.1.0.sig.json \
  --public-key <64hex>
```

> **安全提示**：严禁将 `*.key`、`*.pem`、`*keypair*.json`、`*.key.json` 或任何真实私钥、Token 提交到 Git 仓库。仓库 `.gitignore` 已默认忽略这些文件。

## GitHub Actions CI 与发布

- **CI（`.github/workflows/ci.yml`）**：在 `main` 分支 `push` 和 `pull_request` 时运行 `npm test`、`npm run validate`，并冒烟打包 `templates/http-node-starter` 与 `plugins/` 下的全部插件到 `/tmp/ci-dist`。
- **Release（`.github/workflows/release-plugin.yml`）**：
  - 推送符合 `plugin/<slug>/v<version>` 格式的 Tag 触发（或手动 `workflow_dispatch` 传入 `slug` 与可选 `tag`）。
  - 在仓库 Secrets 中配置 `FBZ_PLUGIN_SIGNING_PRIVATE_KEY_HEX`（可选在 Variables 中配置 `FBZ_PLUGIN_SIGNING_KEY_ID`）后，会自动签名并校验，再将 `.zip`、`.sha256`、`.install-payload.json` 与 `.sig.json` 上传至 GitHub Release。

## 在 FBZ 中安装与信任签名

1. 上传或指定 `<id>-<version>.zip` 及其 `.install-payload.json` 在 FBZ 管理后台完成插件安装。
2. 若启用了包签名校验，在 FBZ 服务端环境变量中配置受信任公钥：

```bash
PLUGIN_TRUSTED_SIGNATURE_KEYS="<keyId>:<publicKeyHex>"
```

多个公钥使用逗号分隔。公钥与 `keyId` 可在 `keygen` 输出或 `.sig.json` 中查看。
