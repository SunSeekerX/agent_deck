# agent_deck 技术约束

## 项目概述

AgentDeck (`agent_deck`) 是面向多 AI 编程智能体的全功能桌面控制台，基于 **Go + MyGo 原生 GPU UI**（纯 Go、零 CGO、非 WebView2）构建，统一解决配置分散多格式难编辑重载、对话历史割裂、MCP/Skills/Rules 重复维护以及跨协议路由转发四大痛点。

## 技术栈

- 主实现语言: Go 1.27.3+ (Windows 原生构建启用 `CGO_ENABLED=1` 与 `-tags mygo_nowebview,mygo_noinspector,purego,sqlite_fts5`，借助 WinLibs UCRT MinGW-w64 静态链接 DuckDB 2.0 LTS 与原生 C SQLite，并通过 `purego` 零头文件加载 Turso Rust 内核与 Alibaba Zvec Proxima 引擎)
- UI 框架: 在线发布的 MyGo (`github.com/egoist/mygo v0.11.1`，禁止 `replace` 本地路径)，使用纯原生 GPU UI (`ui` / `ui/editor` / `ui/markdown`)
- 本地四层高性能数据底座 (`internal/storage` + `internal/secretvault`)：
  - **热缓存层 (Redis 位)**：`Otter v2` 无锁 S3-FIFO 对象缓存 + `FastCache` 堆外零 GC 字节缓存
  - **核心关系事务层 (MySQL 位)**：`Turso Rust (tursogo)` MVCC 并发写主库 (`core/agent_deck.db`)，统一承载会话元数据、SSH 主机/隧道/DPAPI 凭据、DPAPI 加密 OAuth 多账号库与配置变更记录
  - **高吞吐持久化 KV 层**：`CockroachDB Pebble v2` LSM-Tree (`kv/pebble/`)，承载 zstd 压缩会话详情缓存、终端滚动落盘页与网关抓包缓冲
  - **列存分析层 (ClickHouse 位)**：`DuckDB 2.0 LTS` (`analytics/metrics.duckdb` + `analytics/archive/*.parquet`)，承载代理网关请求流水、小时级预聚合统计与 SSH 主机监控时序，并支持 ZSTD Parquet 冷归档
  - **全文与语义混合检索层 (ES/向量位)**：`Alibaba Zvec` (`zvec_c_api.dll` Proxima HNSW + BM25) 与原生 C `SQLite FTS5 trigram` 互补 RRF 混合检索 (`search/`)；外部 Agent 的原生 `.sqlite3` 文件统一由原生 C `mattn/go-sqlite3` 读写
