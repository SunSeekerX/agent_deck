# AgentDeck (`agent_deck`)

面向多 AI 编程智能体的原生桌面集合工作台，基于 **Go 1.27 + 在线发布版 MyGo (`v0.11.1`) 原生 GPU UI**（无 WebView2 运行时依赖）与 **本地五层高性能原生数据底座**（Otter v2 / FastCache + Turso Rust MVCC + CockroachDB Pebble v2 + DuckDB 2.0 LTS + Alibaba Zvec Proxima）构建，支持绿色免安装便携 ZIP 与 Windows NSIS 安装包双形态分发。

界面风格继承 `browser_launcher` 的长期盯屏护眼日夜双模式与键盘效率流，并融合 `MujicaUI` 的智能体/对话卡片设计理念；底层架构按集合工作台模块化设计，支持后续平滑扩展接入 **终端管理、SSH 主机、直连多模型对话、SFTP 文件传输**。

## 核心能力（V1 完整工作台）

1. **全格式 Agent 配置中心与智能重载 (`internal/registry` + `internal/formats`)**
   - 自动发现 **Windows 本机 + WSL 发行版**（`\\wsl.localhost\<distro>\home\<user>`）下 **24 种主流 AI Agent** 与任意自定义配置文件：
     - **第一梯队深度适配**：Claude Code、Codex CLI、Gemini CLI、Grok Build、OpenCode、Kiro、Cursor、Antigravity
     - **第二梯队自动发现与管理**：Claude Desktop、GitHub Copilot CLI、Cline、Roo Code、Hermes、Pi、Oh My Pi、Kimi Code、OpenClaw、WorkBuddy、CodeBuddy、ZCode、MiniMax Code、DeepSeek Harness、Aider、Goose
   - **可视化表单 + 语法高亮原始源码 (`mygo/ui/editor`) + 实时变更 Diff (`editor.DiffView`) + 历史快照一键回滚**。
   - **保注释局部补丁**：编辑 JSONC / TOML / `.env` 时严格保留原有注释、空行与无关插件/hooks。
   - **22 种内置供应商预设**：一键切换官方 / OpenRouter / DeepSeek / Kimi / 智谱 GLM / MiniMax / 硅基流动 / 火山方舟 / 阿里百炼 / Ollama / 本地网关。
   - **安全原子写与智能重载**：写入前强制语法校验、自动留存时间戳快照并采用临时文件原子替换；按各 Agent 真实能力执行热生效、终端恢复引导或显式确认的优雅重启，绝不盲杀运行中终端对话。

2. **文件占用诊断与一键解除 (`internal/filelock`)**
   - 纯 Go 调用 Windows 官方 **Restart Manager API (`rstrtmgr.dll`)** 与 `QueryFullProcessImageNameW`。
   - 当写入/回滚/删除配置文件遇到共享锁，或主动点击「检测占用」时，自动弹出占用诊断面板，精确列出每个占用进程的 **应用名、进程名、PID 与完整可执行路径**。
   - 内置系统关键进程与自身 PID 保护名单，支持按精确 PID 单独结束或「一键结束占用并重试」。

3. **多 Agent 统一对话历史中心 (`internal/sessions` + `internal/storage`)**
   - 并发扫描 Windows + WSL 全量会话，采用 **Turso Rust (MVCC)** 元数据主库 + **Otter v2 / FastCache / Pebble v2 (zstd)** 三级详情缓存 + **Alibaba Zvec Proxima + 原生 C SQLite FTS5 (`trigram` + CJK 2-gram)** RRF 混合检索，毫秒级精确中文子串与离线语义召回。
   - 严格对齐各官方 CLI 格式：Claude JSONL（含 tail 64KiB `relocated`/`custom-title`）、Codex rollout JSONL（含 `apply_patch` 与 `token_count`）、Gemini `.json/.jsonl`（含 `$rewindTo`/`$set` 回放）、Grok Build、OpenCode SQLite V1/V2 + legacy JSON、Kiro CLI/IDE、Cursor 3 类存储、Antigravity `brain` transcript 等。
   - 结构化对话阅读器：原生 GPU Markdown 渲染、可折叠思考链、工具调用卡片与 `+N -M` 文件 Diff 统计、Turn 轮次大纲、Token 用量、导出 Markdown 与一键终端恢复续聊。

