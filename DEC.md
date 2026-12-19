# 架构与产品决策记录 (DEC)

## 2026-12-03（北京时间）立项核心决策

1. **项目命名与位置**：定名为 `agent_deck`（展示名 **AgentDeck / 智能体控制台**），创建于 `D:\code\ssx\agent_deck`。
2. **UI 架构与组件路线**：采用纯 Go + 在线发布版 `github.com/egoist/mygo`（`v0.11.1`，禁止本地 `replace`）原生 GPU UI；继承 `browser_launcher` 的护眼冷雾纸白/曜石蓝灰日夜双模式与抽屉/快捷键交互理念；内置 `ui/editor` 与 `ui/markdown`；借鉴 `MujicaUI` 的 `agent`/`chat` 结构化卡片语义。
3. **集合工作台可扩展架构**：
   - 将应用按统一 **集合工作台（Unified Workbench）** 分层设计，所有能力作为独立业务域模块注册到工作台导航轨、快捷键与命令总线：
     - **V1 落地模块**：`agents`（Agent 配置与热重载）、`sessions`（全 Agent 对话历史与 FTS5 检索）、`mcp`（MCP 服务中心）、`rules`（Rules / Prompts / Skills 中心）、`gateway`（官方协议对齐本地路由/聚合代理网关）。
     - **V2+ 平滑扩展位**（统一接入点，零空壳代码）：`terminal`（内嵌终端多标签/分屏，复用 `TerminalOpener` 承接会话一键恢复）、`ssh`（SSH 主机与跳板管理，扩展 `envscan.Environment` 的 `Kind="ssh"` 远程目标）、`chat`（多模型直连对话，复用 `gateway` 协议客户端与 `sessions` 渲染块）、`sftp`（远程文件传输与编辑，复用 `ui/editor` 与 SSH 连接池）。
   - 存储层统一收口：应用配置走 `%APPDATA%\agent_deck\config.toml`（分节存储），索引/日志/历史走 `%APPDATA%\agent_deck\agent_deck.db`（带 `user_version` 迁移与域前缀表名），配置快照走 `%APPDATA%\agent_deck\snapshots\`。
4. **Agent 覆盖梯度与双环境**：
   - 第一梯队深度适配（8 大主力）：Claude Code、Codex CLI、Gemini CLI、Grok Build、OpenCode、Kiro、Cursor、Antigravity；
   - 第二梯队自动发现与配置/会话解析：Claude Desktop、GitHub Copilot CLI、Cline / Roo Code、Hermes、Pi / Oh My Pi、Kimi Code、OpenClaw、WorkBuddy / CodeBuddy / ZCode / MiniMax Code / DeepSeek Harness、Aider / Goose + 自定义配置文件入口；
   - 原生支持 Windows + WSL 双环境自动发现与标识。
5. **写入安全与智能重载策略**：写入前先做格式语法校验、自动在快照目录留档并采用临时文件原子替换，同时保留 JSONC/TOML/`.env` 原有注释与无关字段；保存后按各 Agent 真实能力执行热生效、终端恢复引导或桌面端显式优雅重启确认，绝不盲杀运行中终端对话。

## 2026-12-03（北京时间）v1 原生高性能数据底座与升级分发架构决策

1. **全新 v1 规范化数据目录树（推倒重来、零历史兼容包袱）**：
   - 路径解析优先级：`--data-dir` / `AGENT_DECK_HOME` > `--config` 所在目录 > 便携模式（EXE 同目录存在 `portable.flag` 或 `--portable` -> `<exe_dir>\data`）> 安装模式（`%APPDATA%\agent_deck`）。
   - 目录分层：
     - `meta.json`（应用版本、目录布局版本、各引擎 Schema 版本、运行模式）
     - `config/config.toml`（应用配置，原子写 + `.bak`）
     - `core/agent_deck.db`（Turso Rust MVCC 核心关系主库：`sessions_meta`、`ssh_*`、`oauth_accounts`、`change_logs`）
     - `kv/pebble/`（CockroachDB Pebble v2 LSM-Tree：zstd 压缩会话详情缓存、终端分页缓冲、网关抓包缓冲）
     - `analytics/metrics.duckdb` 与 `analytics/archive/*.parquet`（DuckDB 2.0 LTS 列存分析库与 ZSTD Parquet 冷归档）
     - `search/zvec/` 与 `search/fallback_fts.db`（Alibaba Zvec Proxima 混合检索索引与原生 C SQLite FTS5 `trigram` 精确子串倒排）
     - `snapshots/`（外部 Agent 配置文件快照与永不清理的 `baseline`）
     - `backups/`（版本升级前自动全量备份与用户手动备份）
     - `logs/`（运行与升级日志）
2. **原生重炮五层数据引擎选型**：
   - **热缓存层**：`Otter v2` + `FastCache`（进程内纳秒级无锁缓存 + 堆外零 GC 字节缓存）。
   - **核心关系事务层**：`Turso Rust (tursogo)` MVCC 模式（彻底消除单写者锁，支持多协程并发事务）。
   - **持久化高吞吐 KV 层**：`CockroachDB Pebble v2` + `zstd` 压缩。
   - **列存分析层**：`DuckDB 2.0 LTS`（承载网关全量流水、小时级预聚合、P50/P95 延迟统计、SSH 主机监控时序及 ZSTD Parquet 归档）。
   - **混合搜索层**：`Alibaba Zvec (zvec-go -tags purego + zvec_c_api.dll)` HNSW 向量 + BM25，与原生 C `SQLite FTS5 trigram` 通过 RRF 融合，彻底消灭中文全表 `LIKE` 扫盘；外部 Agent 原生 `.sqlite3` 改用原生 C `mattn/go-sqlite3`，移除 `modernc.org/sqlite`。
3. **凭据与审计统一收口加固**：
   - 提取共享加密层 `internal/secretvault`（Windows DPAPI / 非 Windows AES-256-GCM），统一保护 SSH 凭据与 OAuth 多账号库，淘汰明文 `oauth_accounts.json` 与散落 `changelog.jsonl`。
4. **双形态分发与完整软件升级体系**：
   - 统一构建产出「绿色免安装便携 ZIP（带 `portable.flag`、`ghostty-vt.dll`、`zvec_c_api.dll`）」与「Windows NSIS 安装包（默认 `$LOCALAPPDATA\Programs\AgentDeck` 免 UAC、保留用户数据覆盖升级、可选保留数据卸载）」，同步生成 `SHA256SUMS.txt` 与 `update-windows-amd64.json`。
   - 内置 `internal/updater` 支持 GitHub Releases / 自定义 Feed 检查更新、SHA256 强制校验、升级前自动触发 `backups/` 全量快照备份、按便携/安装模式自动无缝替换并重启。

## 2026-12-03（北京时间）原生终端与 Windows Terminal 混合联动决策

1. **原生内嵌终端引擎路线**：基于 MyGo 官方内置插件 `github.com/egoist/mygo/plugins/terminal`（Windows ConPTY + Ghostty `libghostty-vt` 动态库 + 原生 GPU UI），严格保持 `CGO_ENABLED=0` 与 `-tags mygo_nowebview` 零 WebView2 架构；拒绝跨进程 `SetParent` 硬嵌 `wt.exe` 窗口（避免原生 HWND 遮挡抽屉/弹窗与 XAML Islands 输入法/焦点缺陷）。
2. **垂直侧边栏会话工作区**：注册 `ModuleTerminal`（`Ctrl+9`）到工作台「连接与工作台」分组，提供可折叠且可调宽的垂直终端会话侧边栏（支持搜索、置顶、内联重命名、运行状态点与分屏数标识）、一键专注模式（收起/恢复主导航栏）、以及基于 `ui.SplitPercent` / `ui.SplitVerticalPercent` 的递归左右/上下分屏。
3. **Windows Terminal 配置自动同步与混合联动**：只读解析本机 Windows Terminal JSONC `settings.json`（自动展开 `%VAR%`、映射动态 PowerShell/WSL Profile、过滤隐藏项与 `wt.exe` 自循环）并合并 `envscan` 发现的 WSL 发行版；默认由内嵌原生终端接管全部会话一键恢复与命令运行入口，同时在侧栏、工具栏、会话详情与 Agent 抽屉保留随时一键弹出到外部 Windows Terminal（支持 `-w agent_deck` 复用专属窗口与分屏参数）的双向联动能力。
4. **交互与护眼视觉一致性**：引入 `github.com/egoist/mygo/locales/zh-Hans` 使终端内置右键菜单全程简体中文；默认沿用 Windows Terminal `Ctrl+C/V` 智能复制粘贴（支持截图粘贴给编码 Agent）并防止终端活跃时主窗口全局快捷键误抢占 `Ctrl+R/F/K` 与 `/`/`Esc`；终端配色默认自动跟随 AgentDeck 护眼日夜色板，同时支持实时切换 Ghostty 精选配色与等宽字体/字号。

## 2026-12-03（北京时间）支持的 Agent 链接直显、环境管理与分层网络诊断决策

1. **「支持的 Agent」链接与安装联动**：在 `registry` 中补充 31 款主流 Agent 的官方安装规格与前置依赖（`InstallSpec` / `ToolRequirement` / `DocsURL`）；卡片直接明文展示可点击的官网 URL、开源仓库 URL、推荐安装命令预览（均带一键复制），并内嵌实时官网可达性延迟徽章与「安装检查」直达入口。
2. **独立「环境与诊断」分组（`ModuleEnv` + `ModuleNetwork`）**：
   - **环境管理 (`internal/envmgr`，`Ctrl+Shift+E`)**：支持 Windows 本机与 WSL 发行版切换扫描（Windows 零黑框并发探测 + WSL 单进程有界脚本探测），覆盖 Node.js / npm / pnpm / bun / Python / uv / pipx / Git / Git Bash / Go / Rust / WinGet / Scoop / Choco 及全部 Agent CLI；内置目标 Agent 安装前体检（如 Windows 安装 Codex CLI 自动核验 Node.js >= 20 / npm / WinGet），安装/补依赖通过内嵌原生终端执行可见输出；提供 npm 镜像源一键切换、终端代理注入脚本，以及带快照备份与 `WM_SETTINGCHANGE` 广播的 Windows 用户 PATH 安全追加。
   - **网络检查 (`internal/netcheck`，`Ctrl+Shift+N`)**：采用 `httptrace.ClientTrace` 精确测量 DNS / TCP / TLS / HTTP 首字节耗时，支持自动代理（含 Windows 注册表代理）、强制直连及自定义 HTTP/HTTPS/SOCKS5 代理；按中国大陆、国际互联网、包源镜像、AI 模型 API 与全部 31 款 Agent 官网分层并发检测（同 URL 去重），并在应用冷启动时后台静默运行一次全量探测，结果实时共享给状态栏与「支持的 Agent」页。
   - **多线程带宽测速与双测对比（集成于「网络检查」双子页签）**：在 `internal/netcheck/speedtest.go` 实现纯 Go 多线程测速引擎，内置 Cloudflare 全球边缘（延迟/抖动 + 多线程上下行 + 机房识别）、国内高速镜像（腾讯云/华为云/清华 TUNA/阿里云 BGP 下行）与自定义 URL，支持「轻量省流 / 标准均衡 / 千兆压测」三档并发与流量保护、原生 GPU 实时速率波形图与一键「直连 vs 代理」双轮对比；测速历史无缝接入五层存储中枢的 DuckDB 2.0 LTS 列存分析库（`network_speed_records`）。

## 2026-12-04（北京时间）Dev/Prod 双环境隔离、低占盘分级正文索引与启动懒加载决策

1. **Dev/Prod 双环境与数据完全隔离**：
   - 开发模式（`mygo dev` / `go run` / `MYGO_ENV=development`）默认落盘至独立数据目录 `%APPDATA%\agent_deck_dev`（`DataModeDev`），与生产 `%APPDATA%\agent_deck` 物理隔离；窗口标题、托盘提示、侧栏品牌区与状态栏均清晰展示 `[DEV]` 标识。
   - 开发模式默认关闭启动自动后台正文索引、启动自动 CLI 环境体检、启动自动网络全量探测、自动检查更新与全局热键，杜绝热重载反复扫盘；同时提供 `pnpm dev:real`（`--real-data` / `AGENT_DECK_USE_REAL_DATA=1`，界面醒目标识 `DEV · REAL`）按需挂接真实生产数据联调。
2. **智能分级正文索引与 20 MB 单文件首尾采样**：
   - 混合检索引擎升级为 V2 轻量结构：原生 C SQLite FTS5 采用 `content='', contentless_delete=1` + `rowid = doc_id` 实现 O(1) 删改（彻底消除 `DELETE WHERE doc_key = ?` 的 $O(N^2)$ 全表扫与原文冗余副本），`search_fts_tokens` 使用有序去重词项与 `detail=none`，`Alibaba Zvec` 专注 128 维 Proxima HNSW 语义向量与标量过滤，单批统一事务落盘。
   - 生产态启动仅自动索引 **最近 30 天（上限 200 条）** 活跃会话；自动索引时，单个会话文件超过 **20 MB** 通过 `ReadAt` 仅随机采样首尾各 **256 KB** 窗口抽取高密度对话文本（过滤 base64 二进制噪音），避免巨型日志读爆磁盘；在「对话历史中心」与「设置 -> 存储中枢」提供一键「补全全量索引」/「暂停」按钮与实时进度反馈。
3. **启动零无谓扫盘与缓存闭环**：
   - 环境管理 CLI 体检改为首次切入「环境管理」模块时按需懒加载（启动阶段 0 外部 CLI 版本探测子进程）；
   - 补齐 `hermes` 多会话 SQLite (`sqlite:<dbPath>:<id>`) 的 `scanCache` 多源路径解析，并将 Codex `session_index.jsonl` 读取移至缓存未命中后惰性加载，确保二次启动全量会话扫描严格走 `os.Stat` 增量缓存。

## 2026-12-04（北京时间）「Win 优化」Windows 10/11 系统优化与安全精简模块决策

1. **模块命名与低版本自适应体验**：挂入工作台「环境与诊断 (`GroupTools`)」分组，侧栏命名 **「Win 优化 (`ModuleWinTweak`，`Ctrl+Shift+W`)」**，同时兼容 Windows 10（含 Win10 IoT Enterprise LTSC 2021）与 Windows 11（22H2/23H2/24H2/25H2）；每项调优内置 `MinBuild` 声明，在低版本系统上自动排至分组末尾、整卡置灰不可点击并明确标注所需版本（如「需 Windows 11」「需 Windows 11 24H2+」），批量预设自动跳过不兼容项。
2. **吸收 V1.12 与开源生态共识的声明式调优 + Dism++ 风格空间回收 (`internal/wintweak`)**：
   - 完整对标《Windows11轻松设置 V1.12 正式版》（含 24H2/25H2/Win10 下放的 **UCPD 驱动与 `UCPD velocity` 自愈任务禁用/恢复**），并吸收 `WinUtil`、`Sophia Script`、`Win11Debloat`、`privacy.sexy` 与社区避坑共识：
     - 新增开发者刚需项（Win32 长路径支持、开发者模式、Win11 原生 `sudo` 内联、任务栏右键结束任务、关闭 Recall/Copilot/必应搜索/Edge 启动增强/遥测计划任务/外设厂商应用自动安装/MPO 闪屏修复/卓越性能电源计划）；
     - 拒绝破坏性杀软外挂（不内置 `MinSudo` 强改 `MsMpEng.exe`，Defender 采用只读安全态势面板 + 一键直达官方安全中心），锁定保护 Microsoft Store 防误卸，常用软件全部改用官方 WinGet ID 并在内置终端透明执行；
     - 集成 Dism++ 风格安全空间回收（`DISM /StartComponentCleanup`、`/ResetBase`、`DISM /RestoreHealth` + `sfc /scannow`、系统可选功能巡检与低频旧组件精简、`cleanmgr`）。
3. **写前快照 + 永久 Baseline + 按需 UAC 提权 + 即时 Loading 反馈**：
   - 每次修改注册表或系统服务前均强制留档精确快照与永不裁剪的 `baseline`，写入 `appcfg.ChangeRecord`（`Category: "wintweak"`）并注册 `appcfg.RegisterRollbackHandler("win_tweak_snapshot", ...)`，支持在「Win 优化」与全局「更新记录」双向一键回退；
   - `HKCU` 用户态直写免管理员，系统级 `HKLM`/服务项在非管理员态下通过原生 Windows UAC (`ShellExecuteExW("runas")`) 单次批处理提权执行；点击任何扫描、应用、回退或维护按钮均即时展示顶部 60fps 动态进度条与卡片级「应用中.../回退中...」加载状态。

## 2026-12-04（北京时间）环境管理 V2：原生版本管理器薄壳与 Windows 环境变量全能工作台决策

1. **原生版本管理器优先原则（少接管、不造重复轮子）**：
   - 当本机已安装官方/主流版本管理器时，AgentDeck 作为可视化「点点点」控制外壳直接委派给原生工具而非另建托管副本：
     - **Node.js (`nvm-windows` / `fnm`)**：版本清单走 `nvm ls`，可下载列表走 `nvm ls available`，安装走 `nvm install <ver>`，切换走 `nvm use <ver>`（按需 UAC 提权），卸载走 `nvm uninstall <ver>`；
     - **Python (`uv` / `pyenv` / Official)**：可下载列表走 `uv python list`，安装走 `uv python install <ver>`（或 `winget`），切换多个已装 Python 通过成对置顶 `PythonXX` 与 `PythonXX\Scripts` 的 User PATH 顺序零侵入实现；
     - **Rust (`rustup`)**：列出走 `rustup toolchain list -v`，切换走 `rustup default`，安装/更新/卸载走 `rustup toolchain install` / `rustup update` / `rustup toolchain uninstall`；
     - **Java / Go / PHP / .NET / Swift / C++ / Android / Bun**：自动深度发现本地全部 JDK（零子进程读取 `release`）、XAMPP/系统 PHP 兄弟目录、`.NET SDK`、`Swift Toolchains`、`MinGW/LLVM/CMake`、`Android SDK` 与 `config.toml` 自定义扫描目录；JDK/Go/PHP 切换智能识别 Machine vs User 作用域联动更新 `JAVA_HOME`/`GOROOT` 与 `%JAVA_HOME%\bin` 等 PATH 引用，安装优先走原生 `winget` / `go install golang.org/dl/go<ver>@latest`，仅无原生管理器时退化到内置 HTTP 直下解压。
2. **Windows 环境变量与 PATH 完整管理 + 广播与进程热刷新**：
   - 纯 Go 零子进程读取 `HKCU\Environment` 与 `HKLM\...\Environment`，支持敏感密钥默认脱敏（可点击明文）、路径存在性标注、变量增删改、PATH 逐条置顶/上移/下移/增删、一键清理失效与重复 PATH 条目、以及基于合并 PATH 顺序的命令遮蔽冲突诊断 (`where`)。
   - 每次写入强制留档 `.envsnap.json` 快照并注册 `appcfg.RegisterRollbackHandler("win_env_snapshot", ...)`，系统级 (`HKLM`) 变更支持非管理员自动弹出原生 Windows UAC 提权执行；提供一键「刷新环境变量」，同时执行 `WM_SETTINGCHANGE("Environment")` 系统广播与当前 AgentDeck 进程环境块热同步（新开内置终端即刻生效，并提供已开外部 PowerShell 同步命令）。
3. **多生态镜像源统一收口**：在原有 npm 镜像与代理脚本之上，扩展 `Go (GOPROXY)`、`Python pip`、`uv (UV_DEFAULT_INDEX)` 与 `Rust (RUSTUP_DIST_SERVER)` 一键探测与切换。
4. **环境管理 V3 扩展闭环（生态缓存、项目绑定、WSL 原生管理器与 Node LTS 自动检出）**：
   - **独立「缓存与项目」页签 (`envTab == 5`)**：顶栏保持清晰层级（多版本 / 环境变量 / 缓存与项目 / 工具链 / 镜像 / 安装体检），内部双子页签承载各生态缓存空间清理与项目版本绑定，并持久化最近扫描项目列表至 `config.toml`（`env_project_dirs`）；
   - **生态全局缓存统计与原生清理 (`envmgr/cache_mgr.go`)**：切入页签时按需并发有界统计 `npm` / `pnpm` / `Yarn` / `Bun` / `Go Build & Mod` / `uv` / `pip` / `Cargo` / `Composer` / `NuGet` / `Gradle` 真实目录体积（自动读取自定义环境变量与 CLI 真实缓存路径，兼容 Windows 与 WSL）；清理前强制弹窗预览路径、体积与原生命令，优先执行原生 CLI 清理命令；
   - **项目级版本绑定双向工作流 (`envmgr/project_pin.go`)**：自动识别 `.nvmrc`、`.node-version`、`.python-version`、`.java-version`、`global.json`、`rust-toolchain.toml`、`.tool-versions`、`mise.toml` 及只读识别 `go.mod` / `package.json (engines.node)`，高亮对比本机当前版本并支持一键「切换本机对齐」；支持多选标准格式一键生成/更新，写入前强制快照备份并原子替换（保留 `global.json` / `rust-toolchain.toml` / `.tool-versions` / `mise.toml` 既有配置）；
   - **WSL 原生版本管理器读写联动 (`envmgr/wsl_runtimes.go` + `wsl_script.go`)**：单进程扩展探测 WSL 内 `nvm` / `fnm` / `rustup` / `uv` / `pyenv` 多版本及环境变量/PATH，支持可视化切换默认版本（`nvm alias default` / `fnm default` / `rustup default` / `pyenv global`）、安装与卸载，严禁静默改写 `~/.bashrc`/`~/.zshrc`；
   - **Node.js 全量 LTS 检出与首次选中自动拉取 (`envmgr/downloader.go`)**：并发合并 `nvm ls available` 与官方/`npmmirror` `index.json`，展示完整活跃/维护 LTS 线（含代号、发布日期与 LTS 筛选），全部直接绑定 `nvm install <ver>`，并在首次选中语言运行时自动加载远程列表无需手工点刷新；同步实现流式 HTTP 拉取/下载的实时执行命令、已接收字节、智能 `KB/s ~ MB/s` 网速与 ETA 遥测。
   - **全能开发者「工具商店」(`envTab == 6`，`envmgr/dev_store*.go` + `workbench/view_env_store.go`)**：收录面向全栈/AI/云原生/移动端/系统开发者的 8 大分类 66 款精选软件与工具链（语言与版本管理、包管理与构建、编辑器与 IDE、Git 与终端效率、数据库与 API、容器与云原生、移动桌面与底层编译、AI 编码与效率软件）及 5 套一键装机场景套装；Windows 侧零子进程扫描卸载注册表 + 复用已探测运行时/CLI 实现毫秒级已装识别，WSL 侧单进程批量探测；每张卡片完整覆盖「安装 / 切换版本（直达多版本页签）/ 更新 / 卸载（强制确认）/ 清理（联动缓存清理或原生命令，强制确认）」，并提供手动一键「检查可更新版本」（`winget upgrade` / WSL `apt list --upgradable`）及克制柔和的 60fps 左侧导航与内容区动态 Loading 指示。
   - **多版本与工具链双向联动 + 多生态「全局包管理」（`VersionsSubTab == 3`，`envmgr/global_pkgs.go` + `workbench/view_env_global_pkgs.go`）**：选中开发语言时概览卡直显关联包管理器与工具链芯片（如 Node.js 直显 `npm / pnpm / Yarn / nvm` 实时版本，一键直达全局包管理或商店补装），「运行时与工具链扫描」每行双向提供「管理多版本」「管理全局包」直跳入口；全局包管理统一覆盖 `npm (-g)`、`pnpm (-g)`、`pip`、`uv tool`、`Cargo`，支持全量检查新版本、每行独立勾选与目标版本编辑、「选版本」实时拉取 `dist-tags` 与历史版本点选、一键「全部更新到最新」以及按各包目标版本精准拼装批量原生命令（自动对 `@scope/pkg` 加单引号防 PowerShell splatting）后预览确认执行。

## 2026-12-04（北京时间）开发态可观测性、网络调试面板与 Dev 进程身份决策

1. **命名与协作规范落地**：所有自建文件夹与文件名统一采用小写下划线 `_` 连接、禁用连字符 `-`（便于鼠标双击整体选中复制；仅第三方框架或标准强制约定的路径/文件名如 MyGo 自动查找的 `icon-dev.png`、`zh-Hans` 除外）；凡涉及架构/交互/命名等需用户拍板的分支，统一通过选择器提供带推荐项的最佳实践方案供决策。
2. **开发版进程名与 DEV 角标图标区分**：
   - 新增 `app/mygo.json`（`name: "AgentDeck"`、`slug: "agentdeck"`、`identifier: "com.ssx.agentdeck"`、`icon: "assets/icon.png"`），配合 `cmd/genicon` 生成带高对比度琥珀橙 `DEV` 徽章的 `assets/icon-dev.png` 与 `assets/tray_icon_dev.png`；
   - 取消 `app/rsrc_windows_amd64.syso` 常驻提交，改为由 `app/scripts/build.ps1` 构建正式版时临时生成含 `RT_VERSION`（`FileDescription = "AgentDeck"`）的资源文件并在 `finally` 中自动清理，确保 `mygo dev` 自动产出 `AgentDeck Dev.exe`（任务管理器清晰显示 `AgentDeck Dev` + `DEV` 图标，与正式版 `AgentDeck` 100% 区分）。
3. **开发态原生 Inspector 默认展开 + 底部可调高 DevTools 网络调试面板 (`internal/devnet`)**：
   - 开发态（`DevMode` 且未带 `mygo_noinspector`）启动窗口首次展示后自动展开 MyGo 原生 UI Inspector（支持 `AGENT_DECK_NO_INSPECTOR=1` 临时跳过）；
   - 新增 `internal/devnet` 开发态全应用 HTTP 捕获总线（条件编译：`//go:build !mygo_noinspector`，正式版直接编译为零开销空壳），统一拦截 `gateway`、`netcheck`、`speedtest`（测速大包仅记录元数据与耗时）、`updater` 及 `http.DefaultTransport`；
   - 采集 `httptrace` 分段 Timing（DNS / TCP / TLS / TTFB / 传输）、64KB 有界请求/响应体预览（流式 SSE 透明 tee 不阻塞）、敏感头（`Authorization` / `x-api-key` / `Cookie` 等）默认脱敏；
   - 在工作台主内容区下方挂载原生可拖拽调高停靠面板（`Ctrl+Shift+L` + 顶栏 Dev 实时请求数/异常数徽标），与右侧 MyGo Inspector 错开同屏对照，支持实时过滤、分段瀑布条、JSON 格式化预览、一键「复制给 AI（Markdown 诊断包）」、一键「复制 cURL」与一键「重放（Replay）」。

## 设置保存失败时的退出行为

退出时若最新设置保存失败，保留应用和未保存设置，允许重试保存、导出当前设置，或经明确确认放弃未保存修改后退出；重试始终经过同一最新版本保存队列。

保存错误提示只展示当前仍未解决的最新失败，待派发通知最多保留一条；新保存、恢复成功或明确放弃后不补发旧提示，UI 显示前再次核验保存序号，每次明确保存仍独立返回其真实结果。

退出时网关先等待在途请求自然完成，宽限期为 5 秒；超时取消剩余请求并记录取消原因，等待请求处理与全部日志落盘完成后再关闭存储和退出。

## 正文索引覆盖范围

自动索引限于近期会话并允许首尾采样；用户手动补全时读取完整正文，采样状态与完整索引状态分开记录，已采样的大文件仍须进入手动补全队列，所有正文最终可搜索。

## 2026-12-04（北京时间）多 Agent 并发终端指挥塔（Terminal Commander）决策

1. **产品定位与明确排除项**：面向「拆分需求 -> 并发起多个次抛 WSL Agent（`agy`/Claude/Codex/Gemini/OpenCode）-> 并行跑多个 Win PowerShell 常驻开发服务 -> 配合 VS Code 浏览代码」的真实日常研发流，升级原生终端模块为多 Agent 并发指挥塔；**明确不引入 `tmux` 后台保活**，保持次抛会话轻量简洁。
2. **项目分组侧边栏 + 混合底部服务抽屉（A1 最佳实践）**：
   - `termkit/workspaces.go` 持久化项目分组（`terminal_workspaces.json`）与常驻服务模板，内置 Windows 与 WSL 路径双向映射（`D:\code\...` <-> `/mnt/d/code/...`），项目默认 Agent 环境自动优先 WSL、常驻服务环境自动优先 Windows PowerShell；
   - 左侧垂直侧边栏按项目分组展示并发 Agent 对话与紧凑服务状态灯（启/停/重启），点击任一服务即在主画布下方展开可拖拽调高的 **底部可折叠服务抽屉（`Ctrl+\``）**，不打断上方 WSL Agent 对话；`ServiceSessions` 与 Agent `Sessions` 彻底隔离，严格保证任一帧内单个 `terminal.Terminal` 仅由唯一 `terminal.View` 渲染。
3. **状态雷达 + 2×2 监工网格（A2 最佳实践）**：
   - 结合 `OnTitle`（原生解析 `agy` 等 CLI 的 Braille spinner `Working` 与 `Ready` 标题）、`OnBell` / `OnNotify`、退出码与 2 秒后台尾部输出哈希静默探测，自动在侧栏顶部提醒条与全局底部状态栏点亮琥珀色「待处理」状态，支持全局 `Alt+N` 一键跳转到下一个等你处理的对话；
   - 新增「单屏 / 2×2 监工网格」（`Alt+G`）同屏监看最多 4 个并发 Agent，支持网格内一键放大到单屏专注操作、归档或移出网格，彻底取代桌面层叠错角窗口。
4. **3 秒速启单个任务 + 一键批量拆需求（A3 最佳实践）**：
   - 统一任务启动弹窗（`Ctrl+Shift+B` 直达批量模式）支持单个速启（项目 + Agent 预设 + 运行环境 + 可选短标题，Enter 直启）与多行子需求批量解析（自动剥离 `1.` / `- ` / `[ ]` 前缀），可一键并发启动 N 条命名对话并自动切入 2×2 监工网格。
5. **VS Code 深度联动 + 次抛对话轻量归档（A4 最佳实践）**：
   - 新增 `registry/vscode*.go`，支持一键在 VS Code 中打开项目/目录（自动识别本地盘符与 `code --remote wsl+<distro>`），终端内 `Ctrl+左键` 点击带行号/列号路径（`file:line:col` / `file(line,col)` / `file#L12C3`）默认优先跳转到 VS Code 精确行号（可在终端外观抽屉交互页签关闭并回退资源管理器）；
   - 关闭或完成次抛对话时自动提取清洗后的文本快照持久化至 `terminal_archives.json`（最多 200 条），挂载于侧栏底部可折叠「最近归档」区，支持关键词搜索、快照弹窗回看/复制与原目录一键重新启动。
6. **全量 16 语言 `i18n` 与真机验证闭环**：词条纳入 `i18n/catalogs/<lang>.json` 覆盖 16 种语言并零裸写中文通过 `TestWorkbenchASTNoHardcodedCJKInViews`；经真实 Windows ConPTY 冒烟测试、5 张 2x 离屏截图与真机 `agent_deck.exe` 实测确认渲染无错位、退出零子进程残留（`leakedChildren=0`）。

## 2026-12-04（北京时间）全链路 16 语国际化（含 RTL）、各国国民圆润字体与 NSIS 多语言决策

1. **双层融合架构（MyGo 原生底座 + 单文件扁平 `internal/i18n` 引擎）**：
   - 底层复用 `github.com/egoist/mygo v0.11.1` 的 `App.SetLanguages` / `App.SetLocale` / `App.OnLocaleChanged` / `mygo/locales/{zh-Hans,zh-Hant,ja}` 与 `mygo/i18n`（CLDR 复数与相对时间），同时通过 `i18n/mygo_overrides/*.json` 注册其余 12 语的 `mygo.<key>` 框架内置控件翻译，使代码编辑器/终端右键菜单、查找替换栏与系统对话框在全部 16 语下原生本地化；
   - 启动阶段在非 Demo 模式下先调用 `mygo.App.SetPath(mygo.PathUserData, layout.Root)`，以 `config.toml` 的 `language` 字段为唯一配置真源（SSOT），彻底避免 `SetLocale` 污染宿主 `%APPDATA%` 破坏便携模式与多实例隔离；
   - 业务词条参照 `llysc` 最佳实践收敛为 `//go:embed catalogs/*.json` 的 **16 份单语言扁平 JSON 文件**（从 512 份分片合并为 16 份，大幅减少文件数），全部词条键统一采用 `t_` 前缀 + 小写下划线扁平命名（正则 `^t_[a-z0-9_]+$`，复数后缀 `key_<category>`，如 `t_agents_showing_count_one`），便于全局 `t_` 检索、双击整体选中键名与跨语对照，并辅以 `atomic.Pointer[Bundle]` 无锁 O(1) 热路径查询、动态 ID 连字符兜底转换、命名占位符 `{param}` 与 `LocalizedError`（支持 `errors.Is`/`errors.As`）。
2. **极限全量 16 语覆盖与默认策略**：
   - 全量内置 16 种主流开发语言（`zh-Hans`, `en`, `zh-Hant`, `ja`, `ko`, `de`, `fr`, `es`, `pt-BR`, `ru`, `it`, `pl`, `vi`, `id`, `tr`, `ar`），设置面板以母语自称（`NativeName`）一键无重启热切换（同步更新窗口标题、系统托盘菜单与 Tooltip、字体栈、Demo 数据与视图重绘），支持 CLI `--lang` 与 `AGENT_DECK_LANG` 覆盖；
   - 默认策略：`language = "auto"`（首次启动跟随系统语言）+ `timezone = "local"`（跟随系统本地时区，设置支持切 `local` / `Asia/Shanghai` / `UTC`，全面解除 24 处硬编码北京时间）；
   - **地域自适应排序**：简/繁中保持中国大陆网络节点与国内 npm 镜像靠前；海外 14 语自动将 `Global Internet` / `AI Model APIs` / `Agent Websites` 与 `npm Official` 置顶、`China Mainland` 置底。
3. **阿拉伯语 RTL 镜像布局 + 各国圆润与国民字体栈**：
   - 动态切换 `root.Lang(locale)` 与 `root.Direction(ui.LeftToRight / ui.RightToLeft)`，右侧抽屉、侧栏滑入与分隔线全面迁移至逻辑边（`End`/`MarginStart`/`BorderEndWidth`/`PaddingStart`），同时保留顶栏物理 `bar.Right` 避让 Windows 原生窗口按钮，并对代码编辑器、终端画布、路径、命令、URL、API Key、Diff、隧道地址显式锁死 `.Direction(ui.LeftToRight)`；
   - 内嵌开源 OFL 1.1 可变圆润字体 `Nunito-Variable.ttf`（271 KB）与 `Rubik-Variable.ttf`（352 KB，总计仅 623 KB / 安装包约 +310 KB）并通过 `ui.RegisterFont` 注册为 `AgentDeck Nunito` / `AgentDeck Rubik`，使 12 种欧美/俄/越/土/阿拉伯语在任意纯净 Windows 上开箱即享圆润渲染；简/繁/日/韩全部置顶各国国民圆润与现代字体栈（粉圓/源泉圓體、M PLUS Rounded 1c/BIZ UDPGothic、NanumSquareRound/Pretendard）并保留 CJK 防缺字回退。
4. **全链路收口与四层自动化守卫**：
   - 协议网关 (`internal/gateway`) 下游 HTTP JSON 错误统一规范为标准英文；`netcheck.ProbeResult` 新增 `ErrorCode`、`appcfg.ChangeRecord` 新增 `ActionCode`（向下兼容历史中文库记录）；`sessions.ExportMarkdown` 与 `netcheck.FormatReport` 跟随当前语言导出；
   - `app/scripts/installer.nsi` 升级为 UTF-8 BOM + 16 语 MUI2 `LangString` + 自动读取 Windows UI 语言（`GetUserDefaultUILanguage`），快捷方式名统一为语言无关的 `AgentDeck.lnk` 防跨语言卸载残留，并经本机 `makensis.exe` 实测 0 error 0 warning 通过；
   - 纳入 `go test` 强制守卫：`TestCatalogIntegrityAll16Locales`（校验 `catalogs/` 严格仅有 16 份单语言 JSON 文件、每语 4,588 Keys 全部符合 `^t_[a-z0-9_]+$`、零缺漏、零占位符失配、零非法 CJK 泄漏）、`TestTnUnderscorePluralAndHyphenFallback`、`TestWorkbenchASTNoHardcodedCJKInViews`（Go AST 防裸中文回潮）、`TestWorkbenchMultiLanguageHotSwitchAndRTL`（16 语全模块热切与 RTL 回归）以及 `TestCaptureMultiLangDesignSnapshots`（10 张 2x 多语言离屏视觉验收图）。

## 2026-12-04（北京时间）「空间分析 (`ModuleDisk`)」Windows NTFS MFT + WSL 原生极速占用分析与软件归属引擎决策

1. **模块定位与无热力图纯列表体验**：挂入工作台「环境与诊断 (`GroupTools`)」分组，侧栏命名 **「空间分析 (`ModuleDisk`，`Ctrl+Shift+U`)」**；严格不做热力图/Treemap，专注高密度虚拟滚动 **树形列表（默认按物理占用降序）**，顶部提供「目录树列表 / 大文件 Top 榜 / 按软件归属 / 疑似卸载残留」四视图切换、安全等级与 `>100 MB` 快速筛选、面包屑目录钻取，底部选中操作条全部使用带文字标签按钮。
2. **双环境极致性能架构（`internal/disklens` + `cmd/diskscan_wsl`）**：
   - **紧凑零 GC Arena 树**：采用 56 字节无指针 `Node` 数组 + 连续 `NameBuf` 字节池存放目录树，百万节点几乎零 Go GC 扫描开销，支持删除后 O(depth) 原地瞬时扣减无需全盘重扫；
   - **Windows 双引擎 + 按需提权子进程**：管理员态或经「NTFS 极速扫描 (UAC)」按需拉起自身 exe（`--internal-mft-scan --mft-target ... --mft-pipe ...`，主进程保持普通权限不影响拖拽）直读 NTFS 卷 `$MFT`（4 MB 顺序块读、支持碎片化 Data Runs 与 `$ATTRIBUTE_LIST`、硬链接去重、WOF CompactOS 命名流真实分配、排除 `$BadClus` 虚拟流，真机实测 300 GB 卷 185 万文件耗时 **1.95 秒**、物理占用与卷已用吻合度 99.6%）；免提权或非 NTFS 卷平滑走多核 `FindFirstFileExW(LARGE_FETCH + FindExInfoBasic)` 并发遍历；
   - **WSL 原生静态 Helper + `ext4.vhdx` 膨胀诊断**：规避慢速 9P `\\wsl.localhost`，内嵌 Zstd 压缩的静态 Linux `amd64` 扫描器（`cmd/diskscan_wsl`，753 KB，基于 `unix.Getdents` + `unix.Statx` 并发 + `dev+ino` 硬链接去重 + 默认跳过 `/proc`/`/sys`/`/mnt/*`，真机实测 Ubuntu 37.6 万文件耗时 **0.24 秒**），并自动关联注册表 `Lxss` 下 `ext4.vhdx` 物理大小检测可回收膨胀空间，提供 `wsl --shutdown` + `Optimize-VHD`/`diskpart` 一键复制/终端执行引导。
3. **四层软件归属识别、三梯队图标与在线 JSON 规则下发体系**：
   - 融合「内置基线 `rules_builtin.json`（60 款高频软件、86 条 Windows/WSL 规则）+ AgentDeck 31 款 AI Agent 注册表动态规则 + 在线规则同步层（支持 `manifest.json` + `.json`/`.json.zst`、ETag 304 增量与 SHA256 校验，协议见 `internal/disklens/rules_schema.md`）+ 用户自定义标记（`rules/disk_rules_user.json`，可导出标准 JSON 投稿）+ Windows 卸载注册表/AppX 实时指纹关联与疑似卸载残留识别」；
   - 三梯队图标呈现：优先渲染官方 AI 品牌/内置高频软件矢量图标，未命中时对本机已安装软件按需懒提取 `.exe`/`.ico` 真实图标（纯 Go `ExtractIconExW`/`GetDIBits` 有界缓存、零 CGO 与零 GDI 句柄泄漏），最后回退语义分类图标；
   - 防误删护栏：硬锁保护 `C:\Windows` / `WinSxS` / `C:\Users\<user>` / WSL `/usr` `/etc` `/home/<user>` 等系统关键路径，Windows 默认优先移入回收站（`SHFileOperationW` `FOF_ALLOWUNDO`）且占用失败自动联动 `filelock` 进程解锁弹窗，全部文案纳入 16 语 `i18n` 与 AST/多语回归守卫。
4. **二期深度提速、左栏双模式文件管理与 Windows 原生 Shell 右键菜单演进**：
   - **MFT 引擎与全链路 2.6×~10× 提速**：将 `$MFT` 读取升级为 4~6 路并发 `FILE_FLAG_NO_BUFFERING`（4 KB 页对齐）QD4 直读 + 零锁分片解析 + `$BITMAP` 空洞块跳过；Record 0 改由 `FSCTL_GET_NTFS_FILE_RECORD` 从内核 MFT 缓存亚毫秒直取（消除首次裸卷缓冲读触发的 ~500 ms 全卷 `CcFlushCache` 停顿）；`Finalize()` 拓扑逆序 O(N) 汇总 + 多核零锁并行目录子项排序；提权 Named Pipe IPC 引入 `wireFrameArenaBulk` 零序列化整块传输（2 MB 管道缓冲，消除 300 万次逐节点编解码与二次 `Finalize`，IPC 提速 **10.4×**）；软件归属引擎重构为真前缀树（Segment Prefix Trie）+ 零堆分配字节查表（归属提速 **8.6×**）。真机实测 `C:\`（317 万节点 / 439 GB / 3.03 GB `$MFT`）端到端从 ~6.2s 降至 **~2.35s**，`X:\`（185 万节点）仅 **1.07s**。
   - **左侧垂直盘符菜单 + 双模式无缝融合**：移除顶部横排盘符条与占高的 4 枚 KPI 大卡，改由左侧 198 px 垂直菜单分组展示 Windows 磁盘 / WSL 发行版 / 自定义目录（独立缓存各盘分析树，切盘秒回）+ 28 px 极简内联汇总条；点击尚未分析的盘符或 WSL 零等待、零 UAC 弹窗秒开实时普通文件管理器（Windows `FindFirstFileExW` / WSL `find -printf \0` 单层秒列 + `MatchSinglePath` 实时软件归属标识 + 双击打开/进入 + 新建文件夹 + 重命名 + 多选/批量删除 + 右键单目录分析占用），右上角主按钮一键原地升级全盘极速分析。
   - **纯 Go Win32 COM 原生 Shell 右键菜单（`shell_menu_windows.go`）**：在独立 STA 线程与隐藏辅助宿主窗口中通过 `IShellFolder::GetUIObjectOf` + `IContextMenu / IContextMenu2 / IContextMenu3` 弹出完整 Windows 原生右键菜单（原生支持 7-Zip / WinRAR / VS Code / Git / 属性 / 发送到 / 删除等本机扩展与动态子菜单绘制，支持单选与同目录多选），并在菜单顶部无缝置入 AgentDeck 专属命令（分析占用 / 标记归属 / 终端打开 / 重命名 / 批量删除等），执行变更类原生命令后自动局部刷新目录；WSL 路径默认提供轻量内置右键菜单并附带 `\\wsl.localhost` 唤起 Windows 原生菜单入口。


## 空间分析路径、容量与缓存一致性

Linux 路径按原始字符和大小写处理；自定义归属规则使用 v2 字面路径语义，导出与重新导入不得把文件名中的星号、反斜杠或空格解释成其他路径。
WSL 扫描结果携带文件身份和硬链接组；提取子树、局部刷新与跨进程传输保留身份，目录外的存活链接继续计入其真实占用。
剩余可用空间使用用户可用容量，VHDX 可回收估算使用根文件系统实际已用容量，二者不得通过相减互相推导；删除后的容量刷新同时更新侧栏和 VHDX 提示。
已分析目录重命名时跟随新路径并保留分析结果；目录及祖先被删除时使相关缓存失效，回到可浏览的父目录。
原生菜单动作绑定打开菜单时的环境和路径，异步返回不得使用其他盘符的活动树；跨目录检测和多选汇总按选择及树版本缓存，不在每个可视行重复遍历。
空间分析验证使用 Windows 原生工具链、总超时与 Job Object 进程树回收，应用数据与 WSL 文件操作全部限于任务自己的临时目录；测试名单精确限定，禁止接触真实会话索引。

## 2026-12-04（北京时间）Agent 列表快捷切换上游、真实认证方式识别与官方版本更新闭环决策

1. **官方基准优先与规范收口**：在 `CLAUDE.md` 固化各主力 Agent（Claude Code、Codex、Grok Build、Cursor、Kiro、Gemini、Antigravity 等）官方协议与更新基准，所有配置字段、认证判断、版本检测接口与更新命令严格以官方规范为准。
2. **彻底替代模糊的「官方默认端点」为可验证认证与真实端点识别 (`registry/auth_detect.go`)**：
   - 按各 Agent 官方优先级检查配置文件、凭据文件、OAuth 会话与宿主环境变量，精确识别并分类：`official_oauth`（如 Claude.ai OAuth Max/Pro、ChatGPT Plus/Pro OAuth、Google OAuth、xAI OIDC、Kiro Social/IdC、Cursor Session、GitHub OAuth）、`official_api_key` / `official_auth_token` / `official_env_key` / `official_helper`、`cloud_bedrock` / `cloud_vertex` / `cloud_foundry`、`local_provider`、`gateway`、`relay`（自定义中转/上游）以及 `unauthenticated`（未登录/未配密钥）；
   - 同时展示真实生效的官方或自定义端点（如 `api.anthropic.com`、`chatgpt.com/backend-api/codex`、`api.openai.com/v1`、`generativelanguage.googleapis.com`、`cli-chat-proxy.grok.com/v1`、`api2.cursor.sh`）与凭据来源（配置文件 / 凭据文件 / 环境变量名），在卡片、列表与编辑抽屉中一目了然。
3. **Agent 列表与卡片下方一键切换配置/上游方案 (`registry/config_profiles.go` + `workbench/agent_profiles.go`)**：
   - 将列表行升级为紧凑双层布局：上行呈现状态、版本更新、认证方式、生效端点与快捷操作，下行常驻 **快捷配置/上游切换条**，点击芯片即可原子切换多文件配置方案（语法预校验 -> 全量备份 -> 原子替换 -> 变更记录可一键回退）；
   - 升级配置方案弹窗支持双模式：「保存当前配置」与「新建上游/中转配置」（支持直接选用内置供应商/中转目录预设、自定义 Base URL / API Key / Model / Auth Mode，首次新增上游时默认自动勾选「同时保存当前配置为备份方案」，并通过隔离临时目录复用官方 `ApplyVisualConfig` 注释保真补丁合成标准多文件快照，不污染当前磁盘配置）。
4. **官方版本探测、可更新提醒与通道感知一键官方更新 (`registry/version_check.go` + `workbench/agent_versions.go`)**：
   - 本地版本探测保持冷启动零阻塞：桌面/IDE 零子进程直读 Windows 卸载注册表 `DisplayVersion` 与 Electron `package.json`，Windows CLI 与 WSL CLI（单脚本批处理）走有界超时后台异步探测，并基于可执行路径识别真实安装通道（`native` / `npm` / `pnpm` / `bun` / `winget` / `scoop` / `uv` / `pipx`）；
   - 官方最新版本直连各官方发布源（Claude Code GCS `latest`、Codex GitHub Releases / npm、Grok Build `x.ai/cli/stable` + GCS 兜底、Kiro CLI/IDE 官方 Manifest、Antigravity 自动更新 Manifest、Cursor 官方更新 API、Gemini/OpenCode/Copilot/Kimi/Pi/OMP/CodeBuddy/OpenClaw/Cline npm、Aider PyPI、Goose/Hermes/Zed/ZCode GitHub Releases）并带 15 分钟内存缓存；
   - 有新版本时在卡片与列表醒目标注「可更新 vX.Y.Z」，点击打开官方更新确认面板，自动匹配当前安装通道对应的官方更新命令（如 `claude update`、`grok update`、`kiro-cli update`、`npm install -g @openai/codex@latest`、`winget upgrade --id ...`），一键在内置终端或外部终端透明执行官方更新，桌面安装包支持直达官方下载页。

## 2026-12-04（北京时间）代码工作台专属工作区格式（`.deck_ws.json`）、万能解析导入预览与 VS Code 风格排序拖放决策

1. **AgentDeck 专属极简工作区格式与 UI 态解耦 (`codews/workspace_file.go` + `appcfg.DataLayout.WorkspacesDir`)**：
   - 采用 `.deck_ws.json`（JSON/JSONC：读支持注释、尾随逗号与纯字符串路径简写，写输出整洁标准 JSON，与工作区文件同盘且位于同级/子目录时自动存简洁相对路径，跨盘/系统目录存规范绝对路径，默认同名别名自动省略）；
   - 工作区配置文件只管文件夹清单，布局/展开目录/打开标签/画布坐标仍留在内部 `config/code_workspace.json`，实现「应用 `workspaces/` 目录托管秒切 + 任意磁盘路径打开/另存 + 一键导出 VS Code `.code-workspace`」，且 `workspaces/` 自动纳入全量 SHA256 数据备份。
2. **VS Code 风格排序与系统级拖放体验 (`codews/sort.go` + `workbench/code_workspace_view.go`)**：
   - 左侧根文件夹默认保留手动顺序与置顶分组，基于 MyGo 原生 `Drag` / `DragOver` / `Drop` 实现鼠标直接拖拽上下重排（带插入指示线与跨置顶边界自动对齐）并原子写回当前 `.deck_ws.json`，配套右键「上移 / 下移 / 移到顶部 / 移到底部 / 重命名别名 / 用 VS Code 打开」及顶栏「排序」菜单（手动 / 名称 A→Z / Z→A / 最近打开 / 路径 + 一键永久重排保存）；目录树文件排序升级为 VS Code 风格自然数字排序（`file2` < `file10`）；
   - 左侧工作区文件树整块接入原生 OLE `FileDragOver` / `DroppedFiles`：从 Windows 资源管理器拖入文件夹直接批量去重加入并落盘，拖入常见工作区配置文件自动呼出导入预览弹窗，拖入普通源码文件直接在右侧编辑器打开。
3. **万能工作区解析器与导入预览 Dialog (`codews/universal_parser.go` + `workbench/code_workspace_modals.go`)**：
   - 统一自动识别并解析 `.deck_ws.json`、VS Code `.code-workspace`（含 `file:///` 与 `vscode-remote://wsl+...`，单次 URI 解码且保留 WSL Linux 路径大小写敏感语义）、Sublime `.sublime-project/.sublime-workspace`（带循环引用检测与深度上限）、Visual Studio `.sln/.slnx`、JetBrains `.idea/modules.xml` & `recentProjects.xml`、`pnpm-workspace.yaml`、`package.json (workspaces)`、`lerna.json`、`rush.json`、`go.work`（接入官方 `golang.org/x/mod/modfile.ParseWork`）、`Cargo.toml`、`pyproject.toml (uv.workspace)`（补齐 Cargo/uv/pnpm 隐式根项目与 `**` 16 层深度清单过滤及截断告警）、纯文本路径清单（支持单段相对目录名与 `别名 = 路径`）及未知 JSON/YAML/TOML 启发式兜底；
   - 导入弹窗支持多选添加文件/目录、弹窗内直接拖放及粘贴文本片段，实时展示格式徽标、目录/非目录存在性与重复统计、超过 200 项的固定底部分页审阅条、勾选筛选与行内别名编辑，底部清晰切换「合并到当前工作区」或「新建工作区配置文件（托管或自定义路径并可选立即切换）」；所有导入来源均严格只读解析并复制转换为 AgentDeck `.deck_ws.json`，`SaveWorkspaceFileAtomic` 内置后缀护栏，绝不改动或回写任何外部原工作区文件。
4. **串行最新快照落盘队列、损坏文件保护与只读安全护栏 (`workbench/code_workspace_save_queue.go`)**：
   - `.deck_ws.json` 全部落盘统一收口至单协程串行最新快照队列（消除并发占用与旧异步快照覆盖新状态），切换/导入/新建先同步校验保存成功再变更内存状态；启动或重载发现损坏 `.deck_ws.json` 时进入保护态并展示侧栏恢复横幅，严禁退出或保存静默覆盖；导入解析、切换、刷新、另存与导出全链路后台协程异步执行不阻塞 UI 线程，且统一遵守 `writable` 只读状态门禁。

## 2026-12-04（北京时间）单整数版本号、最高性能并行打包与统一分发目录决策

1. **单整数递增版本号规范**：应用版本号由 `x.y.z` 简化为单一正整数（`1`、`2`、`3`…，展示为 `v1`、`v2`、`v3`），根目录 `package.json` 作为单一真源，`app/scripts/version.mjs` 支持 `npm run version:next` 递增与 `npm run version:set <N>` 设定；Windows PE `VS_FIXEDFILEINFO` 自动映射 `N.0.0.0`，`internal/updater.CompareVersions` 原生按整数序比较（并平滑兼容历史 `1.0.0`）。
2. **最高性能打包链路 (`build.ps1` + `package.ps1` + `installer.nsi`)**：
   - 默认直编直包跳过全量单测（`npm run pkg` / `npm run build`），仅在显式传 `-WithTest`（`npm run pkg:verify` / `npm run build:verify`）时执行测试门禁；
   - `build.ps1` 缓存 `genicon.exe`、启用 `-buildvcs=false` 并对 `mygo dev` 并发 `.syso` 瞬时竞争自动重试；
   - `package.ps1` 使用 NTFS 硬链接零拷贝暂存、后台 Runspace 并行执行 `.NET ZipFile (Fastest)` 与 NSIS `zlib` 压缩，并直调 .NET `SHA256` 规避 PowerShell 5/7 `Get-FileHash` 模块加载失败（需最小体积可运行 `npm run pkg:small` / `-Ultra` 切换 `/SOLID lzma` + `Optimal` ZIP）。
3. **根目录统一分发目录与小写下划线发布目录**：打包双产物及校验/更新清单统一输出至 `D:\code\ssx\agent_deck\dist\`（已加入 `.gitignore`，支持 `npm run pkg:open` 一键打开资源管理器分发）；发布文件夹名统一采用小写下划线 `agent_deck`（便携 ZIP 解压为 `agent_deck/` 且全部数据固定落在便携目录 `.\data\` 下，NSIS 默认安装目录为 `$LOCALAPPDATA\Programs\agent_deck`）。
4. **窗口与托盘默认体验 (`appcfg.DefaultConfig`)**：默认开启「记住上次关闭时的窗口位置与尺寸」（`RememberWindowBounds: true`）与「关闭窗口时最小化到系统托盘」（`EnableTray: true`、`CloseToTray: true`），点击窗口关闭按钮自动记录当前边界并隐藏至托盘，从托盘单击还原、右键退出时完整保存状态并退出。

## 本地草稿与跨系统终端目录

退出时自动保存未提交的源码草稿，下次启动恢复；不自动覆盖项目源码，草稿或工作区保存失败时保留应用并提供重试、导出或明确放弃退出。
WSL 项目临时启动 Windows 终端时保持原项目目录；支持 UNC 的 Shell 使用对应 WSL UNC 路径，不支持时提示选择兼容 Shell 或取消，禁止静默回退用户目录。

## 2026-12-04（北京时间）「命令与教程 (`ModuleCommands`)」高频排序跨 Agent 官方命令速查与实战教程决策

1. **双入口可执行命令中枢**：
   - 新增独立侧栏模块 **「命令与教程 (`ModuleCommands`，`Ctrl+Shift+G`)」**（承载 4 大子页签：跨 Agent 对照矩阵 / 官方命令大全 / 6 套实战 Playbook / 我的常用模板）；
   - 新增全局可唤起的 **终端伴随命令速查抽屉 (`Ctrl+Shift+/`)**（3 个子页签：当前 Agent / 跨 Agent 对照 / 我的模板），并挂入「终端指挥塔」与「代码工作台」终端工具栏（全带清晰文字标签）；抽屉自动感知当前活跃终端会话的 `AgentID`/标题并默认切至对应 Agent 命令集；同时在「Agent 配置」与「支持的 Agent」卡片提供直达对应官方命令手册的快捷入口。
2. **官方源码基准 + 实战高频排序 (`internal/cmdguide`)**：
   - 首批内置 8 大主力 Agent（按真实高频排序：Codex CLI、Claude Code、Antigravity `agy`、Gemini CLI、Grok Build、OpenCode、Kiro CLI、Cursor CLI）共 178 条核对自官方源码/CLI 的斜杠命令、CLI 启动与子命令、特殊前缀（`@` / `!`）、快捷键及 16 行跨 Agent 同义命令对照矩阵（Rosetta Stone），已安装主力自动置顶高亮；
   - 不面向终端用户暴露「扫描本机历史」功能，而是将真实高频开发统计直接沉淀为内置命令与对照矩阵的 `Rank` 降序排列、`Hot`「高频」角标及一键「仅看高频」筛选芯片，确保新用户零记录开箱即见最高频实用命令；
   - 「填入终端」统一调用 `mygo/plugins/terminal` 的 `Terminal.Paste`（Bracketed Paste mode 2004），安全粘贴至当前活跃终端光标处且**默认不自动附带回车**以防高风险命令误执行；CLI/Shell 命令支持「新终端运行」（经 `TerminalLaunchRequest`）；含 `{{var}}` 占位符的命令或模板自动弹出参数快速填充窗。
3. **个人模板持久化与 16 语全链路守卫**：
   - 预置精选高频开箱模板（`/goal {{objective}}`、`codex resume --last`、`claude -c`、`agy -c`、Git 一键提交推送、`ncu -g`、`wsl --shutdown` 等），支持自定义分组、置顶与 `{{var}}` 占位符，原子落盘至 `config/command_snippets.json`（保留 `.bak` 备份并纳入全量备份）；
   - 全部新增界面文案与命令/教程说明完整接入 16 语 `i18n`（含阿拉伯语 RTL 镜像与命令区 `ui.LeftToRight` 锁定）及 Go AST 无裸中文守卫。

## 工作区异步操作与保存一致性

切换、新建、另存和提交导入期间短暂锁定工作区变更，编辑器和终端保持可用；退出必须等操作结果已回写界面后再采集保存快照，失败保留应用和当前状态。
异步拖入或目录选择绑定发起时的工作区；返回时若工作区已经切换，则取消添加并提示重试，不改写当前或已离开的工作区。
自动保存可合并同一路径的待写快照，明确提交独立排队并返回自己的结果；WSL 文件路径按 Linux 子路径大小写区分，刷新结果只应用于未变化的工作区版本。
原生工作区字段类型不合法时拒绝整份文档并保留原文件与缓存；pnpm 根包不受成员排除规则影响，包含和排除模式统一规范化路径段。


## 2026-12-04（北京时间）P0–P4 全量演进架构决策（用户选择器确认）

1. **全量推进与分波次验证纪律**：按 P0（止血与唤醒沉睡后端）→ P1（多 Agent Git/Worktree 编排 + 代码工作台基建 + 全局命令面板/OS 通知/智能防休眠）→ P2（AI 费用/缓存/5h 配额账本 + 网关高级治理与显式 OAuth 账号池 + 项目级 MCP/Rules/Skills 与 Hooks/Permissions 安全中心 + `ModuleChat`）→ P3（独立双栏 `ModuleSFTP` + 终端能力对齐 + 端口/进程/Hosts/WSL2/Defender/空间进阶）→ P4（内置本地 MCP Server + AES-256-GCM Bundle/WebDAV 同步）分波次实施，每波均严格执行 Windows 原生 `go vet`、`go test` 与 16 语完整性/AST 守卫验证。
2. **全局神经中枢与防休眠交互**：`Ctrl+K` 升级为全局统一命令面板（顶栏上下文过滤使用 `Ctrl+F` 与 `/`）；默认开启托盘/后台 Windows 原生通知（与终端注意力雷达、网关熔断、长任务完成联动）并配套通知中心；提供手动定时与智能自动防休眠（检测到活跃 Agent / 下载 / 测速时通过 `SetThreadExecutionState` 防睡，空闲后自动恢复）。
3. **Git Worktree 隔离目录规范**：启用多 Agent Worktree 隔离时，统一在项目同级兄弟目录 `<repo>_worktrees/<branch>` 创建隔离工作树（零污染主仓），自动复制根目录 `.env*` 并可选注入 `PORT` 端口偏移；批量拆需求支持将子任务 Prompt 自动传递至对应 Agent CLI。
4. **预留模块导航落位**：将 `ModuleChat`（多模型并排对比 Arena + 跨 Agent 会话交接 + 提炼 Rule/Skill）与 `ModuleSFTP`（独立双栏本地↔远端/远端↔远端 SFTP 管理器 + 代码工作台挂载远端目录）注册为独立侧栏模块；其余新增能力（端口占用、Hosts、WSL2 治理、Defender 排除、存储备份还原、安全策略等）全部收口至现有模块子页签与全局命令面板，克制侧栏膨胀。
5. **网关 OAuth 账号池与费用核算策略**：本地网关支持显式挂载已保存 OAuth 账号池做 429/限额轮转（默认关闭，需用户主动开启），并补全 401/402/403 故障转移、权重均衡、`Retry-After` 与 `LogBodies` 排障；AI 费用按内置可编辑模型单价表本地离线计算（保留 `CacheRead`/`CacheWrite`/`ReasoningTokens`），融合 17 款会话数据与 DuckDB 网关流水，提供 5h/7d 滚动窗口估算与 `New-API`/`Sub2API` 余额查询。
6. **本地 MCP Server 安全边界与跨机同步**：AgentDeck 内置本地 MCP Server 默认关闭（设置页一键开启，支持 `agent_deck.exe mcp-serve` stdio 子命令与仅 `127.0.0.1` 监听，暴露只读跨 Agent 记忆检索、桌面通知与工作台跳转）；跨机迁移支持 AES-256-GCM 加密 `.agentdeck_bundle` 导入导出与可选 WebDAV 加密同步。
7. **在线源与系统高危项边界**：更新/规则/中转在线源保持用户可配并提供标准模板与离线兜底（不硬编码无效域名）；Windows Defender 开发者排除目录与开机启动项管理均采用预览确认 + 单次按需 UAC 提权 + 快照可逆回退。

## 2026-12-04（北京时间）Clean Slate 四层同心圆与垂直业务积木全栈架构重构决策（用户选择器确认）

1. **零历史包袱一步到位重构**：应用尚处于立项初期未对外发布，直接采用 **四层同心圆（`kit` → `core` → `drivers` → `modules` → `shell`）** 模块化单体架构，彻底拆解 12.3 万行 `internal/workbench` 上帝包，实现“删 1 个模块目录 + 删 1 行注册 = 完整移除 1 个功能”。
2. **域内纯逻辑与 UI 同域分包**：每个业务积木收口于 `app/internal/modules/<domain>/`，根目录包承载零 UI 依赖的纯业务逻辑（可供 CLI、MCP Server 与极速单测复用），`ui/` 子包承载 MyGo 视图与状态并对外暴露 `host.Feature` 积木入口；同层 `modules/*` 禁止互相 `import`，全部通过 `core/host.HostContext` 窄端口与 `kit/uistore.EventBus` 协作。
3. **双轴可插拔驱动注册表**：
   - 协议轴（`internal/drivers/protocols/`）：建立星型 Canonical IR + 同协议 Fast-Path 无损透传 + `RawExtras` 扩展袋 + 官方 Protocol Codec 注册表（`anthropic` / `openai_responses` / `openai_chat` / `grok_responses` / `gemini` / `kiro`），将网关存储从 `sessions` 彻底剥离。
   - Agent 轴（`internal/drivers/agents/`）：建立能力接口注册表（`contract`），8 大主力 Agent 按目录纵向收口 + 声明式驱动覆盖长尾 Agent，显著收敛跨包硬编码 `switch agentID`。
4. **去中心化配置/存储与 16 语单文件保留**：`core/config` 支持模块自注册配置节，`core/storage` 支持模块自注册 Schema Migration；保留 `internal/kit/i18n/catalogs/` 16 份单语言扁平 JSON 与 `t_` 键守卫；全面清理 `p0_*`、`fix*`、`audit*`、`recheck*` 时间补丁式命名，并落地 `app/arch_guard_test.go` Go AST 自动化架构门禁测试。

## 重置与上游认证安全

共享项目目录重置只清理能确认属于 AgentDeck 的数据；不确定项保留，并在执行前明确列出。
切换到不同上游且未明确提供新密钥或选择 OAuth 时，不自动复用旧凭据。仅修改模型、协议或其他元数据时保留原认证来源。

## 2026-12-04（北京时间）Go 原生轻量全局数据流治理决策（`internal/uistore`，用户确认）

1. **拒绝前端响应式运行时，吸收 Pinia 领域治理思想**：MyGo 为单线程立即模式声明式 GPU UI，不存在 Web/Tauri 组件树隔离与跨进程 IPC 序列化；引入 Signal/Proxy 响应式框架或 Redux 全量拷贝既无法减少整帧渲染，又会增加 GC 压力。因此明确不引入响应式运行时，而是沉淀零第三方依赖、热路径零堆分配的纯 Go 轻量状态流原语库 `app/internal/uistore/`。
2. **核心原语落位 (`app/internal/uistore`)**：
   - **衍生缓存 (`revision.go`)**：`Revision` 单调版本号 + `Memo[K comparable, V any]` 泛型缓存（对标 Pinia `getters`），按 `(store.Rev, filterKey)` 命中即 O(1) 零分配返回，支撑 60/120fps 列表筛选与统计；
   - **类型安全领域事件总线 (`event_bus.go`)**：`EventBus` + 泛型 `Subscribe[T]` / `Publish[T]` / `HasSubscribers[T]`（≤8 订阅者走栈缓冲快照零分配，支持派发期间重入发布与动态取消订阅），用于在 UI 线程内确定性解耦跨 Store 联动（如配置变更通知编辑抽屉、托盘、历史快照缓存、通知中心与命令面板）；
   - **异步竞态治理 (`latest_runner.go`)**：`LatestRunner` / `KeyedLatestRunner[K]` 及 `RunLatest` / `RunKeyedLatest`，新任务或 `Invalidate()` 自动取消前序 `context` 并递增代次，在 UI 回调内做最终 `Finish(seq)` 守卫，彻底根治迟到异步刷新回滚覆盖新状态（同时保留父 context 超时的错误回写能力）；
   - **统一串行落盘队列 (`save_queue.go`)**：`SerialSaveQueue[T]`，统一融合高频防抖合并（`Enqueue`）、不可跳过顺序明确提交（`Submit` / `SaveSync`）、退出全量冲刷（`Flush`）、基于最新快照重试（`RetryLatest`）与关闭丢弃（`DiscardPending`）；
   - **统一浮层栈 (`overlay_stack.go`)**：`OverlayStack[C, P]`，单一注册点统一管理 `OverlayPassive` / `OverlayDrawer` / `OverlayModal` / `OverlayCritical` 的 z-order 渲染（保留关闭态离场动画调用）、模态快捷键阻塞判定与 `Esc` 逆序关闭。
3. **渐进演进与零冲突边界**：本轮仅落地 `internal/uistore` 基础包与全量并发/零分配单测，不改动存量 `workbench` 模块以避免与 P0 并行波次冲突；后续 P1–P4 新模块强制基于 `internal/uistore` 组织状态，存量模块（如 `App` 顶层核心字段、`view.go` 浮层清单、`backgroundLoop` 空载唤醒与 `filteredAgents` 帧缓存）随日常迭代渐进收口。

## 2026-12-04（北京时间）SSH 对话树无限嵌套、MobaXterm 级全能开发运维工作站与 AI 终端副驾演进决策（用户选择器确认）

1. **无限层级文件夹树、三段式拖拽排序与属性继承（Wave 1，`sshcore/tree.go` + `workbench/ssh_tree_ops.go`）**：
   - 放开原两层目录硬限制（支持任意深度嵌套并做环检测保护、防重名同级校验与 `SortOrder` 持久化），同时修复编辑主机/文件夹弹窗丢失既有 `SortOrder` 与扩展元数据的问题；
   - 基于 MyGo 原生 `Drag` / `DragOver` / `Drop` 实现同级上/下插入线排序、拖入文件夹（450ms 悬停自动展开）、拖回根目录落点、以及拖到终端画布四向边缘（左/右/上/下）直建分屏；配套「置顶收藏」「最近连接」、多选批量操作栏、右键全功能菜单、文件夹一键批量连接/广播/探测与团队共享只读会话目录；
   - **文件夹级配置继承与 `~/.ssh/config` 订阅（用户确认）**：文件夹可设默认 `EnvTier` / `User` / `JumpHostID` / `KeyID` / `Proxy*`（子文件夹与主机按路径自顶向下继承并支持单主机显式覆写）；支持可选实时监听 `~/.ssh/config` 挂载树底只读订阅分组（支持一键克隆转托管）；导入/导出全面补齐 MobaXterm `.mxtsessions`、Xshell `.xsh`、PuTTY `.reg`、Tabby YAML、FinalShell JSON、SecureCRT `.ini` 与 WindTerm JSON。
2. **终端交互增强、宏录制、Zmodem 与分屏布局（Wave 2，`termemu` + `sshcore/macros.go` + `workbench/ssh_term_ext.go`）**：
   - 补全内置 6 套语义日志语法高亮模板（通用 / Linux / Nginx / K8s / Docker / SQL）与可编译缓存的自定义正则规则；终端控件新增行级时间戳显示、`Alt+拖动` 矩形列选、自定义双击分词符、中键粘贴、`Ctrl+滚轮` 字号缩放、暂停/恢复滚屏、清空滚动缓冲、Reset、正则/大小写/全词检索及匹配行导出、输出静默/关键词监控与多行粘贴二次确认防误触；
   - 实现原生纯 Go Zmodem（`rz`/`sz` 自动检测拦截与单/多文件安全收发，零空闲开销）、快捷键触发的交互式宏录制/步骤编辑/连接自动宏执行，以及 2×2 四宫格、单分屏全屏放大（Zoom）、标签拖拽排序/颜色标记/重命名/锁定防误关。
3. **SFTP 生产力增强与保守冲突外编热同步（Wave 3，`sftpfs` + `workbench/ssh_sftp_ext.go`）**：
   - 传输引擎新增冲突策略（覆盖 / 跳过 / 自动改名 / 仅较新覆盖）、断点续传（`Resume`）与目录小文件 `tar.gz` 打包极速传（带 ZipSlip/符号链接越界校验与自动回退纯 SFTP）；
   - **双击内置、右键外编热同步（用户确认）**：双击远端文件保持打开内置 `ui/editor`，右键支持调用外部编辑器（VS Code / Cursor 等）临时镜像热同步，采用 SHA256 去重与保守远端 `mtime` 冲突检测（发现远端并发修改时暂停覆盖并弹出确认对比）；同步落地路径书签、远端内容搜索、实时日志 `tail -f`、本地↔远端目录对比同步与 Myers Unified Diff 视图。
4. **多协议接入、隧道可视化、集群批量运维与临时共享（Wave 4，`sshcore/protocols.go` + `serial_windows.go` + `x11.go` + `reverse_proxy.go` + `cluster_runner.go` + `http_share.go`）**：
   - **原生多协议路线（用户确认）**：纯 Go 原生实现 **Serial 串口（Win32 注册表 COM 枚举 + Overlapped I/O + Hex 视图）**、**Telnet（RFC 854/1073 IAC/NAWS）**、**Docker & Kubernetes Exec（本机与远程 SSH 复用）**；**RDP** 在会话树内统一托管凭据（DPAPI 加密）并一键调起系统原生 `mstsc.exe`；**X11 Forwarding** 通过 RFC 4254 `x11-req` 通道桥接本机 WSLg / VcXsrv；
   - 隧道管理补充 MySQL/Redis/Postgres/K8s/SOCKS5 预设、本地端口占用检测、断线自动愈合恢复与直观 ASCII/卡片拓扑流向图；新增一键本机代理反向隧道注入、Cluster Runner 多主机并发矩阵命令执行（实时进度与结果汇总导出）、远端 Systemd 服务白名单管控 + Crontab 解析（挂载于检视抽屉 `SubTab 5/6`，与 DuckDB 历史监控 `SubTab 4` 零冲突），以及带 128 位随机 URL Token `/s/<token>/...`、可选本机/局域网绑定与 30 分钟自动停机 TTL 的临时 HTTP 文件共享。
5. **主密码保险库锁、AI 终端运维副驾与 FTS5 会话日志归档（Wave 5，`sshcore/vault_lock.go` + `workbench/ssh_ai_copilot.go`）**：
   - **主密码保险库锁（用户确认）**：默认关闭，可在设置中按需开启并配置空闲自动锁定（`scrypt` 派生 + 恒定时间比对），锁定态拦截凭据解密与新建连接并展示锁屏解锁弹窗；
   - **AI 终端运维副驾与安全底线（用户确认）**：复用本地网关或已配置上游提供「错误诊断」与命令面板 `#` 自然语言生成命令；诊断前经 `RedactSSHLogSecrets` 自动脱敏密钥/Token/密码，生成命令仅预览确认并过 `sshcore.DetectDangerousCommand` 高危检测，填入终端**严格不自动附带回车（`\r`/`\n`）**；支持终端关闭或手动归档日志至 FTS5 索引库供全局秒搜；全部 607 条新增词条完整纳入 16 语 `i18n/catalogs/*.json` 与 AST 无裸中文/多语 RTL 回归守卫。

## 2026-12-05（北京时间）「软件管理 (`ModuleSoftware`)」独立全量软件盘点与专业卸载器决策（用户选择器确认）

1. **模块落位与共享底座沉淀（严守四层同心圆）**：
   - 沉淀零业务语义的 `L0 internal/kit/winicon/`（纯 Go 零 CGO 提取 `.exe`/`.ico`/`.dll,index` 及 AppX/MSIX Logo `.png`，配 512 项有界并发缓存），由「空间分析 (`disk_lens`)」与「软件管理 (`software_manager`)」共享复用；
   - 新增独立垂直业务积木 `L3 internal/modules/software_manager/`（纯逻辑核心包零 UI 依赖 + `ui/` 视图子包注册 `host.Feature` 至 `GroupTools`，快捷键 `Ctrl+Shift+A`），保持「删 1 目录 + 删 1 行注册 = 全仓编译全绿」黄金可删性；与「空间分析」通过 `host.Navigate` 实现零水平依赖的双向跳转联动（空间分析按软件归属直达软件管理筛选，软件管理详情直达空间分析扫描安装目录）。
2. **吸收开源标杆核心能力（BCUninstaller + UniGetUI + WinUtil 精华）**：
   - **两阶段毫秒级扫描**：Phase 1 零子进程直读 `HKLM`（64/32 位）与 `HKCU` 卸载注册表秒开首屏；Phase 2 后台异步枚举 Store/MSIX `Get-AppxPackage`（解析 `AppxManifest.xml` 真实显示名与 `scale-200`/`targetsize-48` Logo 变体）；支持按需运行有界 `winget list` 建立 `ARP` ↔ WinGet 包 ID 与可更新版本映射；系统组件与补丁默认折叠、一键展开，自动识别安装目录与卸载程序均消失的「失效孤儿卸载项」。
   - **安装器框架分类与专业卸载**：精准识别 `MSI`（`/I` 自动规范为 `/x`、静默 `/qn /norestart`）、`Inno Setup`（`/VERYSILENT /SUPPRESSMSGBOXES /NORESTART`）、`NSIS`（`/S`）、`WiX Burn`（`/uninstall /quiet /norestart`）、`Squirrel/Electron`（`--uninstall -s`）、`InstallShield` 与 `Store AppX`（支持当前用户与 `-AllUsers` UAC 卸载），以及多选顺序批量队列卸载与受保护核心系统组件/自保护防误卸锁。
   - **置信度分级深度残留扫描与安全清理**：内置系统核心目录保护名单、注册表白名单子树与共存已装软件冲突交叉剔除，将磁盘目录、AppData/ProgramData/AppX Packages、桌面/开始菜单快捷方式与注册表残留分为「高置信度（安全默认勾选）」与「建议复核（默认不选）」；清理时文件强制走 COM `IFileOperation + FOFX_RECYCLEONDELETE` 移入回收站（遇进程占用自动收集并一键联动 `filelock` 解锁重试），注册表键删除前自动导出 `.reg` 快照备份并记录审计日志；支持 `regedit.exe -m` `LastKey` 直达注册表键与 CSV (UTF-8 BOM) / JSON / Markdown 清单导出，全部 176+ 新增词条完整覆盖 16 语及 CLDR 复数形。

## 2026-12-05（北京时间）配置/账号/MCP 切换后运行中桌面端、守护进程与 IDE 插件重载闭环决策

1. **基于官方客户端源码与逆向实证的分层生效策略（严守官方规范、绝不盲杀）**：
   - **ChatGPT / Codex Desktop (`OpenAI.Codex` MSIX)**：实证 `ChatGPT.exe` + 内置 `app/resources/codex.exe app-server`（`codex-rs/login/src/auth/manager.rs` 仅启动时读盘缓存 `auth.json` 与模型目录），需分组结束 `ChatGPT.exe` 及其内置子进程树（PID + StartTime 双重校验防复用），释放单实例锁后经 `AppExecutionAlias`（`chatgpt-desktop.exe`）或 `explorer.exe shell:AppsFolder\<PFN>!App` 安全重拉（规避 `WindowsApps` 目录直启 ACL 报错）；
   - **Codex Managed Daemon (`codex app-server --managed-daemon`)**：实证 Codex 0.159+ 全终端共享后台托管守护进程（`<CODEX_HOME>/app-server-daemon/daemon.pid` + Windows FILETIME），需显式执行 `codex app-server daemon restart`（Windows 与 WSL 分别在对应环境执行，**严禁绑定 `KILL_ON_JOB_CLOSE` Job Object** 以免新拉起的守护进程随句柄关闭被回收）；
   - **VS Code / Fork IDE 插件 (`openai.chatgpt`、`anthropic.claude-code`、`cline`/`roo`/`kilocode`/`vscode_copilot`/`continue`/`cody`/`amazon_q`)**：优先仅识别并结束独立扩展子进程（如 `openai.chatgpt-*\bin\...\codex.exe`、`anthropic.claude-code-*\...\claude.exe`）且绝不误杀 IDE 主进程；若无本地独立 worker（如 Remote-WSL）或属宿主内联插件，则给出「复制 `Developer: Reload Window` 命令」推荐指引，仅在用户主动点击「关闭并重启 IDE」并经二次确认（提醒未保存文件）时才执行 IDE 重启；批量一键重启严格排除 `ClientKindIDEHost` 与 `ClientKindCLISession`；
   - **Claude Code vs Claude Desktop 严格隔离**：实证 `claude-code` 的 `settings.env` 热重载为 **additive-only**（增量修改中转 URL/密钥无需重启弹窗；删除/清空 `ANTHROPIC_BASE_URL`/`ANTHROPIC_AUTH_TOKEN` 如切回官方、切 OAuth 账号或改 `.claude.json` MCP 时触发精确提示）；结合 Windows PE `Subsystem == WINDOWS_GUI` 严格隔离 `Claude.exe` 桌面端与 `claude.exe` CLI，绝不互相误杀；
   - **Antigravity / Kiro / Cursor / 混合与桌面端 Agent**：Antigravity Desktop、Claude Desktop 与 Kiro IDE（OAuth 切号，MCP 仍热加载）在陈旧态（进程启动早于配置修改时间）主动提示一键重启；交互式 CLI 会话（`codex`/`claude`/`agy`/`kiro-cli` 等）永不自动强杀，仅提供非阻塞「新开终端会话」快捷入口。
2. **四层同心圆零水平依赖落位 (`L2 drivers/agents` + `L3 modules/agents/ui`)**：
   - `L2 internal/drivers/agents/client_reload*.go` 提供纯 Go 零子进程 Win32 进程/PEB 命令行/MSIX PFN/PE GUI/守护进程/扩展目录探测引擎与跨模块窄服务端口 `ClientReloadPort`；同步升级 `app_probe_windows.go` 与 `launch_windows.go` 原生支持 `OpenAI.Codex` MSIX 与 `AppExecutionAlias` 探测/启动；
   - `L3 internal/modules/agents/ui/reload_modal.go` 实现 `ClientReloadPort`、注册统一浮层栈弹窗 `agents_client_reload_modal`（`Order: 38`）、首页未处理待重启横幅与编辑抽屉底部入口，支持单条处理、一键批量重启（自动排除 IDE Host）、实时重新检测进程与 68 条 16 语全量国际化词条；
   - 全量接入 6 大写入域（Agents 配置方案/可视化与原始编辑/快照与基线恢复/网关切换、Quickstart 应用与 Claude Desktop 1P 恢复、Accounts OAuth 切号与跨环境同步、MCP Sync 单个与全量去重合并同步、Gateway 路由矩阵切换、Settings 全局变更回滚与基线恢复），通过 `host.UseService[registry.ClientReloadPort]` 保持零模块间水平依赖并通过 `arch_guard_test.go` 与 16 语完整性测试守卫。
3. **进程安全与状态一致性硬护栏（14 项边界加固）**：
   - **进程身份与终止强校验（Fail-Closed）**：`filterVerifiedLivePIDs` 严格要求每个待终止 PID 均具备精确 100ns Win32 `CreationFiletime`（或精确匹配 `StartTime`），缺失或任何偏差一律拒杀；终止失败或进程仍存活时明确返回 `Success: false` 并中止重拉，绝不向旧实例虚报成功；
   - **交互式 CLI 与 WSL 环境严格隔离**：`matchClaudeExtensionWorker` 移除宽泛 `--ide` 匹配并排除终端 Shell（`pwsh`/`powershell`/`cmd`/`bash`/`conhost`/`wt` 等）祖先，确保 VS Code 集成终端中的 `claude --ide` 绝不被误杀；修改 WSL 配置时不选中 Windows 本地扩展/桌面端，WSL `daemon.pid` 经目标发行版 `/proc/<pid>/cmdline` + `lstart` 实证存活且要求显式 `Distro` + `HomeDir`（缺失时绝不回退 Windows 用户目录或默认 WSL 发行版）；
   - **IDE 二次确认、合并复检与并发防竞态**：Antigravity IDE 与 Kiro IDE 均归类为 `ClientKindIDEHost`，排除出批量重启并对一切重启/终止动作强制弹窗二次确认；VS Code/Fork 执行 `Developer: Reload Window` 后按同组新建子 `renderer`/`extensionHost` 启动时间自动识别已生效；合并计划保留全部 `SourceRequests` 支持完整复检，多次跨 Agent 切换自动合并未处理待重启队列，异步回调以单调 `PlanSeq` 拦截过期结果；配置方案切换按 OAuth 指纹与凭据文件自动推断 `ChangeKindAccount`，Quickstart Claude 认证方式切换同步透传 `ClaudeRemovedEnv`，全部文件占用解锁重试回调同样接入重载检测。

## 环境变量批量修改的并发冲突处理

重复 PATH 条目在确认期间增减且无法确定所选副本身份时，取消整批操作并要求重新确认。
从确认弹窗采集的原值开始校验；提交或补偿回滚发现相关环境变量被其他进程修改时，保留外部修改、取消本批并要求重新确认，不自动合并或覆盖并发更新。

## 2026-12-05（北京时间）生产级崩溃捕获、结构化日志落盘与脱敏诊断体系决策

1. **L0 零依赖日志与四层崩溃防线 (`internal/kit/applog`)**：
   - **结构化轮转落盘 + 自动脱敏**：基于标准库 `log/slog` 落地 JSONL 轮转日志（`<LogsDir>/app.jsonl`，按单文件上限滚动并 gzip 归档、按份数与天数自动清理），`WARN`/`ERROR` 与退出立即 `Flush + fsync`，桥接标准库 `log.SetOutput` / `slog.SetDefault`；底层全局强制脱敏 API Key、Bearer/Basic、JWT、PEM 私钥、URL 凭据与敏感属性键（同时保留 `input_tokens`/`output_tokens` 等用量指标）；内存维护 2000 条并发安全环形缓冲供实时浏览；
   - **Go Runtime 内核崩溃落盘 (`debug.SetCrashOutput`)**：启用 `debug.SetCrashOutput` + `debug.SetTraceback("all")`（未覆写 `GOTRACEBACK` 时）将未捕获 panic、runtime fatal throw 与信号崩溃的全量协程栈直写 `logs/crashes/runtime_crash_*.log`，正常优雅退出先调用 `SetCrashOutput(nil)` 释放 Windows 复制句柄再删除 0 字节空文件；
   - **Windows GUI 无控制台原生 stderr 捕获**：在 `-H=windowsgui` 脱离控制台或指向 `NUL`（`FILE_TYPE_CHAR` 且 `GetConsoleMode` 失败）时将 `STD_ERROR_HANDLE` 接管至 `logs/crashes/native_stderr_*.log` 以捕获 Turso Rust / DuckDB / Zvec / Ghostty / MyGo 原生错误，有控制台或管道时绝不劫持，空文件优雅退出时自动清理；
   - **非正常退出哨兵与模块级渲染错误边界**：通过 `logs/session_active.json` 在下次启动核验上次 PID 存活状态，自动关联 `runtime_crash` / `native_stderr` 或合成带日志尾部的 `unclean_exit_*.log` 并推送通知；`uistore`（`LatestRunner`/`SerialSaveQueue`）、`gateway` HTTP handler、`shell` 模块渲染与浮层、以及 `main` 均接入 panic 恢复与崩溃落盘，单模块渲染异常自动降级为可重试错误卡片而不带崩整个工作台；正式 GUI 致命启动失败经原生 Win32 `MessageBoxW` 指引日志路径；`mcp-serve` 使用独立 `mcp_serve.jsonl` 保持 `stdout` 纯净零污染。
2. **L1 诊断包导出、配置热更新与安全重置 (`internal/core/diagnostics` + `config` + `storage` + `updater`)**：
   - `config.toml` 新增 `[logging]` 节（`level` / `max_size_mb` / `max_files` / `max_age_days` / `compress` / `keep_crash_reports`），支持 `--log-level` / `AGENT_DECK_LOG_LEVEL` 与设置页零重启热切换；
   - 替换 `storage/kv.go` 静默 Pebble logger 为真实日志器，`storage/hub.go` 全量记录引擎打开、升级前备份与关闭异常；
   - `core/diagnostics` 提供一键导出脱敏诊断包（`.zip`，含 `diagnostics.md`、`runtime_snapshot.json`、深度脱敏 `config_redacted.toml`、活跃与历史日志及近期崩溃报告）；`updater/reset_plan.go` 严格按归属特征识别 AgentDeck 日志与崩溃文件，保留共享目录内未知用户文件。
3. **L3 应用内「日志与诊断」工作台与全链路验证 (`internal/modules/settings/ui`)**：
   - 在偏好设置新增「日志与诊断」分区（日志策略热调、一键导出诊断包、崩溃报告列表与脱敏堆栈原地预览、实时日志流搜索/级别筛选/暂停/复制），并在命令面板与「关于」页挂载直达入口，补齐全部 69 条 16 语词条并通过 Go AST 架构/无裸中文/词条完整性守卫、`shell < 2500` 原始行门禁、真实 Windows 子进程 `SetCrashOutput`/无控制台 stderr 测试与正式 `-H=windowsgui` 二进制端到端冒烟验收。

## 2026-12-05（北京时间）开发环境 `dev_data/` 仓内收口、便携版全链路零外泄与日志崩溃 18 项加固决策（用户选择器确认）

1. **开发环境全数据收口至仓库根 `dev_data/`（已加入 `.gitignore`）**：
   - `appcfg.ResolveLayout` 在 `DevMode`（且未启用 `--real-data` / `AGENT_DECK_USE_REAL_DATA=1`）时优先从工作目录/可执行目录上溯定位仓库根（含 `package.json` + `app/go.mod`），将全部开发态数据（`config/`、`core/`、`kv/`、`analytics/`、`search/`、`logs/`、`cache/`、`tmp/`、`runtimes/`）收敛于仓库根目录 `dev_data/`（避开 `app/` 防止触发 `mygo dev` 热重载死循环）；干净启新不自动搬运历史 `%APPDATA%\agent_deck_dev`，脱离仓库运行 `build:debug` 时安全回退 `%APPDATA%\agent_deck_dev`。
2. **便携版与开发版全链路零外泄 (`appcfg.SetActiveLayout` + `TempDir` / `ManagedRuntimesDir`)**：
   - 启动时除 `mygo.PathUserData` 外同步将 `mygo.PathCache` / `mygo.PathLogs` / `mygo.PathTemp` 全部重定向至当前隔离根目录（演示模式使用自动清理的独立临时目录，绝不污染 `%APPDATA%`）；
   - `env_manager.ManagedRuntimesRoot()` 在便携/开发/自定义隔离模式下严格收口至 `<DataRoot>\runtimes`（仅标准安装版保留 `%LOCALAPPDATA%\agent_deck\runtimes`）；
   - 全部业务临时文件（SFTP 外部编辑副本、SSH 日志/下载/Zmodem 兜底、Chat handoff、RDP 临时文件、DuckDB `temp_directory`、升级暂存目录、配置合成与 UAC/PowerShell 短命脚本）全部收口至 `<DataRoot>\tmp\` 并随启动清理超期短命残留（仅“重置清空整个 data 目录”的自删脚本按需暂用系统 Temp 并退出即自删）；`updater/reset_plan.go` 同步支持 `dev_data` 与 `cache/`、`tmp/`、`mcp_serve_pid*.jsonl` 归属校验清理并保留未知用户文件与 `runtimes/`。
3. **日志与崩溃体系 18 项深度审查问题全量闭环**：
   - **脱敏深化**：`RedactTOMLConfig` 完整状态机覆盖多行 `"""..."""`、`'''...'''` 与多行数组凭据及点分/引号键；`RedactAttr`/`RedactValue` 通过反射递归脱敏嵌套 `map`/`struct`/`slice`/`pointer`/`LogValuer`（含未导出敏感字段与环引用保护）。
   - **写入与轮转健壮性**：`slog.SetDefault` 先于 `log.SetOutput(&stdLogBridge)` 安装且检测 `log.Fatal*`/`log.Panic*` 调用栈强制 `ERROR + fsync`；`RotatingWriter` 遇瞬时写失败先 `buf.Reset(file)` 自愈、连续失败关闭重开，轮转重开失败绝不空指针崩溃；归档清理/清空双重校验时间戳命名正则与 AgentDeck JSONL 内容归属，绝不误删 `app_user_notes.jsonl` 等未知文件；`mcp-serve` 按 PID 独立 `mcp_serve_pid<PID>.jsonl` + 共享 `mcp_serve_` 配额，消除 Windows 多实例重命名锁冲突。
   - **原生崩溃、哨兵与网关/UI 加固**：Windows 无控制台接管同步重定向 Win32 `STD_ERROR_HANDLE` 与 `ucrtbase.dll`/`msvcrt.dll` CRT `fd 2` + `stderr`（兼容 `_NO_CONSOLE_FILENO`）；崩溃报告使用 `O_CREATE|O_EXCL` + 原子序号消除并发覆盖；主线程 panic 与 `App.Run` 致命错误调用 `CloseAbnormal(&rep)` 保留并关联崩溃报告哨兵，哨兵校验 Win32 `GetProcessTimes` 进程创建时间识破 PID 复用；磁盘日志初始化失败计入 `WriteErrors`/`LastWriteError`、`Initialized=false` 并在桌面通知与日志页告警；日志页渲染改用零磁盘 I/O 的 `LiveMemoryStats()`，订阅回调全原子化通过 `-race`；网关已提交响应后的 panic 触发标准 `http.ErrAbortHandler` 中止连接而非伪造 200；无关配置变更不撤销 `--log-level` / 开发态默认 `DEBUG`；诊断包流式环形读取 gzip 尾部 6MB 并收录全部 `mcp_serve_*` 活跃与历史归档。

## 软件管理后台更新与安全执行

后台补全软件清单、关联信息与体积时保持当前行序，新发现软件追加到末尾；主动刷新或切换排序时统一重排。
卸载状态读取失败时保留未知状态并阻止残留清理；孤儿卸载项与残留所属软件在实际删除前重新核验。
卸载任务等待整棵进程树退出，提权任务通过校验进程身份及请求摘要的原生管道交付，由提权辅助进程回收本次任务的子进程。

## 客户端重载确认与进程归属

IDE 与 WSL 插件采用自动核验加手动确认：只有全部可核验旧窗口或 worker 已退出或替换时自动完成，证据不足时保留待处理状态，允许用户明确确认已在相关客户端完成重载，并标示为手动确认。
同一 Agent 在不同系统、WSL 发行版和用户下的客户端独立管理，新的需重载变更使此前手动确认失效；支持热加载的变更保持原有行为。
Windows 进程身份核验、终止和等待使用同一进程句柄；身份未知或检测失败不能视为已退出，不能继续强制结束或重拉。
WSL 重载检测只读取明确目标发行版与用户的进程，守护进程按官方 PID 记录的内核启动身份核验，插件提供目标窗口重载指引，不终止无关 Windows 编辑器进程。
多文件配置回滚按全部实际目标文件判断账号、认证和 MCP 重载需求，解锁重试沿用相同检测流程。
可结束的插件后台进程须同时具备后台协议参数、明确的 IDE 父进程链以及可核验的管道输出；WSL 只读识别兼容官方插件来源标记与进程标题变化，终端输出不作为插件通道，交互终端不进入自动终止路径。

## 日志可靠性、临时文件归属与缓存边界

开发版与便携版的日志、配置、账号、业务缓存和临时文件留在各自数据目录内；仅允许 MyGo 的 GPU 着色器缓存使用 Windows 系统缓存目录，继续使用官方发布版本，不维护框架补丁。
开发态未设置日志级别时默认 DEBUG，正式版默认 INFO；显式配置、启动参数和用户在日志页的选择优先，轮转策略变化不撤销临时日志级别。
临时文件自动清理和重置只删除有归属记录且内容校验一致的文件；旧文件、未知文件和被修改文件保留并列入保留清单，不凭目录或文件前缀递归删除。
备份不包含 tmp 与 cache，恢复旧备份时也不还原这两个目录中的临时工作数据。
诊断包先收录崩溃报告，为应用日志与 MCP 日志分别分配空间，并附带截断与遗漏清单；配置无法安全解析时不导出原文。
日志磁盘故障时保留已接受的未写入字节并重试，内存待写缓冲限制为 8 MiB；空间耗尽时明确记录新日志未被接受，避免无限增长或阻塞界面。

同一物理数据目录只运行一个 AgentDeck 实例，不同便携或开发数据目录可独立运行；Windows 单实例协调使用内核对象与仅当前用户可访问的本机命名管道，不在系统临时目录写锁文件。

## 发布并发与失败恢复

发布与历史清理共用远端执行权，并发任务立即提示冲突退出，不自动排队。
同版本同内容自动校验续传并补完发布；文件内容不同必须递增版本，不清空或覆盖同版本目录。

## CMD 文件路径粘贴

CMD 文件路径包含 `!` 时保留当前终端，不猜测可在运行中切换的延迟变量展开状态；提示用户关闭延迟展开后手动粘贴，并提供「复制原路径」按钮，不自动更换 Shell 或执行命令。

## 2026-12-06（北京时间）Windows Terminal 全量深度对标与次世代原生终端工作台决策（用户选择器确认）

基于对 `D:\code\github\windows_terminal` 的 9 域源码级深度对标与零 MyGo 框架补丁约束，经用户 7 项选择器拍板确定以下长期产品与架构决策：

1. **极致满配覆盖范围与死代码清理**：
   - 一次性推进 P0 + P1 + P2 全部零补丁原生特性（显式跳过 DefTerm COM 劫持、Azure Cloud Shell、VT52/DRCS/VT420 宏、动态 GIF 与彩虹边框等非目标项）；
   - 彻底清理 `modules/terminal/ui` 中历史废弃文件 `widget.go` 与 `highlight.go`（-2,247 LOC），统一主终端、代码工作台嵌入式终端与 SSH 终端的三端能力对等（共享 `termkit` 粘贴/链接防护、快捷键、音效与主题内核）。
2. **ConPTY 底座、OSC 全协议栈与零污染 Shell 集成 (`internal/drivers/terminal/kit`)**：
   - **ConPTY 增强**：外置现代 `conpty.dll` 自动启用 `PSEUDOCONSOLE_GLYPH_WIDTH_GRAPHEMES (0x08)`（低版本安全回退 `0`）；每次启动/重连均经 Windows 4 层注册表实时重载环境变量并自动注入 `WT_SESSION` / `WT_PROFILE_ID`（`WSLENV` 自动过滤 `PATH` 防止污染）；
   - **OSC 状态机**：内置 `TerminalStreamSniffer` 实时解析 `OSC 9;4` 任务栏进度（多窗格优先级聚合）、`OSC 9;9` / `OSC 7` 工作目录追踪、`OSC 9;12` / `OSC 99` 通知、`OSC 133` Shell Integration 命令标记、`OSC 1337`（`SetUserVar` / `ClearScrollback`）与 `OSC 9001` 主题提示，并内置环形命令历史与命令缺失 Quick Fix 联动环境管理；
   - **零污染 Shell 集成**：默认开启会话级临时初始化脚本自动注入 PowerShell、WSL bash/zsh 与 Git Bash 的 `OSC 133` 提示符标记（绝不修改用户 `~/.bashrc` / `~/.zshrc` / `$PROFILE`，设置可开关）；
   - **配置与生态**：兼容 Windows Terminal JSON Fragment 扩展与 `updates` GUID 补丁、多渠道 `pwsh` 自动发现与版本降序排序、Visual Studio DevCmd/DevShell、以及 `~/.ssh/config` 远端 Profile 发现；支持 `agent_deck term <cmd> ; <cmd>` 串联复合命令与 `\;` 转义。
3. **粘贴安全、超链接防钓鱼与 `closeOnExit` 进程重连防护**：
   - **粘贴防护**：强制剥离危险 C0/C1 控制字符（关闭 PSReadLine `Shift+Insert` 绕过通道）、支持首尾空白修剪、`multiLinePaste = automatic` 与 `largePaste`（>5 KiB）安全确认弹窗（最多 512 字符预览，关闭后即时清零）；
   - **链接安全**：`safeUriSchemes` 白名单校验、默认拦截远程 UNC（放行本地 WSL `\\wsl$\`/`\\wsl.localhost\`）、`%PATHEXT%` 可执行文件二次确认，以及底部 `HoveredLink()` 预览条配合 `golang.org/x/net/idna` 的 IDN Punycode 仿冒域名告警；
   - **退出与重连 (`ReconnectableConn`)**：完整实现 `closeOnExit` 四档（`never` / `graceful` / `always` / `automatic`，默认 `never`）；进程退出保留历史输出，按 `Enter` 发送 `DECSTR` 原地热重建 ConPTY 而不丢回滚历史，按 `Ctrl+D` 关闭窗格；同步支持只读模式与右侧 VT 原始字节流调试分屏（Debug Tap）。
4. **会话持久化、150 项撤销关闭与多窗口形态**：
   - **会话恢复**：默认开启 `layout_and_content`（每 5 分钟定时与退出落盘至 `<DataRoot>/state/`，重启还原递归分屏树、CWD 与带 `[Restored <timestamp>]` 分隔线的 ANSI 历史输出，单窗格设上限且**严禁持久化管理员提权窗格内容**；可在设置切换 `layout_only` 或 `off`）；内置 150 条 `Ctrl+Shift+T` 撤销关闭栈；
   - **Quake 与 Tab 撕出**：提供轻量顶部 50% 失焦自动隐藏并跟随鼠标显示器的 Quake 下拉终端（全局热键可自定义），以及不杀 ConPTY 的原生实时 Tab 撕出独立窗口与一键归位主窗能力；
   - **UAC 提权隔离**：主进程始终保持普通用户权限以保护 Windows OLE 拖拽能力，提权 Profile 经 `--elevated-terminal` 启动独立受管提权终端窗口并标注 UAC 盾牌徽章。
5. **交互效率、Kage 视觉质感与系统深度集成**：
   - **49 项快捷键与命令面板**：`kit/fuzzy` 引入 fzf V2 Smith-Waterman 模糊匹配与高亮；命令面板支持中英双语匹配（`LanguageNeutralName`）、实时主题预览与 `Esc` 无痕回滚、以及 `>` 内联终端复合命令模式；支持全部 49 项终端动作、`unbound` 显式解绑、`multiple_actions` 宏序列、冲突检测与四向几何分屏焦点/互换；
   - **富文本复制与 Markdown 联动**：支持 `CF_HTML` + `RTF` + 纯文本同步写入系统剪贴板；Chat / Sessions / MCP 规则的 Markdown 代码块内置一键「粘贴到终端（绝不自动追加回车）」与「在新终端运行」；命令向导抽屉自动向上发现项目级 `.deck_snippets.json` / `.wt.json` 片段；
   - **视觉与系统入口**：默认开启柔和的 `unfocusedAppearance` 非聚焦窗格降亮；内置 Retro CRT 与 Soft Glow Kage GPU 着色器、Mica / Acrylic / Mica Alt 亚克力材质与透明度调节、静态自定义背景图、可视化响铃闪烁与自定义 WAV 铃声列表（均默认关闭、一键启用）；集成 Windows 任务栏进度、Jump List、DWM 边框着色与 HKCU/NSIS 资源管理器右键「在此处用 AgentDeck 打开」菜单（16 语安装包可选组件 + 卸载自动清理）。
6. **WSL 零污染引导加固与单项目目录多终端兼容 (`shell_integration.go` + `code_workspace/ui/multi_terminal.go`)**：
   - **WSL 启动零污染引导**：统一改用 `wsl.exe -e /bin/sh -c`（`--exec`）直连 `/bin/sh` 杜绝 `wsl.exe --` 经外层登录 Shell 二次展开 `$ad_sh` 引发的退出码 126 失败；`zsh` 提示符使用 `$'\e]133;A\a'` 真实 ESC 字节，且 `.zshenv`/`.zprofile`/`.zshrc` 均经临时文件原子 `mv -f` 替换消除并发多终端启动竞态。
   - **单目录高密度多终端组织与防挤压**：同目录同类终端自动分配最小空闲编号（`#2`/`#3`…）并支持双击/右键内联重命名；修复 Dock/Canvas 层叠（Cascade）滑动窗口定位偏移并对 Vertical/Spine 实施上限收折（顶部统一保留可滚动层条，确保活跃终端始终保留 ≥65% 可视面积）；画布项目区支持「按环境 / 按角色 / 按子目录」拆堆与 2–4 列自适应多列平铺网格。
   - **智能护航与高频操控**：`termkit.AdaptiveScrollbackBytes` 按总窗格数自适应回滚缓冲（1–8 个 32 MiB、9–16 个 8 MiB、17+ 个 4 MiB）；重启恢复采用「前台 1 个立即拉起 + 后台其余零进程懒启动待机（点击或错峰批量拉起，提权窗格严禁落盘内容）」；侧栏目录终端数徽章支持一键展开子列表（含模糊过滤、末行预览、跳转聚焦、清理已退出、本目录批量关闭）及单目录多终端编排模板一键保存/复现。
7. **极速冷启动优化、单行合并顶栏极简减法与上下终端坞同步路径隔离（用户选择器确认）**：
   - **启动关键路径加速**：`storage.OpenHub` 四大独立引擎（Turso MVCC / Pebble v2 / DuckDB 2.0 LTS / Zvec + SQLite FTS5）并发初始化（实测开库 `208–424ms → 87ms`）；`termkit.DiscoverProfilesWithOptions` 引入进程内短 TTL 缓存与子探测并发消除 `terminal/ui` 与 `code_workspace/ui` 双次扫描；`gitops.DetectRepoStatusSummary` 增加本地 `.git` 零子进程快速剪枝并省去侧栏徽章多余 `diff --numstat`，配合 `gitWorkspaceUIState` 2 并发信号量与 450ms 首帧错峰，根治多项目（50+ 目录）首帧并发 `git.exe` 风暴；桌面启动期会话恢复先以零开销懒占位完成 `Init`，`RevealInitialWindow` 后异步拉起前台 ConPTY，并将非会话首页的 SQLite 全量会话读取与全局 `RefreshAll()` 错峰挪至首帧显现后执行（`AgentDeck starting → shell initialized` 实测 `390–1750ms → 202ms`，首窗显现 `515ms`）。
   - **垂直高度优先 UI 大减法与合并顶栏**：工作台顶栏由 16 键精简为单行 36px 统一顶栏（10 种布局收进带图标「布局 ▾」下拉菜单，Worktrees/场景快照/隐藏文件收进「更多 ▾」菜单），宽屏终端坞模式直接合并原第二行顶部终端栏至主顶栏、单终端时自动隐藏图层条、上下区「默认预设 + 启动 + 临时启动」合为单键「+ 启动 | ▾」组合键、移除卡片头/叠放条/左侧边栏全部重复入口与多余自明文字（`区 N`、`M 分屏`、`点击置顶`、`叠组 N`、`N 叠` 等），次要操作统一收归右键菜单。

## 2026-12-06（北京时间）「网络检查」全球数据包链路地图、免管理员 MTR、实时外连与 AI 出口体检强化决策（用户选择器确认）

1. **满配四维强化架构（严守 L2 `drivers/sysnet` → L3 `modules/network` → `modules/network/ui` 四层单向依赖）**：
   - **原生免管理员底层探测 (`drivers/sysnet/traceroute*.go`, `connections*.go`)**：Windows 端零 UAC、零黑框子进程直调 `iphlpapi.dll` 的 `IcmpSendEcho`（TTL 1..32 逐跳探测 + 禁 ICMP 终端自动 TCP 回退）与 `GetExtendedTcpTable(TCP_TABLE_OWNER_PID_ALL)` 实时枚举本机 IPv4/IPv6 `ESTABLISHED`/`SYN_SENT` 外连并按进程分类（AI Agents / 代理 / Node / 浏览器 / 其他）。
   - **三层混合 GeoIP + 骨干线路识别 + 离线世界地图真源 (`modules/network/geoip.go`, `world_map_data.go`, `route_trace.go`)**：内置离线世界大陆与主要岛屿闭合轮廓（同时光栅化衍生赛博点阵地图保证像素级对齐）、Cloudflare 80+ 机场码坐标、私网/Fake-IP(`198.18.x`) 智能本地锚定、权威骨干与云厂线路标签识别（`CN2 GIA` / `CT 163` / `CU 9929` / `CU 4837` / `CMI` / `Cloudflare` / `AWS` / `Google` / `NTT` 等），异步批量公共 GeoIP/ASN 补全（`ip-api.com/batch` + `ipwho.is` 降级）并复用 Pebble v2 KV 24h 持久化缓存。
   - **双风格原生 GPU 交互世界地图 (`modules/network/ui/map_canvas.go`, `view_map.go`, `map_state.go`)**：在「网络检查」新增独立「链路地图」子页签（第 2 位），内置 **路由追踪 MTR / 连通性全景飞线 / 本机实时连接** 三模式切换与 **「精密矢量轮廓 / 赛博点阵」** 双离线底图热切；支持大圆弧线跨日期变更线拆段、60fps 动态彗星尾流光数据包粒子（暂停或空载严格零动画帧唤醒）、鼠标滚轮缩放/左键拖拽/一键聚焦、悬停玻璃感浮动详情卡、隐私打码与每跳行内延迟火花图。
   - **出口画像/AI 地区解锁体检与瀑布条联动 (`modules/network/exit_audit.go`, `view_network.go`)**：在「连通性诊断」顶部增加可折叠「网络出口画像与 AI 可用性体检卡」（国内外双出口 Geo/ASN/机房类型、IPv4/IPv6 双栈、HTTP/2、TLS 1.3、TUN/Fake-IP、DNS 泄漏判定及 OpenAI/Claude/Gemini/xAI/GitHub 5 大 AI 服务地区可用性徽章）；每行诊断结果升级为彩色分段瀑布条（DNS/TCP/TLS/TTFB）并附带带文字标签的「追踪 / DNS / TLS / 重测」跨工具一键钻取；全量 75 项新增词条覆盖 16 语及阿拉伯语 RTL 安全镜像。
   - **上下终端坞同步按项目目录隔离 + 右键双坞启动**：宽屏终端坞默认开启上下区同步按当前选中项目目录隔离（`BottomScopeProject = true` + `ScopeInitialized` 迁移，各目录独立记忆顶部活跃卡片与底部活跃区，切换路径即切至干净独立终端工作区、原路径终端后台保活，支持一键切换「全部项目」）；工作区根目录与子目录/文件右键菜单均提供「在顶部终端坞打开 ▸」与「在底部终端坞打开 ▸」（含默认预设与完整 Windows/WSL/Agent 二级选择）。


## 2026-12-06（北京时间）面向 2025–2026 AI 编程 Agent 新兴威胁的全链路安全加固与提醒体系决策（用户 6 项选择器确认）

针对 2025–2026 年爆发的 TrustFall 仓库配置自动执行、MCP 工具投毒与 Rug Pull、Rules/Skills 隐形 Unicode 后门、Localhost DNS Rebinding / 跨站劫持、第三方中转模型降级与密钥外泄、Agent 死循环烧钱（DoW）及高危 CLI CVE 等真实威胁，按四层同心圆零水平耦合架构全量落地 P0 + P1 + 高性价比 P2 防线：

1. **L0 零业务依赖共享安全原语 (`internal/kit/secguard`)**：
   - 统一收敛隐形 Unicode 扫描与安全剥离（覆盖 Unicode Tags `U+E0000..U+E007F` + 变体选择符补充区 `U+E0100..U+E01EF` + BiDi 双向控制符 + 零宽字符，自动保留文件首 BOM 与合法 Emoji ZWJ 序列）；
   - 静态投毒规则扫描器（提示词覆盖、隐瞒指令、敏感路径外泄指令、`curl|sh` / `irm|iex` / `powershell -enc` / LOLBin / 未锁版本 `npx -y` 与 `uvx`）；
   - 高置信度凭据扫描/脱敏器（PEM 私钥、AWS/GitHub/Anthropic/OpenAI/Google/Slack/Stripe/数据库 URI，过滤占位示例）；
   - 毫秒级有界仓库安全哨兵 `ScanRepoSecurity`（识别 `.mcp.json` / `.claude/settings*.json` / `.gemini/.env` / `.cursor/mcp.json` / `.codex/config.toml` / `.vscode/tasks.json (folderOpen)`、项目规则/技能隐形投毒及未加入 `.gitignore` 的本地 AI 敏感痕迹，并生成内容指纹供信任校验）。
2. **P0 自身安全边界加固（兼容环回零配置、封堵跨站与环境变量泄漏）**：
   - **本地代理网关 (`modules/gateway`)**：移除非本地来源的 `Access-Control-Allow-Origin: *`，拒绝非环回且未入 `allowed_origins` 白名单的浏览器 `Origin`（HTTP 403），环回监听时校验 `Host` 头防御 DNS Rebinding，监听非环回地址（如 `0.0.0.0`）且未启用鉴权/令牌时 fail-closed 拒绝启动；
   - **内置 HTTP MCP Server (`modules/mcp_server`)**：拒绝空 `Host` 与非环回 `Origin`（HTTP 403），`POST /mcp` 与 `/notify` 强制要求 `Content-Type: application/json`（HTTP 415，封堵浏览器简单请求 CSRF），提供可选本机 Bearer Token（`mcp_server_auth_token`，`agent_deck mcp-serve` 与 `notify` 自动透传，设置页支持一键生成/保存/清除并同步写入客户端 JSON 片段）；
   - **Stdio MCP 体检隔离 (`modules/mcp_sync/mcp_audit.go`)**：探测子进程改为最小系统环境变量白名单 + 该 MCP 显式 `Env`，彻底杜绝将宿主 `ANTHROPIC_API_KEY`/`OPENAI_API_KEY`/`AWS_*`/`GITHUB_TOKEN` 泄漏给待体检 MCP；
   - **终端粘贴防钓鱼升级 (`drivers/terminal/kit/paste_guard.go`)**：复用 `secguard` 补齐 Unicode Tags 隐形字符、`powershell -enc`、LOLBin 与未锁版本包执行拦截。
3. **P1 + P2 核心产品安全提醒与防护闭环**：
   - **网关运行时护栏 (`modules/gateway/security_guard.go` + `ui/security_view.go`)**：滑动 60 秒窗口检测同 Agent 高频重复请求/突发 RPM/Token 飙升（默认告警，可一键开关自动 `429` 熔断）、上游响应真实 `model` 与请求模型族/档位比对检测疑似模型降级、非环回 `http://` 明文中转红标、以及发往第三方中转的出站密钥检测（支持「告警 / 自动脱敏 / 拦截 / 关闭」四档，默认告警）；
   - **MCP Rug Pull 指纹 + Rules/Skills 投毒扫描 + 凭据外泄预设 (`modules/mcp_sync`)**：持久化各 MCP 的规范化 `tools/list` SHA256 指纹与工具摘要至 `config/mcp_fingerprints.json`，检测后续定义突变（Rug Pull）展示 Diff 并支持「接受新指纹」，检出高危投毒或 Rug Pull 时同步前强确认；Rules/Skills 编辑器与详情页内置静态扫描告警条与「一键清除隐形字符」（写前自动快照）及同步前确认门禁；安全策略预设新增 `credential_exfil_guard`（屏蔽 `.env`、`~/.ssh/*`、`~/.aws/*`、`~/.kube/*` 与远程管道执行）；
   - **Agent 高危 CVE 安全基线 (`drivers/agents/security_advisories.go` + `modules/agents/ui`)**：内置官方高危 CVE 最低安全版本基线（Gemini CLI `0.39.1` `CVE-2026-12537`、Claude Code `2.1.163` `CVE-2026-54316` 等）并支持可选在线 JSON 订阅（`security_advisories_url`，ETag 缓存 + SHA256 校验，默认离线）；命中时将首页版本胶囊升级为醒目红色「安全更新 · CVE」并展示漏洞详情直达官方更新；
   - **仓库安全哨兵与脱敏环境启动 (`modules/code_workspace/ui`, `modules/terminal/ui`, `drivers/terminal/kit/env_sanitize.go`)**：代码工作台切入项目后台毫秒级扫描并展示顶部非阻塞警示条（审查风险 / 清除隐形字符 / 补全 `.gitignore` / 信任此项目，指纹变动自动失效）；工作台与终端指挥塔启动 AI Agent 前若存在未信任高危仓库配置，弹出确认框提供「脱敏环境启动」（自动剥离 AWS/Azure/GitHub/npm/PyPI 及其他 Agent 密钥并同步清理 WSL `WSLENV` / `unset`，仅保留目标 Agent 自身凭据）或「信任此项目并启动」；全量 72 项新增词条覆盖 16 语并通过 Go AST 架构与多语完整性守卫。

网络检查的 AI 服务体检分别显示连通性与地区验证：未认证的 2xx/401/404/405 只表示接口可达，地区没有服务自身明确错误证据时显示未验证；不使用网页域名、其他服务出口或静态国家名单推断 API 地区限制。
网络检查的实时连接列表与 GeoIP 定位使用独立任务：列表每三秒刷新不取消进行中的定位，切换代理、离开地图或退出时取消对应任务并拒绝迟到结果。

## 2026-12-06（北京时间）全栈极致性能优化与量化防复发体系决策（A1–A6，用户 6 项选择器确认）

经 9 路并发 Agent 全仓审计并经用户通过 6 项最佳实践选择器拍板，按 L0→L4 四层同心圆零水平耦合架构全量落地 5 浪（Waves A–E）改造，并将 8 条高频性能反模式量化红线写入 [AGENTS.md](AGENTS.md) 与 [CLAUDE.md](CLAUDE.md) 长期固化：

1. **核心架构决策（A1–A6）**：
   - **A1（DuckDB 驱动解耦与开发动态链接）**：将 `duckdb-go/v2` 收口至独立驱动包 `internal/core/storage/duckdbdriver`（`cmd/agent_deck` 与需要 DuckDB 的测试按需注册），UI/业务包彻底脱离 `100 MB libduckdb.a` 链接税；开发与测试期经 `app/scripts/fetch_native_libs.ps1` 拉取校验官方 DuckDB v2.0.1 `duckdb.dll` 至隔离目录 `app/lib/duckdb_dev/` 并由 `app/scripts/run_go_dev.ps1` 注入 `-tags duckdb_use_lib`，**Release 构建（`build.ps1` / `package.ps1`）严格保持 100% 静态单文件发布并由 `objdump` 自动守卫零 `duckdb.dll`/`libstdc++`/`libgcc_s`/`libwinpthread` 依赖**（`cmd_guide/ui` 链接耗时 `6,850 ms → 2,486 ms`，`core/storage` 开发链接 `2,428 ms`，Release 构建 `20.33s`）。
   - **A2（SFTP 引擎收口 L2 + 并发流水线）**：统一抽离纯协议引擎至 `L2 internal/drivers/sftp`（删除 `modules/ssh/ui/sftp_*.go` 168 KB 重复实现），默认启用 `UseConcurrentReads/Writes` 并发读写流水线、远端 `head -c | sha256sum` 续传校验（平滑回退）与单次 RTT 目录差异比对。
   - **A3（SSH 终端引擎单锁解耦与缓存）**：重构 `drivers/terminal/emu` 与 `modules/ssh/ui/term_widget`，将 `writeLoop` 与 `streamWriteLoop` 通过异步 TX 队列解耦彻底消除管道死锁，引入内联 FNV-1a 行哈希、静态帧快照缓存（命中 `144.23 µs → 23.56 ns`，**6,122×**）与防抖异步搜索。
   - **A4（3D 官网 `website/` 极速渲染与瘦包）**：热点投影与鼠标视差改用 DOM `ref.style.transform` 零 React 重渲染；移除触发全屏二次渲染的 `transmission` 材质改用单趟 PBR `clearcoat`、合批 `InstancedMesh`（~252 → ~45 draw calls）、暗/亮双 PMREM 缓存复用与定格/离屏自动停 rAF（真 0 FPS）；拆分 `react_vendor` 并全量动态懒加载 `three_vendor` 与 14 份语种 JSON，`nunito_variable.ttf`（276.93 kB）转为子集化 `nunito_variable.woff2`（**79.86 kB，缩小 3.47×**），修复 Nginx `/assets/` 静态命中规则。
   - **A5（`kit/i18n` 懒加载与无反射扫描）**：16 语词表改为按语种 `sync.Once` 懒加载 + 零反射扁平 JSON 扫描器，`errcode.go` 仅查已加载语种（启动解析 `76.50 ms / 48.94 MB / 311,974 allocs → 0.874 ms / 1.41 MB / 157 allocs`，提速 **87.5×**，内存降 **97.1%**，`i18n.T` **11.02 ns / 0 allocs**）。
   - **A6（静置与托盘真 0 Hz 零唤醒）**：`core/instance/broker_windows.go` 改为事件驱动 `WaitForMultipleObjects(INFINITE)` 消除 40Hz 空转轮询；`core/host` 引入可选 `TickNeedChecker` 接口并在 `shell`、`gateway/ui`、`ssh/ui`、`agents/ui`、`network/ui` 接入，窗口隐藏或静置时 0 FPS 重绘。
2. **全链路关键热路径实测提速（Windows 原生工具链，同硬件基线对比）**：
   - **零无谓子进程 / Win32 直调**：`win_tweak.ListDefenderExclusions` `295.34 ms → <1 ms`（**>500×**）、`win_tweak.ListStartupItems` `27.00 ms → 0.519 ms`（**52.0×**）、`software_manager.ScanAppXPackages` `745.26 ms → 17.86 ms`（**41.7×**）、`win_tweak.Service.Scan` `1,291.45 ms → 111.69 ms`（**11.6×**）、`sysnet.ScanListeningPorts` `28.00 ms → 11.00 ms`（**2.55×**）、`30× netproxy.DetectProxyConfig` `1.54 ms → <1 µs`（**>1,500×**）。
   - **存储、协议、搜索与树计算**：`DiskLens` 1M 节点安全筛选 `5.186 ms → 5.005 µs`（**1,036×**）；`Sessions` UTF-8 裁剪由 $O(N^2)$ `902.83 ms` 降至 O(1) 边界线性扫描 `44.61 µs`（2.30 GB/s）；`DuckDB AppendGatewayLogsBatch(200行)` `1,671–2,960 ms → 65.35 ms`（**25.6×–45.3×**）；`DuckDB ReadGatewayLedger(10.4k行)` `73.00 ms → 35.35 ms`（**2.07×**）；`FuzzyRank 5000` MissHeavy `11.87 ms → 0.300 ms`（**39.6×**）/ Hit100 `6.16 ms → 0.550 ms`（**11.2×**）；`applog.RedactString` 清洁日志 `36.1–59.1 µs → 2.32 µs / 0 allocs`（**15.6×–25.5×**）；`storage.EmbedText128(50KB)` `1,912 µs → 442.5 µs`（**4.32×**）；`Anthropic DecodeRequest(4MB)` `52.41 ms → 19.84 ms`（**2.64×**）；`Gateway` 清洁同协议转发实现指针原址零拷贝（`3.4–4.8 µs / 0 allocs`，1.48–1.87 GB/s）。
3. **长期防复发保障**：
   - 在 10 个核心包固化永久 `perf_bench_test.go` 基准套件；`app/arch_guard_test.go` 引入 `sync.Once` AST 缓存（4 项守卫合计 `~0.21s`）；205 个安全隔离单测并行化（`t.Parallel()`）；8 条量化性能红线已固化至 `AGENTS.md` 与 `CLAUDE.md`。

## 2026-12-06（北京时间）「驱动管理」与「垃圾清理」两大独立垂直业务积木架构决策（经 19 个开源仓库审计与 2 轮选择器确认）

完成全网 19 个主流开源驱动管理与清理项目克隆审计（`ref/`，严格规避 GPL/Non-Commercial/EULA 污染，100% 自主净室实现），新增 2 个独立 L3 垂直业务积木挂入「环境与诊断 (`GroupTools`)」，严格保持 **`internal/shell` 零改动**、**黄金可删性（删 1 目录 + 删 1 行注册 = 编译全绿）** 以及 **零回归重构旧模块**：

1. **全新 L0 共享底座与 L2 驱动层**：
   - **`L0 kit/winfs`**：回收站零子进程查询与清空（`SHQueryRecycleBinW` / `SHEmptyRecycleBinW`）、`BitBucket\Volume\{guid}` 策略/容量预检、COM `IFileOperation`（`FOFX_RECYCLEONDELETE`）、句柄级零 TOCTOU 安全删除（`GetFinalPathNameByHandleW` + `FileDispositionInfoEx`）。
   - **`L0 kit/winelev`**：编译期白名单受限提权任务调度（`--internal-elevated-op`），基于受限 DACL Named Pipe + 事件驱动 `WaitForMultipleObjects(INFINITE)` + 父 PID 与请求 SHA-256 摘要校验 + `KILL_ON_JOB_CLOSE` Job Object，内置零 PowerShell 的 `srclient.dll!SRSetRestorePointW` 系统还原点创建。
   - **`L2 drivers/hwids`**：嵌入压缩离线 `pci.ids.gz` / `usb.ids.gz` / `pnp.ids.gz`（按需 `sync.Once` 懒加载，查找 `436 ns/op`），按设备绑定子系统 ID 并精准处理 Windows `SUBSYS_<SubDev><SubVen>` 反序，映射主流硬件原厂官方支持门户。
   - **`L2 drivers/windrv`**：零子进程原生 `drvstore.dll`（带双读 `ClassGuid` ABI 布局自检，校验失败自动降级只读）+ `cfgmgr32.dll` 硬件枚举与设备启停/幽灵清理 + `wintrust.dll` Authenticode 验签 + `newdev.dll!DiRollbackDriver` 回滚 + WUA COM 官方更新频道 + 按需 Microsoft Update Catalog 客户端（ASP.NET PostBack 按 `LastUpdated` 降序 + 7 天跨分支防回滚 + 微软下载域名白名单 + CAB 解包与 `.cat` 验签 + HWID 匹配）+ SHA-256 清单备份/还原。
   - **`L2 drivers/winclean`**：内置 100% 自研零注册表规则、强保护路径/Reparse Point 防御、20+ 语言冷项目构建产物扫描器（`nextTo` + `contains` + `pnpm` 硬链接提示）、外部 `Winapp2.ini` 零注册表 + 55+ 高危词净化过滤器、原生 STA COM `IEmptyVolumeCache2` 白名单处理器、SCM 启停 `wuauserv`/`bits` 清理 `SoftwareDistribution\Download`、以及四重门控 + `msi.dll`/注册表双源 + 128 位 `FILE_ID_INFO` 的孤儿 MSI/MSP 隔离区扫描与还原。
2. **L1 跨模块窄端口与 L3 独立积木**：
   - 在 `core/host/domain_ports.go` 扩展 `EcoCachePort`（由 `env_manager/ui` 注册）与 `DiskLensBridgePort`（由 `disk_lens/ui` 注册），通过事件总线 `DriverStoreChangedEvent` 实现双向联动而不产生任何 L3 水平 `import`；
   - **`modules/driver_manager`（`host.ModuleDrivers`，`Ctrl+Shift+M`）**：纯官方路线（零第三方私服），提供「硬件与设备 / DriverStore 仓库 / 官方更新 / 备份与还原 / 问题诊断」5 子页签与侧滑详情抽屉；
   - **`modules/junk_cleaner`（`host.ModuleCleaner`，`Ctrl+Shift+J`）**：分级透明清理（安全推荐 / 需人工确认 / 开发冷构建产物 / 重型系统维护 / 记录与规则），明确承诺「零注册表清理 / 严格保留登录态与 AI 记忆 / 默认先入回收站」；
   - 全量新增 368 条 `t_*` 词条同步补齐全部 16 种语言并通过 Windows 原生 `go vet`、16 语完整性与 AST 架构门禁、无头 GPU（Light/Dark/RTL）渲染测试及 `-tags mygo_noinspector` 实机构建冒烟验收。

普通垃圾清理确认后关闭确认弹窗，在主页面展示进度、取消入口与完成报告；取消必须等待后台实际收尾，期间禁止重复清理或启动遮挡取消入口的扫描。
驱动安装、还原、MSI 隔离及重型维护执行期间，主动退出必须等待任务完成；宿主不得通过重试保存或放弃退出绕过执行中的任务，也不因用户主动退出而中断系统变更。

## 2026-12-07（北京时间）代码工作台子项目智能隔离、零跳动 VS Code 目录树与顶坞批量管理决策（用户 4 项选择器确认）

1. **智能子项目感知与手动容器目录标记（A1，`modules/code_workspace/project_scope.go` + `ui/dock.go`）**：
   - 新增纯逻辑项目特征探测（`ListDirEntriesWithMeta` 在目录扫描同一次 `os.ReadDir` 中复用结果、零额外系统调用，识别 `.git`、`go.mod`、`package.json`、`Cargo.toml`、`pyproject.toml`、`pom.xml`、`*.sln` 等项目标记）；
   - 工作区根目录或嵌套目录若本身不含项目标记、且存在直接子目录（或右键手动设为「项目集合容器」`ContainerFolders`），自动将直接子目录视为独立子项目并支持多级嵌套容器；浏览普通源码子目录（如 `app/internal`）仍保持所属项目终端上下文不丢失，遇独立 `.git` 子仓、右键「聚焦本目录终端」（`ScopedSubDirs`）或该目录已存在专属终端时精确聚焦该子目录；
   - 上下终端坞同步升级为项目/子项目双层作用域隔离与记忆（`activeDockScope`），跨 Windows 路径、WSL `/mnt/<drive>` 与 `\\wsl.localhost\<distro>` 统一精准配对；空子项目即刻呈现对应子项目名的洁净启动引导视图。
2. **零跳动 VS Code 风格虚拟化目录树与 Sticky Scroll（A2 + A3，`ui/sidebar_tree.go`）**：
   - 根治目录树展开点击位偏移：展开状态键按工作区根目录作用域隔离（`dir::<folderID>::<path>`，消除同一路径既作独立根目录又作容器子目录时的联动展开跳动）；采用虚拟化 `ui.List` + 版本号缓存拍平行模型（`TreeRevision`，热路径缓存命中 `0 allocs/op`）+ 行键锚定滚动补偿 + 固定均匀行高与占位边框 + 会话内 `FolderSortRecent` 行序稳定锁；
   - 补齐 VS Code 缩进参考线、顶部浮层粘性父级标题（Tree Sticky Scroll，最多 4 层、覆盖渲染杜绝视口高度抖动）、一键全部折叠、单次点击展开、以及根目录与子目录完全一致的终端计数/状态徽章与可展开行内终端子列表。
3. **顶部终端坞工作区内一键批量关闭、叠放卡内 `+ 标签` 恢复与左上角版本号（A4，`ui/dock.go` + `ui/stack_styles.go` + `ui/view.go` + `shell/layout.go`）**：
   - 顶部终端坞图层条新增带文字标签的「关闭顶部 ▾」（同步收口至顶栏「更多 ▾」、「+ 启动 ▾」与顶部模式胶囊右键菜单），明确区分「关闭当前范围顶部终端 / 关闭本工作区全部顶部终端 / 仅清理已退出」，运行中进程弹出二次确认且严格隔离后台其他工作区；
   - 恢复叠放终端卡片头与底坞卡片可见的带文字标签「`+ 标签` | `▾`」组合按钮，支持一键新建同卡多 Tab 并切换；
   - 控制台侧栏、代码工作台侧栏及侧栏收起态顶栏左上角统一展示单整数应用版本号徽标（`updater.DisplayVersion()`），全部 18 条新增词条完整覆盖 16 语种。
4. **三端统一终端滚动条可配置、工作区默认显示点文件、Git 忽略着色与 Jenkinsfile 语法高亮（用户 3 项选择器确认）**：
   - **三端统一终端滚动条（`core/config` + `drivers/terminal/kit/scrollbar_tracker.go` + `drivers/terminal/theme/scrollbar.go` + `modules/ssh/ui/term_widget.go`）**：`TerminalConfig` 新增 `scrollbar_mode`（`always` / `hover` / `hidden`，默认 `always`）、`scrollbar_width`（`4..20` DIP，默认 `10` 对应 14px 轨道）、`scrollbar_style`（`rounded` 圆角胶囊 / `square` VS Code 直角贴边）与 `scrollbar_track`（`auto` / `always` / `hidden`）；主终端与代码工作台通过零分配 `ui.Themed` 派生主题注入 MyGo 原生 `ScrollbarStyle` 并辅以无闪烁 `DrawOver` + 轻量 `ScrollbarTracker` 实现「始终显示」接力绘制（零框架补丁），SSH 终端同步接入配置并补齐鼠标拖拽滑块与轨道跳转；外观中心「光标与交互」新增实时可预览配置卡并在代码工作台「更多 ▾」提供直达入口。
   - **工作区开发者友好默认文件树（`modules/code_workspace/types.go` + `ui/sidebar_tree.go`）**：默认显示全部 `.` 开头点文件与目录（`.env`/`.gitignore`/`.github`/`.vscode`/`.claude` 等），仅默认隐藏 `.git` 内部目录（对齐 VS Code），旧工作区经 `ShowHiddenInitialized` 自动迁移生效；菜单支持独立切换「隐藏文件」与「显示 .git 内部目录」。
   - **纯 Go `.gitignore` 规则引擎与容器子仓着色（`drivers/git/gitignore.go` + `modules/code_workspace/ui/git_state.go`）**：零子进程实现完整 `gitignore(5)` 语义（`.git/info/exclude`、根与多级子目录 `.gitignore`、`!` 反选、`/` 目录限定、`**` 通配与祖先目录短路），后台异步加载确保 `View()` 零磁盘 I/O；同步支持容器目录内嵌套子项目 Git 仓库自动识别与祖先目录脏态向上传播，命中忽略的文件/目录与图标自动灰显降权。
   - **Jenkinsfile / Groovy 等开发格式高亮（`modules/code_workspace/ui/editor_lang.go` + `core/uikit/file_icons.go`）**：补充 `Jenkinsfile`/`Jenkinsfile.*`/`*.jenkinsfile`/`*.groovy`/`*.gradle`（保留 `.gradle.kts` 为 Kotlin）、`.gitignore`、`.env*`、`PowerShell (.ps1/.psm1/.psd1)`、`Dockerfile.*` 与 `Makefile.*` 的完整词法高亮、括号配对与图标映射，新增 23 条词条完整覆盖 16 语。

## 2026-12-11（北京时间）Agent 全形态安全卸载与全生命周期管理决策（用户 4 项选择器确认）

对标各 Agent 官方 CLI / 桌面端 / 插件卸载规范及 `cc-switch` 归属核验与防误删实践，在严格保持四层单向架构与 `internal/shell` 零改动前提下，落地覆盖全部 39 个单一形态内置 Agent 与自定义纳管条目的安全卸载与官方安装/重装闭环：

1. **驱动层官方卸载元数据与全量校准（`L2 internal/drivers/agents/contract` + 11 Tier-1 + 28 Tier-2 驱动）**：
   - 在 `contract/interfaces.go` 新增可选接口 `LifecycleSpecDriver` 与 `UninstallSpec`（声明官方 npm/pnpm/Bun/Homebrew/WinGet/MSStore/Scoop/uv/pipx/pip 包名、VS Code 扩展 ID、自卸载/预停服务参数、官方原生布局类型、专属配置目录、兄弟共享关系与软件管理检索词），全量接入全部 39 个内置 Agent；同步校准 `codex` / `omp` / `antigravity_cli` / `mcode` / `dsh` 的官方安装与版本源规格。
2. **多安装副本探测、严格归属核验与防 TOCTOU 安全执行引擎（`drivers/agents/uninstall*.go`）**：
   - 跨 Windows（PATH + nvm/fnm/npm/pnpm/volta/scoop/bun/cargo/winget/原生目录、IDE 扩展目录、零子进程注册表 + MSIX `AppModel\Repository\Packages`）与 WSL（单脚本探测）全量枚举安装副本并标记 `PATH 默认` 与 `被遮蔽` 冲突；**发现多副本时强制由用户显式单选，严禁默认预选或批量删除**；
   - 执行前严格校验 `package.json` 归属与入口引用（拒绝项目本地 `node_modules/.bin` 与无关脚本）、Homebrew 公式优先拦截（绝不误走 npm）、OpenClaw 预停后台服务、Hermes 安全自卸载（仅 `uninstall --yes`，绝不传 `--full`）、PE/ELF/Mach-O 魔数头 + 官方原生布局白名单（含 Grok 多版本清理与 `installer=npm` 提示、OpenCode `opencode2` 内容精确校验）、以及执行前计划重算与 canonical 路径二次核验（防 TOCTOU），流式执行全部托管于 Windows Job Object (`KILL_ON_JOB_CLOSE`) 并于完成后失效发现缓存自动重扫。
3. **默认保留配置与可选专属配置清理（`drivers/agents/uninstall_cleanup.go`）**：
   - 卸载程序默认 100% 保留配置文件、OAuth 凭据、对话历史与 Skills/Rules/MCP；弹窗提供「默认折叠、全部未勾选」的可选清理区；
   - 任何与同环境已安装兄弟 Agent 共享的路径（如 `codex` ↔ `codex_desktop`、`opencode` ↔ `opencode_desktop`、`openclaw` ↔ `openclaw_desktop`、`cursor` ↔ `cursor_cli`、`kiro` ↔ `kiro_cli`、`antigravity` ↔ `antigravity_cli`、`gemini` ↔ `antigravity` 等）以及系统/用户主目录根路径在前后端双重硬锁；执行清理前必须先通过 `appcfg.CreateSnapshot` 创建快照（快照失败则中止删除），Windows 本地固定卷强制经 `L0 kit/winfs.MoveToRecycleBin` 移入回收站（绝不静默永久删除）。
4. **低噪多入口与完整生命周期体验（`modules/agents/ui/uninstall_modal.go`, `install_modal.go`）**：
   - 收口卡片视图次要按钮至紧凑「更多 ▾」菜单并同步在表格「更多 ▾」、版本更新弹窗底栏与「支持的 Agent」卡片挂载「安全卸载 / 移除纳管」与「官方安装 / 重装」弹窗（桌面程序支持一键跳转 `ModuleSoftware` 深度卸载；支持后台流式安全卸载 + 内置终端执行 + 手动官方命令参考；卸载中阻塞 `Escape` 与应用退出 `WaitOnly`）；新增 67 条 `t_agents_uninst_*` / `t_agents_inst_*` 词条完整覆盖全部 16 语种并通过全部单测、无头 UI 零未追踪信号回归、AST 架构守卫与 Release 编译校验。

## 2026-12-12（北京时间）「更新记录」删除与孤立快照清理、全仓 Diff 差异小地图及退出竞态崩溃修复决策（用户 4 项选择器确认）

1. **「更新记录」三件套删除与可选孤立快照清理（`core/config/changelog.go` + `core/storage/core.go` + `modules/settings/ui/history_delete.go` + `view_history.go`）**：
   - 在 `ChangeLogBackend` 与 `CoreDB` 补齐分批事务删除（单批 ≤400 规避参数上限）与清空 API，并修正 `CoreDB.ListChangeRecords(0)` 返回全量记录以与 JSONL 回退一致；新增只读孤立快照预检 `PreviewOrphanSnapshots` 与带安全边界的 `DeleteChangeLogsWithOptions` / `ClearChangeLogsWithOptions`。
   - 界面落地完整三件套入口：详情卡「删除记录」+ 列表行右键菜单、顶栏「多选」批量勾选操作条、以及位于稳定外层作用域的「清理 ▾」弹出菜单（当前筛选结果 / 7 天前 / 30 天前 / 已失效不可回退记录 / 清空全部）；顺手修复分类筛选对 `config`/`raw`/`mcp`/`rule`/`gateway` 真实类别的匹配兼容、`HistoryFeature.OnRoute("wintweak")` 跳转筛选，以及 `changeLogGen` 代际号防迟到 `reloadChangeLogsAsync` 复活已删除记录。
   - 统一通过独立模态弹窗 `overlayHistoryDeleteModal` 二次确认，**默认不勾选**孤立快照清理（保留本地快照），勾选时异步统计并仅清理不再被任何剩余记录引用的 `snapshots/` 内普通非符号链接文件，双重硬锁永久保护 `baseline.*` 初始备份与真实配置文件。
2. **全仓 6 处 Diff 视图统一 GPU 差异小地图与上下处跳转（`core/uikit/diff_minimap.go` + `editor_minimap.go` + 全仓 6 处 Diff 接入）**：
   - 新增共享原生 GPU 差异小地图 `uikit.RenderDiffWithMinimap`（~58px 宽，复用全局 `EditorMinimapVisible`/`EditorMinimapRev` 开关与 `config.toml` 配置）：分栏模式呈现左旧（红删）/右新（绿增）双轨代码缩略轮廓，统一模式呈现单轨红绿色带，右侧 4px 高对比总览刻度轨（红/绿/红绿双拼）与折叠分隔线感知，借助 MyGo `DiffState.OnView` 同帧同步重绘，静置 0 FPS、零轮询、零未追踪信号读（`tt.Untracked() == 0`），支持点击定位、滑块拖拽、滚轮转发与 `Ctrl+滚轮` 缩放；配套紧凑「上一处 / 下一处 + 变更块数 + 小地图」导航条 `uikit.RenderDiffHunkNav`。
   - 全仓统一接入全部 6 处 `editor.DiffView`（更新记录完整 Diff + 摘要视图 `RenderEditorWithMinimap` 增删着色、Agent 编辑抽屉 Diff、工作台 Git 审查 / 文件历史 / 文件对比 / 外部修改冲突 Diff），并新增 38 条 `t_diff_*` / `t_history_*` 词条完整覆盖 16 语。
3. **退出阶段 `fatal error: concurrent map writes` 崩溃根因修复（`shell/app.go` + `core/uikit/reactivity.go` + `modules/code_workspace/ui/module.go`）**：
   - 修复实机崩溃日志（`native_stderr_*`）定位到的退出竞态：`shell.(*App).UpdateUI` 在退出期间 `a.win.IsDestroyed()` 变为 `true` 后误落入 `else { safe() }` 分支，导致多个退出的 ConPTY 终端 goroutine 并发写 `uikit.pendingRevs` 触发不可恢复的 `concurrent map writes`；现通过 `App.shutdownAtomic` + 销毁窗体静默丢弃、`code_workspace.updateUI` 检查 `quittingAtomic` 与 `uikit.batchMu` 轻量互斥三重加固彻底根除。

删除更新记录时保留剩余记录完整 Diff 所需的历史快照；原版本已缺失时保留当时摘要并明确提示，不用更晚版本替代。
更新记录「清空全部」以打开确认弹窗时的记录名单为准；预览与删除使用同一份名单，之后新增的记录全部保留。

IDE 扩展按 IDE 与 Profile 分别列出并显式单选卸载；其他 Profile 仍使用扩展或清单无法确认时锁定共享配置清理，共用默认扩展列表及应用级扩展不执行会连带影响其他 Profile 的单选卸载。

## 2026-12-15（北京时间）全链路拖拽文件打开与 VS Code 高频编辑能力对齐决策

围绕「全窗口无缝拖入打开文件/文件夹」与「MyGo 1.0 原生 GPU 编辑器能力释放」落地端到端增强，严格保持四层单向架构、零子进程热路径与 16 语全量一致：

1. **全链路文件拖拽与 CLI/EXE 打开通道（`core/host/domain_ports.go` + `shell/{app,desktop}.go` + `main.go` + `modules/code_workspace/ui/drop_open.go`）**：
   - 在 `CodeWorkspacePort` 扩展 `HandleDroppedPaths(paths []string)`，壳层 `AttachWindow` 注册窗口兜底 `win.OnFileDrop`（优先让给内层精确落点，受 `HasBlockingModal` 保护），`app/main.go` 补齐冷启动与 `OnSecondInstance` 的多位置路径参数解析（支持直接拖到 `agent_deck.exe` 与 `agent_deck open <paths...>`）。
   - 主编辑器与右侧分屏挂载 `OnFileDragOver` / `OnFileDragMove` / `OnFileDrop` 与内部 `treeEntryDrag` / `editorTabDrag` 拖放及实时双区 GPU 浮层提示（左侧 72% 直接打开、右侧 28% 直接右侧分屏）；编辑器落点对 `package.json`/`Cargo.toml`/`go.work` 等源码清单直开编辑不再劫持入工作区导入，混合拖入同时处理文件夹与文件，只读/损坏工作区仍允许打开外部文件，单次批量拖入上限 24 个并自动解除预览态；对比 Diff 弹窗同步支持拖入 1~2 个文件即刻比对；修复侧栏混合拖放丢失普通文件及 Quick Open 异步建索引丢失 `:行:列` 解析的问题。
2. **VS Code 第一梯队高频能力补齐（纯 Go 零子进程 + 原生 GPU 编辑器钩子）**：
   - **文件生命周期、多编码与超大文件切片（`code_workspace/encoding.go` + `ui/editor_files.go`）**：支持 `Ctrl+N` 新建未命名草稿（持久化恢复 `Untitled`/`Encoding`/`CustomLang`）、`Ctrl+O` 系统多选打开、`Ctrl+Shift+S` 另存为；基于 `golang.org/x/text` 自动识别与状态栏互转 UTF-8 / UTF-8 BOM / UTF-16 LE & BE（消除 UTF-16 二进制误判）/ GB18030 / GBK / Shift-JIS / Windows-1252；超过 10 MiB 的大文件提供 2 MiB 开头/末尾只读切片预览并禁止误覆盖原文件；`Ctrl+P` 融合 MRU 最近打开文件（含外部拖入独立文件）置顶排序。
   - **轻量 IntelliSense、实时静态诊断、问题面板与书签（`code_workspace/{diagnostics,workspace_symbols}.go` + `ui/editor_intel.go`）**：完整接入 MyGo `editor.State` 原生 `OnCompletion`（文档符号 + 关键字 + 缓冲标识符）、`OnDefinition`（`F12`/`Ctrl+Click` 多候选选择器）、`OnHover`、`SetDiagnostics`（纯 Go 零子进程校验 Go/JSON/JSONC/TOML/YAML/XML/括号平衡 + TODO 提示）与 `OnGutterClick`/`GutterMarks` 行号书签；新增 `Ctrl+T` / `Ctrl+P #` 工作区全局符号检索、`Shift+F12` 查找引用、`Ctrl+Shift+M` 问题与书签面板、`F8`/`Shift+F8` 问题步进与 `Ctrl+Alt+K` / `Alt+F2` 书签操作。
   - **编辑器视图控制、丰富右键菜单、Markdown 实时分屏预览与禅模式（`ui/editor_commands.go`）**：接入状态栏视图菜单（绝对/相对/隐藏行号、空白字符模式、80/100/120 列宽参考线、缩进参考线、单标签只读锁）、右键上下文子菜单（大小写/命名风格转换、行排序/去重/反转/合并/清理尾空格、多级代码折叠、多光标选区）以及 Markdown 左右实时分屏预览与 `Ctrl+Alt+Enter` 禅模式（一键收起侧栏切纯代码并可无损还原），新增 87 条词条完整覆盖全部 16 语种。

## 2026-12-15（北京时间）VS Code 四大核心支柱全量补齐决策（文件与窗口 / 编辑体验 / 按需 LSP 代码智能 / 本地历史与合并冲突）

在零新增 `internal/shell` 改动与严格遵守四层单向架构前提下，一次性补齐 VS Code 四大核心支柱能力，并保持零安装包膨胀与 16 语种全量一致：

1. **文件与窗口全量：独立悬浮编辑器窗口 + 远端 SSH/SFTP 工作区挂载（`code_workspace/remote_uri.go` + `ui/{editor_tearout,remote_workspace}.go`）**：
   - **独立弹出编辑器窗口**：任意已打开标签可右键或经命令面板「弹出为独立窗口」（`TearOutEditorTab`），新窗口与主窗共享活体 `*editor.Buffer` 实时双向同步，完整保留 IntelliSense/Vim/合并冲突行内条，支持置顶切换、拖入打开文件与关闭自动吸回主窗。
   - **远端 SSH 工作区无缝挂载**：经 L2 `sshcore.WorkspacePort` / `sshcore.RemoteFilePort` 与 `drivers/sftp` 连接池实现零横向耦合，通过规范 URI（`ssh://<hostID>/<posixPath>`）将远端目录直接挂入侧栏工作区树（显示 `SSH` 徽标、支持目录浏览、直开编辑、原子 SFTP 回写、本地历史快照与一键打开同主机 SSH 终端），`ListHostsMeta()` 列表零 DPAPI 解密开销。
2. **编辑体验全量：原生 Vim 模式 + `.editorconfig` 继承 + Emmet + VS Code `.code-snippets` + 多光标修饰键（`code_workspace/{editorconfig,snippets,emmet,vim_engine}.go` + `ui/editor_vim.go`）**：
   - **Vim 模态编辑**默认关闭、状态栏一键热切并持久化，支持 Normal/Insert/Visual/V-Line/Replace/`:Ex`（`:w`/`:wa`/`:q`/`:q!`/`:wq`/`:x`/`:<行号>`/`:vs`/`:sp`/`:noh`）与 `/`/`?` 查找、计数/操作符/文本对象（`di"`/`ciw`/`dd`/`yy`/`p` 等），自动切换块状/竖线/下划线光标并在非 Insert 态关闭系统输入法（`NoInputMethod`）。
   - **`.editorconfig`** 严格按官方规范自底向上合并（`root=true`、全量 glob、mtime+size 缓存、`unset`），自动生效缩进/列宽参考线及保存期去尾空格与末行换行。
   - **Emmet & 代码片段**默认开启：HTML/JSX（自动 `className`）/CSS 缩写支持 `Tab` 键直接展开为原生可跳转占位符模板（`editor.ParseSnippet` + `InsertSnippet`）；内置 Go/TS/JS/Python/Rust/Markdown 片段并兼容加载 `<DataDir>/snippets/` 与项目 `.vscode/*.code-snippets`（JSONC）；支持多光标点击修饰键（`Alt` ↔ `Ctrl/Cmd`）及智能扩大/缩小选区与上下加光标菜单。
3. **代码智能全量：零体积内置 LSP 3.17 客户端 + 按需下载扩展管理器（`L2 drivers/lsp/*` + `ui/{editor_lsp,lsp_extensions_modal}.go`）**：
   - 严禁随安装包捆绑任何语言服务器二进制；L2 `drivers/lsp` 提供纯 Go 双向 JSON-RPC 2.0 客户端、`CREATE_NO_WINDOW` + Windows Job Object 子进程防孤儿守卫、单飞连接池与官方 8 大语言服务注册表（`gopls`/`vtsls`/`pyright`/`rust-analyzer`/`clangd`/`yaml-language-server`/`vscode-langservers-extracted`/`lua-language-server`）及自定义 LSP 配置。
   - 优先零子进程探测复用系统 `PATH`，缺失时可在扩展管理器内一键按需安装至隔离目录 `<DataDir>/lsp_servers/<id>/`（含 Zip-Slip 安全校验与 250 MiB 上限）或安全卸载；未安装时静默无缝回退内置纯 Go 静态智能。
   - 全面打通 LSP 补全（含 Snippet）、悬停、定义/类型定义/实现、`Shift+F12` 语义引用、`F2` 跨文件重命名（自动写盘前录制本地历史）、`Ctrl+.` 快速修复/代码操作、GPU 原生 `Inlay Hints`、`Ctrl+Shift+Space` / `(` `,` 签名提示、LSP 格式化与 `Ctrl+T` 工作区符号融合；无头单测模式严禁冷启宿主 LSP 进程以杜绝临时目录占用。
4. **本地历史与比较全量：持久化 Local History 时间线 + Git 2-Way / diff3 3-Way 行内合并冲突解决器（`code_workspace/{local_history,merge_conflicts}.go` + `ui/{editor_history,editor_conflicts}.go`）**：
   - **Local History** 采用 `<DataDir>/local_history/<sha256(PathKey)>/` 按文件分桶 gzip 压缩留档（SHA-256 去重、单文件 5 MiB 上限、默认 30 天 & 50 版本滚动清理），在保存/另存/重命名/冲突解决/还原前自动落盘，覆盖非 Git 及外部拖入文件，支持任意双版本或对比当前内容的双侧 GPU Diff 与一键还原。
   - **Git 合并冲突行内解决**：自动解析标准 2-Way 与 diff3 3-Way 冲突块，借助 MyGo `editor.Block` + `LineBackgrounds` 在每个 `<<<<<<<` 上方直接渲染可点击行内操作条（采用当前 / 采用传入 / 保留双方 / 对比差异）及顶部一键批处理横幅，所有解决操作均保留标准撤销栈并自动留档本地历史；新增 90 条 `t_*` 词条完整覆盖全部 16 语种并通过 `internal/kit/i18n` 与全仓 AST 架构守卫验证。

## 2026-12-15（北京时间）代码工作台 86 项数据安全、SSH/SFTP、LSP 3.17 与异步链路全量加固决策

围绕独立只读审查识别的全部 86 项问题（含 11 项 P0 数据丢失风险与 75 项 P1/P2 协议、远端、编辑与并发缺陷），确立以下长期工程铁律并纳入全量端到端回归测试守卫：

1. **P0 零数据丢失铁律（保存、另存为、远端原子写、浮窗同步与 LSP 事务性）**：
   - **大文件只读切片另存为保护**：切片预览另存为默认导出新文件名（`<stem>_<head|tail><ext>`），严禁覆写原大文件路径；另存为目标若对应另一已打开且有未保存修改的标签，必须先经明确确认并为目标留档本地历史后再替换，绝不静默丢弃他人草稿。
   - **远端 SSH/SFTP 冲突检测、原编码保真与严格原子写**：远端保存统一执行 `checkRemoteCodeTabExternalConflict`（检测他人修改与外部删除，拒绝静默覆盖或重建）；读写保留原始字节编码与换行（`ReadRawBytes` + `WriteBytesAtomic`）；当目标远端文件已存在且同目录临时文件创建失败时，`WriteBytesAtomic` **严禁降级 `cli.Create(target)` 截断原文件**，必须直接失败以保护远端原内容。
   - **独立浮窗完整生命周期同步与目标隔离**：主窗重载或按编码重开自动重绑浮窗 `EditBuf` 指针；全部批量关闭（关闭其他/全部/右侧/已保存/预览替换）统一经 `onCodeTabRemoved` 销毁关联浮窗；另存为与文件树重命名同步重映射浮窗索引键；浮窗快捷键/右键菜单（格式化、重命名、代码操作、引用）严格绑定该浮窗自身 `(tab, state)`，绝不误改主窗激活标签；单标签只读锁同步覆盖主窗、分屏、浮窗、格式化、历史还原与 LSP 编辑，合并冲突解决同步刷新浮窗行内条。
   - **LSP 跨文件编辑版本校验与两阶段事务回滚**：`WorkspaceEdit.NormalizedDocumentEdits()` 严格保留 `TextDocumentEdit.Version` 并在应用前校验文档/缓冲区版本号；跨多文件（含未打开磁盘文件）编辑采用两阶段预计算与失败全量回滚（同步恢复已改缓冲区与已写磁盘文件），杜绝半截修改。
2. **文件拖放、多编码与远端工作区一致性**：
   - **系统拖放分屏与多文件 CLI 位置解析**：编辑器保留 `lastFileDragSplit` 跨过 MyGo `OnFileDragOver(false) -> OnFileDrop` 派发序列使右侧 28% 分屏真实生效；多文件 CLI 与拖放逐项解析 `path:line:col`；同时拖入 `.deck_ws.json` 与目录/文件时按回调串联执行；WSL 路径去重保持 Linux 大小写敏感。
   - **SSH 工作区持久化与监听器隔离**：`MountRemoteSSHFolder` 标记工作区目录变更并同步 `.deck_ws.json`；工作区文件读写与 `PathKey`/最近文件/分屏恢复全链路原样保留 `ssh://` URI（区分大小写且保留合法 POSIX 空格/反斜杠）；本地文件系统监听器（`watchDirs`）严格排除全部 `ssh://` 目录；`acquireSSHLease` 返回配对 `release()` 杜绝连接池引用泄漏，`ensureSFTPManager`/`closeSFTPManager` 全程互斥锁保护；未打开本地与远端文件的 Local History 还原均按原编码与换行真实回写。
   - **多编码与大文件切片边界**：新增独立 `EncodingISO88591`（`latin1` 与 `Windows-1252` 分离）；自动探测区分日文全角假名 Shift-JIS 与纯中文 GB18030（严防 `0xA1..0xDF` 汉字字节误判为半角片假名）；UTF-8 开头切片仅裁 0..3 残缺尾字节不损 CJK，UTF-16 尾部切片严格 2 字节对齐并保护代理对；`SourceDraft` 持久化 `DiskEncoding`。
3. **LSP 3.17 协议正确性、扩展安装原子化与低延迟防卡顿**：
   - **进程隔离与生命周期**：`web_ls`（HTML/CSS/JSON）按可执行名严格隔离独立进程键，嵌套子项目（独立 `go.mod`/`tsconfig.json`/`Cargo.toml`）禁止误复用父项目连接；`ResolveExecutable` 严格落实系统 `PATH` 优先、隔离安装目录回退；`SetDisabled(true)`/`StopServer` 取消进行中的启动任务，异常 EOF 完整执行 `ShutdownAndClose` 回收子进程与 Windows Job Object。
   - **协议完备与防串用**：客户端按文档串行化 `didOpen`/`didChange`/`didSave`/`didClose`，遵守服务端 `textDocumentSync`（支持 `SyncKindIncremental` 与 `Save.IncludeText`），完整处理服务端回调 `workspace/applyEdit`、裸 `Command` 代码操作、重叠诊断传入、`ExecuteCommand` 错误回传、`TextEdit.Range` + `AdditionalTextEdits` 补全后处理、输入后触发签名提示、诊断版本过滤、`LineIndex` O(N) 非 BMP Emoji UTF-16 列映射、重命名 `Busy` 防重入与代码操作 `ReqGen` 防跨文件串用。
   - **原子安装与 UI 帧预算**：扩展安装先解压校验到独立 `.staging_*` 目录再原子切换并失败回滚，单文件 gzip 超限立刻删除截断产物；安装取消带代数锁，扩展弹窗状态哈希精确感知单卡变化，自定义参数支持引号转义并替换即停旧进程；所有格式化/停止/卸载/跨文件磁盘改写/历史读写在桌面态异步不阻塞 UI，状态栏缓存 `ActiveLSPID` 零 `os.Stat`，代码片段目录 5s TTL 缓存，工作区符号上限 60 条。
4. **Local History 串行保序、Vim / Emmet / EditorConfig / 禅模式完善**：
   - **FIFO 串行历史工作队列**：`before_save` 在写盘前入队并捕获强制覆盖时的真实外部磁盘内容（含空文件），关闭应用前 `flushLocalHistory` 同步排空；损坏 `index.json` 报错不静默覆写，先写索引再清理旧块，超 5 MiB 显式返回 `ErrLocalHistoryTooLarge`，保留期修改加锁防竞态；文件重命名自动迁移历史时间线。
   - **编辑体验修正**：桌面异步 Vim `:wq`/`:x` 待保存完成后再关闭，`:vs`（并排）与 `:sp`（堆叠）语义独立且幂等，修复 `2d3w` 乘积计数、`dj`/`dk` 整行删除、计数粘贴、Visual 末字包容及 Unicode 反向搜索；Emmet 补全菜单无前缀残留；`.editorconfig` 支持中文 Unicode `?`/`[...]` 通配、行内 `#`/`;` 值保留、已有文件保存生效 EOL/charset 及禁用后还原原缩进；`Ctrl+T` 保持 `#` 前缀不被覆盖，右分屏 `F8`/`Alt+F2` 精准操作 `SecondaryState`，自动保存跳过未命名文件，禅模式持久化跨越重启恢复。

## 2026-12-15（北京时间）第二轮独立复审 42 项深度加固与端到端闭环验证决策

针对第二轮只读复审指出的 42 项边界缺陷（10 项 P0 + 32 项 P1/P2）及 9 项测试覆盖缺口，进一步确立以下不可回退的底层不变式，并以真实执行路径单测守卫：

1. **崩溃清零与原子落盘边界（LSP 增量同步 / SFTP / 远端紧凑目录 / 另存为 / 历史迁移）**：
   - `computeIncrementalChange` 在 UTF-8 与 CRLF 边界对齐时严守 `prefix < len(oldText) && prefix < len(newText)` 且绝不拆裂 `\r\n` 换行对，消除文件末尾追加越界 panic 与 CRLF 转 LF 位置偏移。
   - 远端 SSH 根目录绝不注册进本地 `watchDirs`，紧凑目录合并前显式判定 `!IsRemoteSSHURI(folder.Path) && watchDirs[folder.Path] != nil`，杜绝 `nil map` 崩溃。
   - SFTP `WriteBytesAtomic` 仅将明确 `os.ErrNotExist`/`sftp.ErrSSHFxNoSuchFile` 视为目标不存在（权限/通信/服务端 `Stat` 错误直接中止）；仅当目标确认不存在且同目录临时文件创建失败时改用 `O_WRONLY|O_CREATE|O_EXCL`（零 `O_TRUNC` 截断路径）；`ReadRemoteFile` 提升至 20 MiB 以匹配工作台 4 MiB 文本与 20 MiB 图片上限。
   - 异步另存为锁定提交前目标标签指针与版本号，完成回调发现期间新开或二次编辑时拒绝静默删除（转为 `ExternalChanged` 警告）；确认覆盖脏标签时必须同步备份本地历史成功才允许覆写；单标签 `ReadOnly` 锁禁止另存为原路径；大文件切片预览同时禁写原路径及其对应 `.bak` 源路径；未命名 `:wq` 另存为完成后闭环关闭标签。
   - 本地历史 `MigrateFile` 遇任意快照读取或写入失败立即中止并返错，绝不删除原目录；所有快照读取/删除/迁移/滚动清理统一经 `isSafeHistoryEntryID` 校验防越目录路径。
2. **本地历史全串行无界队列与退出排空、远端 URI 保真**：
   - 异步历史队列改用 `sync.Mutex + sync.Cond` 无界切片队列（彻底消除满队关闭 `send on closed channel` 崩溃）并受 `historyMu` 保护；自动/手动快照、还原、删除、清空、迁移、读取与 Diff 全量串行过队不阻塞 UI；应用退出先经 `activeSaveWG` 等待在途异步保存完成再排空历史队列；去重联合比对 `SHA-256 + Encoding + LineEnding`，强制覆盖 `before_save` 记录外部真实编码与换行，还原前校验文件可读/非二进制/备份成功/未并发打开与 SHA-256 一致，历史弹窗 `DynamicOn` 携带 `DiffReadyGen` 避免异步 Diff 漏刷。
   - `ssh://` 路径在打开、展开状态、`Ctrl+P` 最近文件、工作区文件与 SFTP `ResolvePath` 全链路原样保留合法 POSIX 尾随空格与大小写，`MountRemoteSSHFolder` 前置遵守 `allowWorkspaceChange()`。
3. **LSP 3.17 事务完整性、安全边界与响应流畅度**：
   - 服务端 `workspace/applyEdit` 经 `StrictFileURIToPath` 与项目根目录范围校验（`validateLSPApplyEditScope`）拒绝非 `file://` 与越界路径；5 秒超时通过原子取消标志阻断迟到写入并全量异步执行。
   - 桌面异步混合（已打开 + 未打开）跨文件编辑全程保留每个文档的 `*int Version` 并锁定初始目标集合（提交前复检退出/取消/开关状态/版本漂移）；写盘失败回滚逐文件比对已写 SHA-256 防覆写并发外部修改、汇总全部回滚错误并在回滚完全结束后才回调完成。
   - 补全/悬停/格式化等全部查询经文档同步队列串行执行；保存回调若检测到保存发起后用户继续编辑则跳过旧正文 `DidChange` 防回退；语言服务关闭/崩溃/重启经 `SetClientClosedHandler` 自动归零 `LSPDocVersion`；`F2` 重命名按弹窗打开瞬间快照的 `ExpectedBufVers` 校验；补全后处理在单字过滤输入期间保留 `pendingComp`、忽略手打/歧义重复候选并通过 `InsertSnippet` 保留原生占位符跳转；`Ctrl+.` 严格按范围重叠筛选诊断；WSL 路径键在 Windows 下保持大小写敏感；自定义参数解析保护 Windows 反斜杠路径；扩展安装先采样 `ctx.Err()` 再 `cancel()` 防止安装失败误判为取消；主线程改用 15s TTL 缓存 `RunningClientForFileCached` 零 `os.Stat`，F12/引用/悬停后台仅消费不可变快照杜绝竞态。
4. **独立浮窗响应式监听、延时拖放分屏与 Vim 文本对象精确边界**：
   - 独立浮窗 `ui.Watch` 订阅响应式 `State.Version()`（替代非响应式 `Buffer.Version()`）实时驱动诊断/LSP/自动保存/草稿防抖，并接入窗口与编辑器失焦自动保存；系统拖放分屏移除 500ms 过期窗使右侧悬停停留后松开仍稳定分屏；Vim Visual 文本对象（如 `viw`）末光标收敛至最后一个字符首字节，避免 `viwd`/`viwy` 误吃尾部空格或标点。


## 2026-12-19（北京时间）对话模式「对话 | 编排 | 定时」三段切换与跨环境纯 Go AGY×Codex 闭环决策（用户 3 项选择器确认）

基于对 `ref_github/` 16 款热门开源多 Agent 编排器（T3 Code、Orca、Multica、Agent Orchestrator、cmux、Codeg、Paperclip、OpenChamber 等）的源码剖析以及本地 1,646 条 AGY 对话 / 68 份 Codex 独立审查实证分析，经用户拍板确立以下实现边界：

1. **「对话」模式原样保留，左轨顶部三段切换**：
   - 顶栏保持 `控制台 | 工作台 | 对话` 三态不变，零新增顶栏、零高度损耗。
   - 复用 [modules/assistant/ui/chat.go](app/internal/modules/assistant/ui/chat.go) 左轨既有 `uikit.RenderSegmented` 槽位扩展为 **`对话 | 编排 | 定时`**；「对话」原样保留现有轻量内置助手，「编排」通过 `L1 core/host.OrchestrationPanePort` 挂载独立垂直积木 `modules/review_loop`（保持零水平模块依赖与可删性检验）。
2. **跨系统与多 WSL 环境一等公民（Windows + 多 WSL 发行版）**：
   - 规划/开发引擎（AGY）与独立审查引擎（Codex）各自绑定独立的 `envscan.Environment`（支持本机 Windows 与任意已注册 WSL 发行版如 `Ubuntu-22.04`/`Ubuntu-24.04` 混搭），通过 `envscan.TranslatePathForEnv` 统一完成 Windows 盘符、`/mnt/<drive>` 与 `\\wsl.localhost\<distro>` 三向路径换算与同 Worktree 共享。
3. **一步到位纯 Go 双向 JSON-RPC 结构化驱动（`L2 internal/drivers/agentrpc/`）**：
   - 零外部依赖实现 `agy acp --stdio`（`fs.writeTextFile=false`、`elicitation.form` 原生选择器表单、`/cmd` 插入 `/\u2060` 防误触、`AGY_CLI_DISABLE_AUTO_UPDATE=true`、`AGY_LLM_GATEWAY_*` 网关透传、Trajectory 静默 429 诊断与 16k 预算热交接）与 `codex app-server --listen stdio://`（Windows 强制单会话独立 `KILL_ON_JOB_CLOSE` Job Object、`excludeTurns:true`、`project_doc_max_bytes:4MiB`、`outputSchema` 结构化审查 JSON、`turn/steer`、`thread/resume` 跨轮复审）；严禁高频冷启 `agy` 探活。
4. **半自动门禁 + 单任务 3 轮上限自动乒乓闭环**：
   - 配套 `L2 drivers/git` 隐藏 Ref Turn Checkpoint（`refs/agent_deck/checkpoints/` + 独立临时 `GIT_INDEX_FILE`）、相对 `baseRef` 纯净 Diff、`worktree_fingerprint` 防漂移校验与两阶段安全合并。
   - AGY 完工后亮起高优「待审查」徽标支持一键起审；单任务可开启「自动审查修复乒乓（硬上限 3 轮，超限或 `disputed` 立即升级人工）」，右侧可折叠滑出 `editor.DiffSplit` + P0/P1/P2 Findings 勾选卡片与人类 Diff Notes 一键回灌 AGY。


## 2026-12-19（北京时间）对话历史阅读器默认「对话主线 + 轮间轻折叠胶囊」与工具配对决策（用户选择器确认）

1. **默认对话主线视图 + 虚拟化轮间折叠胶囊（`core/model/sessions.go` + `modules/sessions/{reader_view,helpers,parser_codex,parser_opencode}.go` + `ui/view.go`）**：
   - 详情阅读器顶栏接入紧凑 `uikit.RenderSegmented` 两档切换 **`对话`（默认） | `完整`**，经域配置节 `[modules.sessions].reader_view_mode` 持久化记忆（跨会话与重启保持），并自动保持近似阅读滚动锚点。
   - 默认「对话」视图突出用户输入（含 Claude Code `Role:"user"` 斜杠命令 `BlockEvent`）、Agent 文本回复与关键异常/中断事件，将工具调用、工具输出、文件 Diff、思考过程、系统/工具纯文本与常规系统事件按时间线聚合为单行低对比轮间折叠胶囊；胶囊采用首个过程块原始坐标 `pg-<rawMsg>-<rawBlk>` 作为稳定 ID，活跃会话尾部追加新工具步骤时不自动收起；点击展开后将其内部过程块直接拍平为外层 `ui.List` 独立虚拟化行（`ReaderRowProcessBlock`），200+ 长工具链按视口按需挂载。
   - 用户确认仅统计成功的工具修改和独立变更记录。待执行、未知、失败或取消的调用保留次数，排除其计划修改的文件和行数。路径从结构化文件清单或单文件路径取得。旧详情缓存按需从源记录重建，禁止从文件名后缀、正文或截断预览推断文件数量。
   - 多文件补丁逐条显示可复制的真实路径，每页最多 6 条，搜索文件名时直接展示命中路径。切换视图时优先定位对应消息或已展开的过程行，折叠时定位到组头。
2. **按轮次归并工具输出**
   - 同轮同 `CallID` 的结果分片均归到最近的前置调用，真实用户输入隔断旧调用，注入上下文不切断配对。无 ID 的调用仅与同条消息内紧邻的无 ID 结果配对，孤立输出保留。
3. **搜索自动临时放行、安全边界与展开状态隔离**：
   - 「对话」模式下会话内搜索命中已隐藏的工具调用、输出（含 `Role:"tool"` 纯文本）、思考（支持仅含长 `Summary` 无 `Text` 的 Codex 思考块多行展开）或系统事件时，自动临时放行并展开对应命中块且标注来源；`Redacted: true` 思考块在检索与渲染双层严格禁止匹配或展开其受保护载荷；搜索临时展开态与常规视图 `expandedBlocks` 彻底隔离（常规键绑定原始 `(rawMsgIdx, rawBlkIdx)` 坐标），清空搜索后零串位还原；Turn 大纲跳转经 `ReaderTimeline.RowIndexForRawMessage` 精准映射。