- 软件分发与升级体系 (`internal/updater` + `app/scripts/`)：采用单整数递增版本号（`1`、`2`、`3`…，展示为 `v1`、`v2`、`v3`，Windows PE 资源自动映射 `N.0.0.0`）；发布软件目录名统一小写下划线 `agent_deck`——绿色免安装便携 ZIP 解压为 `agent_deck/`（含 `portable.flag`，全部配置/数据库/快照/索引固定落在便携版所在目录 `.\data\` 下）与 Windows NSIS 安装包（默认 `$LOCALAPPDATA\Programs\agent_deck`，数据落 `%APPDATA%\agent_deck`）双产物统一输出到仓库根目录 `dist/`，默认走极速并行打包（跳过单测、NTFS 硬链接暂存、并行 `.NET ZipFile (Fastest)` + NSIS `zlib` + `.NET SHA256`；极限压缩走 `npm run pkg:small`，带测试门禁走 `npm run pkg:verify`），内置版本检查、SHA256 校验、升级前自动全量备份与平滑覆盖重启
- 配置文件格式引擎: JSON / JSONC（保留注释补丁）、TOML（保留注释与节结构补丁）、YAML、`.env`（保留注释与 `export` 前缀）、Markdown、SQLite 只读解析
- 平台: Windows (x86_64) 为主，同时支持通过 `\\wsl.localhost\<distro>\home\<user>` 跨环境扫描与管理 WSL 中的 Agent

## 设计与体验约束

- 视觉理念继承自 `browser_launcher`：简约、紧凑、高效、次世代科技感，长期盯屏护眼日夜双模式（禁用刺眼纯白 `#ffffff` 与边框套边框；浅色三层冷雾白：侧栏 `#E6EAF1` < 画布 `#EDF0F5` < 卡片 `#F8FAFC`；深色深邃曜石：侧栏 `#10151F` < 画布 `#131823` < 卡片 `#1B2232` 配文字 `#D8E1EE`；钴蓝主色 `#2563EB` / `#3B82F6`；控件平时靠微凹色阶识别，仅聚焦/筛选生效/报错显边线或光环；支持跟随系统 / 柔和日间 / 深邃夜间及亮度 `35%~100%`、对比度 `80%~135%` 色阶深度调节；列表多选与批量操作条默认常驻显示、未勾选置灰禁用）
- 组件交互参考 `MujicaUI` 的 `agent`/`chat`/`code` 语义设计，在 MyGo 原生 UI 上提供：可折叠纤细导航轨、高密度卡片/列表切换、右侧滑出式可视化+语法高亮原始编辑抽屉（含 Diff 对比与快照回滚）、结构化对话时间线（Markdown、可折叠思考块、工具调用卡片、Diff 统计、Turn 大纲、一键恢复终端）
- 按钮文字与窗口尺寸约束：除日夜外观、语言切换与关闭（`×`）等零学习成本的通用图标外，所有功能与操作按钮必须展示清晰简短文字（禁止纯图标按钮）；主窗口最小宽高锁定 `1080 × 680`（高缩放时动态抬升且不超过当前显示器工作区），防止首页筛选条、卡片与顶栏在窄窗口下错位；默认开启「记住上次关闭时的窗口位置与尺寸」（`remember_window_bounds = true`）及「关闭窗口时最小化到系统托盘」（`enable_tray = true`、`close_to_tray = true`）
- 极简低噪、去啰嗦与全局动效约束：侧栏已明确当前模块/分区时，页面顶部不再重复渲染「重边框卡片 + 重复大标题 + 长段说明副标题」（有操作与状态徽标时收口为单行紧凑无框工具条，无顶部操作时直接省略，如偏好设置全页模式）；打开方式、语言、时区、外观、主题等自解释设置项一律紧凑单行芯片/分段控件，**不附大段解释文案与双行说明卡**（仅在不可逆/重启生效等必要场景给极短提示）；优先靠留白与浅色阶分层而非多层边框线；侧栏激活指示条统一采用 `ui.Show(isActive, ...)` + `uikit.NavIndicatorMotion` / `uikit.TabIndicatorMotion`（零 hover 重建闪烁），按钮配 `uikit.ControlMotion`，全部模块页与子页签/分区切换统一挂 `uikit.PageEnterMotion`（140ms 纯 GPU 淡入轻浮，静止 0 FPS）
- 弹出菜单锚点生命周期约束（防移动鼠标菜单消失）：MyGo 的 `.Menu(...)` / `.PopoverMenuButton(...)` / `.ContextMenu(...)` 均向当前响应式作用域注册 `reactive.OnCleanup(t.close)`，锚点按钮一旦被卸载或重建，已展开的 Popover 菜单会立即关闭。**严禁**将带弹出菜单的按钮放进仅靠 `hover` 保活的 `ui.Show`（鼠标移出原行移向菜单即触发 `OnHover(false)` 卸载锚点导致菜单秒消失）或随高频无关状态（`termRev`/裸 `rev`/计时器）重建的 `ui.DynamicOn` 中；悬停显现的菜单按钮必须在外层声明 `openSig := ui.NewSignal(false)`、使用 `.PopoverMenuButton(build, ui.PopoverMenuButtonOptions{Open: openSig})` 并在所有包裹 `ui.Show` 条件中追加 `|| openSig.Get()` 保活，工具栏菜单按钮优先放在稳定外层作用域（受 `TestArchGuardHoverShowMenuLifetime` AST 门禁与无头指针离行单测守卫）
- 极致性能与画布架构约束：所有渲染与交互以原生 60/120fps 零卡顿、低内存/低 CPU 空载为最高标准——高频拖拽/滚轮/双指缩放路径严禁逐帧写盘（统一防抖落盘）与逐帧全量重算；无限画布强制执行视口视锥裁剪（视口外终端跳过重型网格挂载）与叠放懒挂载（同一叠放牌堆仅最前终端渲染完整 `terminal.View`，其余叠放层仅绘制 34px 标题状态条）；工作台文件预览/源码编辑固定于不缩放的可折叠内容区，无限画布专注组织多项目开发任务与 AI Agent 终端（垂直露标题叠放 + 平铺切换），焦点不在终端/输入框时按住 `Space` 切全画布抓手平移
- Agent 形态识别、快捷切换与官方更新：准确探测桌面软件 / IDE / CLI / 软件+CLI 双形态 / 扩展插件及对应可执行路径；支持按系统/形态/可更新正交筛选、列表项正下方一键切换完整多文件上游配置方案（含实时指纹匹配、切前语法预校验与强制备份回滚）、精准识别真实登录/认证方式与生效端点、自动检测官方最新版本与一键触发官方更新（更新完成后自动轻量刷新版本与配置状态），以及按检测形态一键快速启动对应软件或 CLI 终端
- 零无感破坏：写任何 Agent 配置前必做语法校验、创建时间戳快照并走临时文件原子替换；按各 Agent 真实能力采用智能重载，绝不盲杀运行中的终端对话进程