4. **统一 MCP / Rules & Prompts / Skills 同步 (`internal/syncmgr`)**
   - 一键汇总导入各 Agent 既有 MCP 服务器，勾选 9 类 Agent 矩阵自动按原生 Schema（Claude/Cursor/Kiro/Gemini/Antigravity JSON、OpenCode JSONC、Codex/Grok TOML）同步写入。
   - 统一编辑与跨工具同步 `CLAUDE.md` / `AGENTS.md` / `GEMINI.md` / Kiro Steering / Cursor Rules / Antigravity Rules，以及 Skills 目录预览与跨 Agent 复制。

5. **官方协议对齐的本地路由与聚合代理网关 (`internal/gateway`)**
   - 支持 **Direct（直连）/ Routing（协议转换与故障切换）/ Aggregation（多模型统一 `/v1/models` 聚合）**。
   - 严格对齐 **Claude Messages**、**OpenAI Responses**、**OpenAI Chat**、**Google Gemini**、**xAI Grok Responses** 官方参数与流式 SSE 事件序列，支持全矩阵双向互转、429/5xx 自动优先级故障转移、3 次失败熔断与实时请求流水统计。

6. **「Win 优化」Windows 10/11 系统优化与安全精简 (`internal/wintweak`)**
   - 覆盖资源管理器、任务栏、隐私去广告、Copilot/Recall/Edge/更新大版本锁定、Win32 长路径/开发者模式/原生 `sudo`/MPO/卓越性能、UCPD 驱动解锁、AppX 预装清理、官方 WinGet 装机软件与 Dism++ 风格 WinSxS 空间回收。
   - 全部变更写前自动留存精确快照与永久 Baseline，支持与全局「更新记录」双向一键回退；用户态免管理员直写、系统级走 Windows 原生 UAC 单次提权；低版本系统自动置灰并清晰标注所需 Windows 版本。

## 集合工作台可扩展架构

为后续接入 **终端管理、SSH 主机、直连对话、SFTP** 预留清晰且零空壳的扩展接入点：
- `workbench.RegisterModule(ModuleDef)`：动态向导航轨「连接与工作台」分组与快捷键系统注册新模块。
- `workbench.SetTerminalOpener(TerminalOpener)`：后续内嵌终端模块可直接接管全部会话一键恢复与命令运行入口。
- `envscan.Environment`（`KindSSH`）与 `appcfg.RemoteTargetConfig`：统一本地、WSL 与远程 SSH 目标抽象。
- `storage.Hub`（统一五层高性能本地数据中枢）：
  - **发布目录规范**：根目录仅保留 `agent_deck.exe`（便携版含 `portable.flag`），外挂原生动态库统一收口于 `lib/`（`ghostty-vt.dll`、`zvec_c_api.dll`），静态外部资源位于 `resources/`。
  - **数据目录分层**：安装版落 `%APPDATA%\agent_deck`，便携版落 `.\data`，内部按 `config/`、`core/`、`kv/pebble/`、`analytics/`、`search/`、`snapshots/`、`backups/`、`logs/` 规范隔离。
  - **安全与升级体系**：`internal/secretvault` 统一用 Windows DPAPI 加密 SSH 与 OAuth 账号库；`internal/updater` 支持 GitHub Releases / 自定义清单检查更新、SHA256 强制校验、升级前自动全量备份与便携/安装双形态平滑重启升级。

## 快速开发与构建（Windows）

