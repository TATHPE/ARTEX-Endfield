# ARTEX desktop shell（终末地主题版）

这是 ARTEX「终末地主题版」fork 的 **Electron 壳**：一个原生窗口 + 本地技术栈监督（便携 PostgreSQL、ARTEX 后端）。窗口不切换内容 —— 开屏动画在内置 web 应用里（`src/components/boot-sequence.tsx`），壳只负责：

1. 启动便携 PostgreSQL 集群（输出重定向到**文件**，绝不用管道：postgres 子进程会持有管道写端，读端永远等不到 EOF）
2. 用 `artex-llm.env` 的配置启动 `artex.exe`
3. 轮询 `/api/health`，就绪后加载页面并显示窗口
4. 维持上游看门狗契约：子进程 `exit 0` → 退出；`75` → 立即重启（页内更新）；其它 → 退避重试

## 启动失败时不再黑屏

前置检查（安装路径含非 ASCII、目录不可写、缺 MSVC 运行库、缺 `pg_ctl.exe`/`initdb.exe`/`artex.exe`）或 PostgreSQL / 后端任一环节失败时，壳会 `loadFile('diagnose.html')` 显示**中文诊断页**：失败环节、本机检查、日志尾部、「按顺序试这几步」、以及**重试 / 打开安装目录 / 打开后端日志**按钮。

## 端口

| 用途 | 默认 | 覆盖方式 |
|---|---|---|
| HTTP（后端 + 页面） | `8787` | `ARTEX_PORT` 环境变量，或 `shell.json` 的 `port` |
| 流量录制代理 | `8788` | `ARTEX_PROXY_PORT` / `shell.json` 的 `proxyPort` |
| 便携 PostgreSQL | `5433` | `ARTEX_DB_PORT` / `shell.json` 的 `dbPort` |

- `8787` / `8788` 被占用时**自动顺延**到下一个空闲端口
- `5433` 若被**非本程序**占用（用 `psql` 探活判定），自动改用空闲端口并同步 `postgresql.conf` 与 `config.json`（改动前备份 `config.json.bak`）

## 构建

### 一键脚本构建（推荐，2026-12-25 起）

```powershell
# 在仓库根执行；版本号只需改 web/package.json 的 version（单一来源，自动同步到 shell/package.json）
node shell/tools/build-desktop.mjs
# 可选参数：--src <底座目录>（默认自动探测桌面版 resources 等候选，缺文件立即报错） · --out <输出目录>（默认 shell/dist） · --skip-web
```

`tools/build-desktop.mjs` 会依次自动完成：

1. 同步版本号（`web/package.json` → `shell/package.json`），把最新 `build/icon.ico`、`icon-1024.png` 写入 `web/src/app/favicon.ico` 与 `icon.png`；
2. 执行 Next 静态导出（`NEXT_EXPORT=1 next build`）并复制 `web/out` 到 `server/webui/dist`；
3. 用 `go build -tags embedui ... -X main.version=<version>` 编译最新后端 `artex.exe`；
4. 组装干净的 `payload/`（已被 `.gitignore` 忽略）到 `../payload` 同级的 **`repo/payload`**（供 `../payload/*` 的 `extraResources` 读取）：只取 `pgsql`（不含运行时数据目录）、`node`、`rea/node_modules`，`artex` 只含最新编译的 `artex.exe`、仓库最新 `skills/`、最新文档与运行脚本/示例配置；**绝不带入 `pgdata`、`pglog`、`config.json`、`jwt.key`、`data`、日志**；打包前硬性校验 MSVC 三个 DLL 与 REA `rea.mjs` 齐全，缺任一立即中止；
5. 调用本地缓存的 `electron-builder --win nsis --x64`（离线缓存 `ELECTRON_BUILDER_CACHE`），产出 `shell/dist/ARTEX-Endfield-Setup-<version>.exe` 与 `shell/dist/win-unpacked/ARTEX.exe`，并写出 `SHA256SUMS`；
6. 打包后自动断言：包内后端二进制与刚编译的 `artex.exe` SHA256 一致、`resources/scopesentry` 不含 `.env`/`data`、`resources/artex` 不含 `config.json`/`jwt.key`。

若 `shell/node_modules` 不存在，脚本会建立指向已有 `../build/shell/node_modules` 的目录 junction（同名 electron / electron-builder 版本）以便离线打包，也可自行 `npm install`。

- 图标：`build.win.signAndEditExecutable=false`，应用 exe 图标/版本由 `tools/after-pack.js` 用 `rcedit-x64.exe` 写入（找不到 rcedit 会**直接报错中止**，不会静默留下默认 Electron 图标）；NSIS 安装包/卸载器图标由 `build/icon.ico` 提供。窗口图标在 `app.asar` 内的 `icon.ico`。
- 安装包**不含** Ghidra / IDA（深度反编译由用户按需自备）；REA 运行时（`node.exe` + `rea-agents`）随 payload 分发；ScopeSentry compose 随包在 `resources/scopesentry`（`extraResources` 已配 `filter` 排除 `.env` 和 `data/`）。
- `extraResources` 的 `from` 相对**项目目录**解析，脚本已在打包后断言关键文件存在与体积来源正确，无需再靠手工检查。

## 文件

| 文件 | 作用 |
|---|---|
| `main.js` | 壳主进程：路径解析、启动预检、端口选择、PostgreSQL/后端监督、窗口与诊断页 |
| `preload.js` | 最小 IPC 桥：`shell.info / diagnose / openPath / retry / quit` |
| `diagnose.html` | 启动失败诊断页（自包含，无外部资源） |
| `splash.html` / `splash.css` / `splash.js` | 早期"独立开屏页"方案的遗留资源，当前流程未使用（保留备查） |
| `tools/after-pack.js` | 打包后处理：用 rcedit 写入图标/版本信息（缺失则抛错） |
| `tools/build-desktop.mjs` | 一键桌面构建编排（版本同步 + 前端 + 后端 + 干净 payload + NSIS 打包与防泄漏断言） |
| `build/` | 图标作者源：`build/icon.ico` 用于 exe/NSIS，`icon-1024.png` 为大图预览；窗口图标为 `shell/icon.ico` |

## payload 里的 MSVC 运行库（打包前必须有）

便携 PostgreSQL 依赖 `vcruntime140.dll` / `vcruntime140_1.dll` / `msvcp140.dll`。构建前把这三个文件放进 `../payload/pgsql/bin/`，它们会随 `extraResources` 进入 `resources\pgsql\bin` —— 这样干净 Windows 上也能直接启动数据库，不必让用户预装 VC++ Redistributable。（`build.files` 只列 `main.js / preload.js / diagnose.html / icon.ico`，payload 走 `extraResources`。）