## 目录结构（四层同心圆 + 垂直业务积木）

严格遵守 `L0 kit → L1 core → L2 drivers → L3 modules → L4 shell` 单向依赖与同层零互引（受 `app/arch_guard_test.go` 强制守卫）：

```text
agent_deck/
├── app/
│   ├── main.go                 # 极薄入口：CLI/GUI/MCP-serve 参数分发、装配 shell 与全部 modules/*/ui 积木
│   ├── arch_guard_test.go      # Go AST 自动化架构门禁（分层依赖/同层隔离/命名反熵增/switch 守卫）
│   ├── go.mod
│   ├── assets/                 # 嵌入应用图标、托盘图标、品牌/系统/文件/中转图标与 OFL 圆润字体
│   ├── cmd/                    # 辅助构建与静态工具（genicon / diskscan_wsl / gen_wsl_helper / relay_sync）
│   └── internal/
│       ├── kit/                # L0 原子基础件（零业务依赖）
│       │   ├── appicon/        # 应用与托盘图标生成
│       │   ├── devnet/         # 开发态全应用 HTTP 拦截器（release 编译期零开销剥离）
│       │   ├── filelock/       # Windows 文件占用探测与进程解锁
│       │   ├── formats/        # JSON/JSONC/TOML/YAML/.env 校验与注释保真补丁
│       │   ├── i18n/           # 16 语无锁 O(1) 国际化引擎 + catalogs/<lang>.json 单语言扁平词表
│       │   ├── netproxy/       # 跨平台代理探测、规范化与脱敏
│       │   ├── secret_vault/   # Windows DPAPI / AES-256-GCM 凭据加密底座
│       │   ├── syspower/       # 智能防休眠与开机自启
│       │   ├── uistore/        # 泛型 SerialSaveQueue / OverlayStack / EventBus / LatestRunner / Memo
│       │   ├── winelev/        # 受限白名单 UAC 提权 Named Pipe 调度与原生系统还原点 (srclient.dll)
│       │   ├── winfs/          # 回收站查询/清空、策略预检、COM IFileOperation 与零 TOCTOU 句柄安全删
│       │   └── winicon/        # Windows .exe/.ico/AppX Logo PNG 零 CGO 图标提取与有界并发缓存
│       ├── core/               # L1 平台微内核（契约、底座与设计系统，零具体业务）
│       │   ├── buildinfo/      # 构建与依赖清单元数据
│       │   ├── config/         # 核心应用配置 + 域配置节注册制、原子保存与变更快照
│       │   ├── env/            # Windows + WSL + SSH 统一运行环境抽象与自动发现
│       │   ├── host/           # 微内核契约：Feature / HostContext / 可选能力接口 / 窄服务端口 / BundleContributor
│       │   ├── model/          # 跨城只读规范模型（SessionMeta/Detail、RuleFile、SkillEntry、GatewayLogRow 等）
│       │   ├── storage/        # 五层高性能本地数据底座 + 域级 Schema Migration 注册表
│       │   ├── telemetry/      # 本地使用热力图采集
│       │   ├── uikit/          # MyGo GPU 护眼主题、视觉样式、品牌/图标库与通用原子控件
│       │   └── updater/        # 单整数版本检查、SHA256 校验与平滑升级引擎
│       ├── drivers/            # L2 双轴可插拔驱动 + 共享运行时传输驱动
│       │   ├── protocols/      # 协议轴：ir(Canonical IR + Codec Registry + Fast-Path) + anthropic / openai_responses / openai_chat / grok_responses / gemini / kiro
│       │   ├── agents/         # Agent 轴：contract(能力接口+注册表) + 8 大主力子包(claude/codex/grok_build/gemini/kiro/cursor/opencode/antigravity) + declarative
│       │   ├── git/            # Git / Worktree 隔离操作驱动
│       │   ├── hwids/          # 离线压缩 pci.ids / usb.ids / pnp.ids 懒加载硬件厂商与官方门户识别
│       │   ├── ssh/            # SSH 连接池、隧道、主机库、加密保险库与远端巡检驱动
│       │   ├── sysnet/         # 端口占用、进程监控、Hosts 与系统代理驱动
│       │   ├── terminal/       # 内置终端共享引擎（kit 配置/分屏树/工作区 + emu ConPTY/SSH/ZMODEM）
│       │   ├── winclean/       # 零注册表垃圾清理、冷构建产物扫描、Winapp2 净化、COM VolumeCaches 与孤儿 MSI 隔离驱动
│       │   └── windrv/         # drvstore/cfgmgr32 驱动枚举、WUA/Catalog 官方更新、Authenticode 验签与 SHA-256 备份驱动
│       ├── modules/            # L3 垂直业务积木（1 功能 = 1 域：根包纯逻辑零 UI 依赖，ui/ 子包暴露 host.Feature）
│       │   ├── accounts/       # OAuth 多账号保险库
│       │   ├── agents/         # Agent 配置管理、快捷方案切换与官方更新
│       │   ├── chat/           # 多模型对比 Arena 与跨 Agent 会话交接
│       │   ├── cmd_guide/      # 官方命令速查、对照矩阵、Playbook 与个人模板
│       │   ├── code_workspace/ # 代码工作台、.deck_ws.json 与无限画布
│       │   ├── cost_ledger/    # AI 费用、缓存与 5h/7d 配额账本
│       │   ├── disk_lens/      # NTFS $MFT + WSL 原生空间分析与文件管理
│       │   ├── driver_manager/ # Windows 纯官方渠道驱动巡检、DriverStore 清理、校验备份与诊断
│       │   ├── env_manager/    # 多版本管理器、环境变量、缓存、项目绑定与工具商店
│       │   ├── gateway/        # 本地协议路由/聚合网关（独立 gateway 存储，零耦合 sessions）
│       │   ├── junk_cleaner/   # 分级透明零注册表垃圾清理、开发冷构建产物与重型系统维护
│       │   ├── mcp_server/     # 内置本地只读 MCP Server
│       │   ├── mcp_sync/       # MCP / Rules / Skills / Hooks 安全同步中心
│       │   ├── network/        # 分层网络诊断、多线程测速与系统网络工具
│       │   ├── quickstart/     # 中转目录、模型探测与一键接入
│       │   ├── sessions/       # 全 Agent 会话扫描、FTS5/Zvec 混合检索与导出
│       │   ├── settings/       # 全局设置、审计历史、热力图、关于与跨机加密 Bundle 同步
│       │   ├── sftp/           # 双栏 SFTP 传输与远端外部编辑
│       │   ├── software_manager/ # Windows 全量已装软件盘点、静默/批量卸载、深度残留扫描与孤儿项清理
│       │   ├── ssh/            # SSH 多主机工作台、AI 副驾与端口转发
│       │   ├── terminal/       # 多 Agent 并发终端指挥塔
│       │   └── win_tweak/      # Windows 10/11 系统优化、精简与系统运维
│       └── shell/              # L4 极薄应用外壳（<2500 LOC：窗口/托盘、HostContext、布局、命令面板、通知、浮层栈）
├── website/                    # 次世代 3D 模型展示官网（React 19 + Vite + 纯 Three.js PBR/GLSL，纯静态部署至 Nginx）
├── package.json                # Windows npm/pnpm 快捷命令（version 使用单整数 1/2/3）
├── dist/                       # 统一发布分发产物目录
├── AGENTS.md
├── CLAUDE.md
├── DEC.md
└── README.md
```