依赖：Windows Go `1.27.3+` + MinGW-w64 UCRT (`gcc`/`g++`，用于 `CGO_ENABLED=1` 静态编译 DuckDB 2.0 与 SQLite FTS5，不引入额外 MinGW DLL) + NSIS (`makensis.exe`，用于生成安装向导；在线自动拉取 `github.com/egoist/mygo v0.11.1`，无本地 `replace`，仓库根 `package.json` 仅作快捷命令清单，无需 `node_modules`）。

```powershell
pnpm native:libs      # 一键拉取并同步原生库至 app/lib/ (ghostty-vt.dll + zvec_c_api.dll)
pnpm demo             # 热重载演示模式（不触碰本机真实配置）
pnpm demo:dark        # 热重载深邃夜间演示模式
pnpm dev              # 热重载开发模式（自动隔离至 %APPDATA%\agent_deck_dev，关闭自动后台扫盘）
pnpm dev:real         # 热重载开发模式并显式挂载真实生产数据目录联调（界面标识 DEV · REAL）
pnpm test             # 运行全部包单元测试与无头 UI 交互测试
pnpm vet              # 运行 go vet 静态检查
pnpm icon:gen         # 重新生成 4x 超采样应用图标 PNG 与 Windows .syso
pnpm build            # 静态检查 + 测试 + 编译 Release 版 agent_deck.exe（含 objdump DLL 纯净校验）
pnpm package          # 双产物发布：绿色便携 ZIP + Windows NSIS 安装包 + SHA256SUMS + 更新清单
pnpm release          # 极限压缩打包 + 上传 RustFS (ossacc.itssx.com) + 自动保留最近 3 个版本
pnpm release:next     # 版本号 +1 后一键打包上传（网页与客户端自动更新，无需重发官网）
pnpm release:dry      # 发布流程安全演练（不写远端）
pnpm verify:ui        # Job Object 托管真机窗口日夜双模式截图验收
pnpm verify:snapshots # 生成全部页面离屏设计快照
```

## 站点与发布架构

- **官方网站**：`https://agentdeck.itssx.com`（`website/` 静态产物由 Jenkins 依据 `website/Jenkinsfile` 自动部署至 Nginx）
- **开源仓库**：`https://github.com/SunSeekerX/agent_deck`
- **版本分发与自动更新源**：`https://ossacc.itssx.com/releases/agent_deck/update-windows-amd64.json`（本地通过 `app/scripts/release_s3.mjs` 推送至 S3 兼容对象存储，自动建桶/配置只读策略与 CORS，并保留最近 3 个历史版本；本地上传端点与密钥存放在根目录 `.env.release.local` 并由 `.gitignore` 严格忽略）

发布与恢复：

- 发布、续传和历史清理共用远端执行权；第二个任务立即提示冲突并退出，不排队。对象存储必须正确支持 `If-None-Match`、`If-Match` 和 ETag，脚本会先验证这些能力。
- 发布失败后保留 `dist/` 原文件，执行 `npm run release:upload` 自动校验并复用已上传文件、补完根清单。同版本文件内容不同必须递增版本；旧参数 `--overwrite-incomplete` 仅兼容同内容续传，不再删除或覆盖文件。
- 根 `update-windows-amd64.json` 是发布提交点，包含当前两个包的 SHA256；根 `SHA256SUMS.txt` 是随后同步的副本。同步失败时，重试同一版本会补齐副本。
- 默认保留最近 3 个正式发布版本；更高版本的待恢复上传不计入历史名额。删除前将精确对象清单写入 `<prefix>/.release/state.json`，中途失败后，下次发布或 `node app/scripts/release_s3.mjs --prune-only` 会继续清理。不要手工删除这个状态文件。
- 正常失败会释放执行权。断电或进程被强制终止留下执行权时，脚本会输出持有者标识；确认原任务已经停止后，执行 `node app/scripts/release_s3.mjs --unlock <标识>` 解除，再重试原命令。执行权不按时间自动抢占，避免仍在执行的旧删除请求影响新发布；状态文件不记录主机地址、本地路径或凭据。

命令行参数：

```powershell
.\app\agent_deck.exe --version               # 输出当前语义化版本号与构建时间
.\app\agent_deck.exe --portable              # 便携模式（全部数据落于可执行文件旁 .\data\）
.\app\agent_deck.exe --real-data             # 开发模式下显式挂载真实生产数据目录联调
.\app\agent_deck.exe --data-dir D:\tmp\ad    # 指定自定义隔离数据目录
.\app\agent_deck.exe --demo                  # 演示模式
.\app\agent_deck.exe --demo --theme dark     # 深邃夜间演示模式
.\app\agent_deck.exe --module sessions       # 启动直达对话历史中心
.\app\agent_deck.exe --config D:\tmp\ad.toml # 指定隔离应用配置
```