## 最简实现与禁止过度防御

- 默认信任内部调用契约、类型系统、框架保证及已完成的上游校验，同一数据同一约束只校验一次。
- 新增防御、兼容、兜底及异常处理必须有明确的触发路径或业务契约依据，禁止以“以防万一”“未来可能”为由添加。
- 禁止无依据的判空、类型转换、默认值、重复校验、异常吞噬和静默降级。内部契约被破坏时应暴露错误并修复源头。
- 不为假想需求预留扩展点、配置项、兼容层或抽象层。
- 保留必要的系统边界校验、安全、权限、并发、幂等、数据一致性及明确约定的业务容错。
- 每次实现完成后，主动检查本次 Diff，删除所有没有实际必要性的防御分支、兜底、抽象和冗余代码，在保持业务正确性的前提下交付最简实现。

## 编码定理与积木化约束

- 严格遵循 `AGENTS.md` 中的「积木化架构定理与编码铁律」：ADP/SDP 四层单向依赖、CCP/LoB 一功能一域与可删性检验、海勒姆定律（用 Go 包边界锁死私有状态，严禁跨模块私锁）、OCP/ISP 可选能力接口与双轴注册表、Canonical IR + 同协议 Fast-Path + `RawExtras` 官方特性无损透传、反熵增命名（零 `p0_`/`fix_`/`audit_`/`recheck_` 命名）。
- `app/internal/kit/i18n/catalogs/<lang>.json` 保持 16 份单语言扁平 JSON（`t_` 键规范与 AST 守卫不变）。

## 开发与验证约定

- **严禁在 WSL 中安装依赖或执行构建/测试**：代码编辑可在 WSL 下进行；无论是 Go 桌面端（`app/`）还是前端官网（`website/`），**所有依赖安装（`npm`/`pnpm install`）、编译、测试、vet、打包、前端 `vite` 调试与真机验证一律统一调用 Windows 原生工具链**（`npm.cmd`/`node.exe`/`go.exe`），杜绝在 Windows 仓库内混入 Linux `node_modules/.bin` 软链或 Linux 原生二进制。
- **官网设计与发布偏好 (`website/`)**：
  - 3D 展示主角：围绕 AgentDeck 标志性编织几何与核心功能模块构建 3D 交互展台，全部控件、视角预设与空间标注仅使用纯产品功能描述（零底层架构、存储引擎或编译参数术语）。
  - 视觉默认策略：**曜石夜色默认 + 一键热切冷雾纸白**，切换外观时同步重算 3D 棚拍光影、雾效与材质反射；全站操作按钮保持简短文字标签。
  - 布局与纯享体验：首屏 3D 展台采用 **100% 全宽通栏无边框** 铺满视口，正文采用大屏流式宽容器（`max-w-[1760px]`）；内置 **网页全屏「纯享 3D 工坊」模式**（快捷键 `F` 进入 / `H` 隐藏界面 / `Esc` 退出，支持滚轮缩放、右键平移、流光流速调节、导出截图与浏览器全屏）。
  - 对外简约原则：官网聚焦产品能力、实机界面、支持工具与下载，不放内部架构分层、数据库引擎或内部部署脚本宣传区块；技术栈内部采用 React 19 + TypeScript + Vite + 纯 Three.js，静态资源严格使用 WebP + SVG（零 PNG），产物 `website/dist/` 动态读取 `/releases/update-windows-amd64.json` 并适配 Jenkins + Nginx 静态托管（配套 `website/deploy/nginx_site.conf` 与 `jenkins_pipeline.groovy`）。
- 单元测试与无头 UI 测试全部使用隔离临时目录与内存模拟，绝不修改本机真实 Agent 配置。
- 编码与命名规范：文件夹名与文件名统一使用小写下划线 `_` 连接，不使用连字符 `-`（便于双击整体选中复制；仅第三方框架或标准强制约定的路径/文件名如 MyGo 自动查找的 `icon-dev.png` 或 BCP-47 `zh-Hans` 除外）；注释单行简洁、不加 emoji、开发协作默认中文回复；界面全面支持 16 种语言实时热切换（含阿拉伯语 RTL 镜像布局），词条统一采用单语言文件 `app/internal/kit/i18n/catalogs/<lang>.json` 与 `t_` 前缀小写下划线键规范（`^t_[a-z0-9_]+$`，复数走 `key_<category>`），严禁在 `shell`、`core/uikit` 或任意 `modules/*/ui` 视图层新增未走 `i18n` 的裸写中文文案（受 `TestArchGuardZeroHardcodedCJKInAllUI` 与 `TestCatalogIntegrityAll16Locales` 强制守卫）。
- 协作与决策约定：遇到需用户拍板的设计/实现分支时，优先通过选择器列出带 `(Recommended)` 标记的最佳实践选项供选择。
- 打包与版本管理约定：
  - 版本号统一采用正整数递增（`1`、`2`、`3`…），由根目录 `package.json` 的 `version` 字段单一真源维护，`npm run version:next` 递增、`npm run version:set <N>` 指定；严禁退回三段式 `x.y.z`。
  - `npm run build` / `npm run pkg` 默认不跑全量单元测试以追求最高构建与出包速度；脚本统一避免依赖易受 `PSModulePath` 影响的 PowerShell 模块 cmdlet（改用 .NET 原生 `ZipFile` / `SHA256`），默认采用硬链接零拷贝暂存与并行 ZIP + NSIS `zlib` 输出到根目录 `dist/`（`npm run pkg:open` 打开目录、`npm run pkg:small` 切换极限 LZMA 压缩、`npm run pkg:verify` 运行全量测试门禁）。
- 开发态可观测性与版本标识：
  - 开发态通过 `app/mygo.json`（`name: "AgentDeck"`）+ `assets/icon-dev.png`（DEV 徽章图标）与 `build.ps1` 构建期临时生成正式版 `.syso` 机制，确保任务管理器/任务栏中开发版清晰显示 `AgentDeck Dev` + DEV 角标，与正式版 `AgentDeck` 严格区分。
  - 开发态启动默认自动展开 MyGo 原生 UI Inspector（`AGENT_DECK_NO_INSPECTOR=1` 可临时关闭），并内置底部可调高 DevTools 网络调试停靠面板（`Ctrl+Shift+L` + 顶栏 Dev 实时请求数/异常数徽标），拦截全应用 HTTP（Gateway / NetCheck / SpeedTest / Updater / 默认 Transport，测速大包仅元数据、Body 截断 64KB、敏感头默认脱敏、支持分段 Timing 瀑布条、JSON 格式化、一键复制给 AI / cURL 与一键重放 Replay）。
  - 正式发布版经 `-tags mygo_noinspector` 彻底编译期剥离 Inspector 触发逻辑与网络调试面板及拦截器，确保零体积与运行时开销。

## 官方协议基准与本地参考仓库（处理协议/认证/配置/切换/更新问题时优先核对）

排查或改动协议转换、认证、配置读写、上游切换与更新逻辑时，先查看参考项目的请求数据链路与成熟做法，**但一切参数、请求路径、响应格式与更新通道最终一律以官方源码与逆向标准为准**，禁止臆造字段：

- **官方协议标准与逆向分析目录（最高权威基准）**：
  - `D:\code\github_codex\codex`：Codex 官方 CLI 源码（OpenAI Responses 协议标准、`config.toml` / `auth.json` 与更新通道）
  - `D:\code\github\grok-build`：Grok Build 官方 CLI 源码（Grok Responses 协议标准、`~/.grok/config.toml` / `auth.json` 与更新通道）
  - `D:\code\ssx\llysc\reverse_lab\reverse_cursor`：含 Claude Code 客户端与 schema/协议笔记（逆向核对 Claude Messages 协议、官方环境变量与端点标准）
  - `D:\code\ssx\llysc\reverse_lab\reverse_kiro`：Kiro IDE / `kiro-cli` 逆向分析（AWS EventStream、Social/IdC 认证与官方 Manifest）
  - `D:\code\ssx\llysc\reverse_lab\reverse_antigravity`：Antigravity / Gemini 逆向分析（公开 Gemini API / Cloud Code Private API 协议对比与 OAuth 轨道）
- **请求数据链路与多供应商切换参考项目**：
  - `D:\code\github_claude\CLIProxyAPI`：多协议 CLI 代理转发与 OAuth 链路参考
  - `D:\code\github_claude\sub2api` 与 `D:\code\github_claude\sub2api_ranxi2001`（中转版）：多协议中转与流式转换参考
  - `D:\code\github_claude\new-api`：多上游模型聚合与协议兼容参考
  - `D:\code\github_claude\cc-switch`：使用广泛的多 Agent 供应商配置切换管理参考
  - `D:\code\ssx\llysc`：自研网关项目参考
  - `D:\code\github_code_agent`：各类主流 AI Coding Agent 源码参考合集
  - `D:\code\github_claude`：其他同类协议代理与 Claude 生态参考项目合集

## 对外界面与文案简约原则

- 底层架构分层（L0–L4）、嵌入式存储引擎选型（Otter/Turso/Pebble/DuckDB/Zvec）、编译标签、Go AST 门禁与 CI/Nginx 部署细节仅保留在指导文件（`AGENTS.md` / `CLAUDE.md` / `DEC.md`）中，**不在官网、桌面端主界面文案或用户向 `README.md` 中做技术架构宣传**。
- 官网、应用内文案（含 16 语词表）与 `README.md` 保持简约、克制、直白：直接说明功能与体验，避免“次世代/重炮/底座/硬核/全链路/零 WebView2”等营销或底层炫技表述；应用内「关于」页默认展示简洁版本、更新、目录与诊断入口，构建信息与开源组件清单默认折叠按需展开。

## 源码草稿与跨环境终端

- 退出时自动保留未保存源码的本地草稿，下次启动恢复；不自动覆盖项目源码。草稿/工作区落盘失败时保留应用，允许重试、完整导出或明确放弃退出。
- WSL 原生目录中启动 Windows 终端时保持原项目目录；兼容的 Shell 使用 WSL UNC 路径，不兼容时提示切换到兼容 Shell 或取消，禁止静默切到用户主目录。
- 桌面错开叠放的层位坐标不得随选中层变化；点击仅显示并置顶，重复点击不隐藏。

## 数据重置与认证切换

- 共享目录重置仅删除已确认属于 AgentDeck 的数据，不确定项保留并在确认界面列明。
- 更换上游且未明确提供新密钥或选择 OAuth 时，不自动复用旧凭据；仅修改模型或其他元数据保留原认证来源。

## 极致性能量化红线（高频反模式防复发守卫）

以下规则由全仓多 Agent 性能审计与 Windows 实机基准沉淀，所有新代码与重构必须严格遵守：

- **UI 帧预算（`<1ms` 视图构建、零同步 I/O、零全量深拷）**：`View()`/`Render()` 严禁读盘/注册表/SQLite/DPAPI/`exec.LookPath`/编译正则、严禁每帧深拷贝大切片（`Catalog`/`AllSessions`/`Environments`/`EditBuf.String`）或急切求值 `pick(..., i18n.Tf(...))`；所有列表派生、计数与脏态判定走单调版本号 + `uistore.Memo`（命中 O(1) 零分配）；`>60` 行滚动区强制虚拟化；流式文本走 `strings.Builder` + `≥33ms` 合并刷帧 + 增量块渲染；拖拽落盘走 `≥300ms` 延迟快照防抖；终端雷达禁周期全量导 `term.Text()`（复用有界 `OutputPreview`）。
- **静态空闲零唤醒（0 FPS / 0 Hz）**：禁用固定短间隔轮询（如 25ms `WaitForSingleObject`、无条件 1Hz `win.Update()`、空队列常驻 `time.Ticker`）；阻塞 I/O 走事件驱动，模块按需实现 `host.TickNeedChecker`，隐藏至托盘时后台维护走 `mygo.RunOnMain` 不触发 GPU 重绘。
- **零无谓子进程 & WSL 9P 节流**：纯 Win32/注册表/本地元数据可完成的探测（启动项/Defender/AppX/`GetExtendedTcpTable`/`nvml.dll`/`DnsFlushResolverCache`/包清单/`.cmd`→`package.json`）严禁冷启 `powershell`/`reg`/`netstat`/`ipconfig`/`nvidia-smi`/`cmd`；必要子进程批量合并 + `singleflight` 防惊群；`\\wsl.localhost` 9P 优先单次 `os.ReadDir` 或 WSL 侧单进程批处理。
- **DPAPI 与锁边界**：`CryptUnprotectData` 严禁出现在渲染帧、列表刷新、网关每请求热路径或去重循环中；高频只读凭据在业务层用 `atomic.Pointer` 缓存并在写删切时失效（严禁在 L0 `secret_vault` 缓存明文绕过 `VaultLockManager` 锁屏清零）。
- **存储、协议与 SFTP 零放大**：
  - DuckDB 禁循环逐行 `INSERT`/`ON CONFLICT`（须 Go 内存预聚合 + 显式列名多行 SQL 批量写，保 `SetMaxOpenConns(1)`；0 Parquet 直查热表免 `QUALIFY`）；
  - SQLite 前缀查询禁 `LIKE 'prefix:%'`（改 `>= 'prefix:' AND < 'prefix;'` 走 B-Tree 索引），禁 N+1 与干净镜像启动重建，FTS5 CJK 禁加 `*` 且锁外零分配预计算向量/词元；
  - 日志脱敏/SSE 用量先逐正则关键词门控；网关同协议无变更零拷贝透传原字节（保 Prompt Cache 键序且严守 `thought_signature`/ID 校验），跨协议解码单趟 `map[string]json.RawMessage`，无关配置变更禁 `CloseIdleConnections()`，传输层死主机按 `Host` 短路；
  - SFTP 统一收口 `L2 internal/drivers/sftp`（并发流水线 + 锁外探活 + 远端哈希续传）。
- **启动/资源/构建与 3D 官网**：包 `init()` 零重计算（`i18n` 按语种 `sync.Once` 懒加载且 `errcode` 仅查已加载语种；图标/字体按需解码，内置小图标 `≤128×128`）；`SharedReadOnly` 子进程跳过 64 MB 字节缓存；重型 CGO 驱动（`duckdbdriver`）独立按需注册、Dev/Test 动态链接 + `t.Parallel()` + `Benchmark*` 回归守卫；官网 3D 零 React 30Hz 重渲染、禁 `transmission` 双通渲染、缓存双套 `PMREM`、离屏真停 rAF、动态懒加载 3D 与 16 语 JSON、显式拆分 `react-dom/client`、子集 WOFF2。

## UI 全局数据流与状态治理约定（`internal/uistore`）

- 保持 MyGo 立即模式原生 GPU UI 的直接内存读取优势，**不引入**响应式 Proxy / Signal / Watch 运行时或 Redux 全量不可变深拷贝，避免冗余每帧分配与空壳抽象。
- 新增业务模块（含 P1–P4 的 `ModuleChat`、`ModuleSFTP`、全局命令面板、通知中心、费用账本）优先采用 `internal/uistore` 轻量原语组织状态，避免继续向 `workbench.App` 顶层堆砌平铺字段：
  - 领域 Store 维护单调 `uistore.Revision`，写操作收口至领域方法并递增版本号；视图高频筛选/汇总走 `uistore.Memo[K, V]`（命中零堆分配）。
  - 跨模块联动通过主线程同步 `uistore.EventBus`（`Subscribe[T]` / `Publish[T]`）解耦，替代调用方手工背诵联动清单。
  - 覆盖式后台异步任务（扫描、探测、查询）统一使用 `uistore.LatestRunner` / `uistore.KeyedLatestRunner[K]`，杜绝迟到回调覆盖新状态；防抖/明确提交落盘统一复用 `uistore.SerialSaveQueue[T]`。
  - 新增抽屉与模态弹窗统一接入 `uistore.OverlayStack[C, P]`，单一真源驱动 z-order 渲染、阻塞态判定与 `Esc` 逆序关闭。
- 存量 `workbench` 模块坚持渐进迁移（改到哪块收口哪块），不做全量停摆重写。
