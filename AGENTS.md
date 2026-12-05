# AgentDeck 协作与架构规则

前置要求：开始开发前先阅读 [CLAUDE.md](CLAUDE.md) 与 [DEC.md](DEC.md)。

## 核心纪律

- 全程中文沟通，保持代码简洁、模块职责清晰、无空壳抽象。
- 命名偏好：文件夹名与文件名优先使用下划线 `_` 连接，禁用连字符 `-`（便于鼠标双击整体选中复制；仅第三方框架或标准强制约定的路径/文件名如 `icon-dev.png`、`zh-Hans` 除外）。
- 决策交互偏好：遇到架构、交互形态或命名等需用户拍板的关键决策时，优先通过选择器给出带 `(Recommended)` 推荐标记的最佳实践选项供选择。
- 界面按钮偏好：除日夜模式、语言切换、弹窗/抽屉关闭（`×`）等零认知成本的通用图标外，其余功能与操作按钮（含顶栏快捷入口、卡片/列表操作行、抽屉工具栏）一律带清晰简短的文字标签，避免纯图标按钮。
- 极致性能原则：追求原生 GPU 级极致流畅与低占用。高频 60/120fps 交互路径（平移、缩放、拖拽、滚屏）严禁同步磁盘写入、全量缓冲扫描或冗余每帧大对象分配（状态落盘走防抖异步）；无限画布实施视口视锥裁剪与叠放按需挂载（仅顶层可见终端渲染完整终端网格，被叠放遮挡终端仅渲染轻量 34px 标题状态条），静态矢量图标与元数据惰性解析缓存，重型扫描/索引/I/O 全程后台异步不阻塞主线程。
- 代码工作台与空间画布约定：文件预览与源码编辑固定于独立内容区（不随画布缩放，支持一键收起与拖宽）；无限画布专注组织多项目领地的开发任务终端与 AI Agent 终端，支持垂直露标题叠放与一键平铺切换；键盘焦点不在终端或输入框时按住 `Space` 即默认切换全画布抓手拖动（打字态原样保留空格）。
- 窗口与首页体验约定：主窗口最小尺寸下限为 `1080 × 680`（缩放高于 100% 时同步抬升并受显示器工作区安全裁切）；默认开启「记住上次关闭时的窗口位置与尺寸」（`remember_window_bounds = true`）与「关闭窗口时最小化到系统托盘」（`enable_tray = true`、`close_to_tray = true`）；Agent 首页提供「系统/环境 + 安装形态（软件/IDE、CLI、插件）+ 主力/运行中/可更新」正交筛选，支持识别桌面软件/IDE/CLI/插件安装形态、列表正下方一键快捷切换上游配置、真实登录/认证方式与生效端点精准识别、官方最新版本自动检测与一键触发官方更新（更新完成后自动刷新版本与配置状态），以及一键快速打开。
- 版本号偏好：应用版本号严格采用单整数递增规则（`1`、`2`、`3`…，界面展示 `v1`、`v2`、`v3`，不再使用 `x.y.z` 三段式；通过 `npm run version:next` 递增或 `npm run version:set <N>` 指定；Windows PE `VS_FIXEDFILEINFO` 自动映射为 `N.0.0.0` 满足系统规范）。
- 最高性能打包与分发规范：`npm run build` / `npm run pkg` 默认直接编译打包、跳过耗时全量单元测试（需发版测试门禁时显式执行 `npm run pkg:verify` / `npm run build:verify`）；默认使用 `genicon` 缓存 + `-buildvcs=false` + 零拷贝 NTFS 硬链接暂存 + 并行 `.NET ZipFile (Fastest)` + NSIS `zlib` 极速压缩 + `.NET SHA256`（不依赖 PowerShell `Get-FileHash`/`Compress-Archive` 模块；需极限最小体积时显式执行 `npm run pkg:small`）；发布文件夹名称统一小写下划线 `agent_deck`（便携 ZIP 解压根目录 `agent_deck/`、NSIS 默认安装路径 `$LOCALAPPDATA\Programs\agent_deck`），便携版全部数据固定保存在所在目录 `.\data\` 下；所有可分发产物统一输出到仓库根目录 `dist/`（`D:\code\ssx\agent_deck\dist\`，执行 `npm run pkg:open` 一键打开）。
- 严格依赖在线发布的 `github.com/egoist/mygo` 版本，不通过 `replace` 绑定本机目录。
- MyGo 视图与窗口操作仅在主线程执行；全量扫描、SQLite 索引、文件监听、代理转发与外部命令启动均在后台 goroutine 运行，通过 `Window.Update` 安全回写状态。
- 协议转换、配置路径与会话解析以各官方 CLI（Claude Code、Codex、Gemini CLI、Grok Build、OpenCode、Kiro、Cursor、Antigravity 等）实际规范为准，不臆造字段。
- 所有对真实 Agent 配置文件的写入必须经过：语法校验 -> 快照备份 -> 临时文件原子替换；严禁静默覆盖损坏配置或强杀运行中的终端会话。
- 开发态调试体验规范：开发环境默认自动展开 MyGo 原生 UI Inspector；集成底部可调高 DevTools 网络调试停靠面板（`Ctrl+Shift+L` + 顶栏 Dev 实时请求数/异常数徽标），通过 `app/mygo.json` + DEV 徽章图标与 `build.ps1` 构建期正式 `.syso` 严格区分任务管理器/任务栏中的 `AgentDeck Dev` 与正式版 `AgentDeck`；正式发布版经 `-tags mygo_noinspector` 彻底剥离全部开发调试代码与面板。
- 严禁在 WSL 中对本仓库执行依赖安装、编译、构建或运行命令（含 Go 与前端 `npm`/`pnpm`）：代码编辑可在 WSL 下进行，但 **所有依赖安装（`npm install`/`pnpm install`）、编译、构建、测试、打包、前端 `website/` 调试与真机验证一律统一调用 Windows 原生工具链**（防止 WSL 生成 Linux `.bin` 软链或 Linux 原生二进制导致 Windows 终端报错），遵循有界超时与进程树回收纪律；临时验证产物放 `.agent_tmp/YYYYMMDD_任务名/`。
- 次世代 3D 官网偏好（`website/`）：3D 核心主角采用「精密硬件中枢 Nexus Rig」（3D 编织 Nexus X + 可爆炸拆解五层硅晶数据晶圆 + 8 Agent 卫星轨道 + 悬浮实机 GPU 屏）；首屏采用「100% 全宽通栏无边框 3D 展台 + 大屏流式宽容器（`max-w-[1760px]`）」，并内置「完整纯享 3D 工坊模式」（网页全屏自动居中 + 滚轮直缩放/右键平移 + 流光流速定格滑块 + 一键导高清图 + 一键隐藏 HUD + 可选浏览器真全屏）；视觉默认「曜石夜色 + 一键热切冷雾纸白（同步切换 3D 棚拍光影与材质）」；技术栈采用「React 19 + TypeScript + Vite + 纯 Three.js 定制 PBR/GLSL 引擎（零重型封装、完全离线可用）」；极致性能图片规范——官网全部图片与图标严格采用 **SVG 与 WebP**（禁止直接上大体积 PNG）；输出纯静态产物 `website/dist/` 适配 Jenkins 构建与 Nginx 静态托管，并动态对接 `/releases/update-windows-amd64.json`。

## 积木化架构定理与编码铁律（四层同心圆 + 垂直业务域）

本仓采用 **「微内核 + 四层同心圆 + 垂直业务积木（Modular Monolith）+ 双轴可插拔驱动」** 架构，所有新增与重构代码均须严格遵守以下原则与定理（受 `app/arch_guard_test.go` Go AST 自动化门禁持续守卫）：

1. **四层单向依赖（ADP 无环依赖 + SDP 稳定依赖）**：
   - `L0 internal/kit/`：零业务语义原子基础件（`i18n`、`uistore`、`formats`、`filelock`、`secret_vault`、`devnet`、`appicon`、`syspower`、`netproxy`），绝不依赖任何上层。
   - `L1 internal/core/`：平台微内核（`host` 积木契约与窄服务端口、`uikit` 设计系统与通用组件、`config` 域配置节注册、`storage` 五层引擎与 Migration 注册、`model` 跨城只读领域模型、`env`、`telemetry`、`updater`、`buildinfo`），绝不包含具体业务页面与特定协议细节。
   - `L2 internal/drivers/`：双轴可插拔驱动（`protocols/` 星型 Canonical IR + Fast-Path 官方协议积木、`agents/` 按 Agent 纵向收口的能力驱动注册表，以及共享传输/运行时驱动 `ssh`、`terminal`、`git`、`sysnet`），绝不依赖 `modules/` 或 `shell/`。
   - `L3 internal/modules/<domain>/`：垂直业务积木，每个域内纯逻辑核心包（零 UI 依赖，可独立单测与 CLI/MCP 复用）与 `ui/` 视图子包同域归置，对外仅通过 `ui/module.go` 暴露 `host.Feature` 积木入口。**同层 `modules/*` 之间严禁互相 `import`**。
   - `L4 internal/shell/`：极薄工作台外壳（目标 `< 2,500` LOC），只负责窗口/托盘、宿主接口实现、布局容器、统一浮层栈、全局命令面板与模块装配，零业务规则。
2. **一功能一域与可删性检验（CCP 共同变更 + LoB 行为局部性 + 逆康威）**：一个功能的逻辑、存储迁移、UI 状态、视图、弹窗与测试全部物理收敛在 `internal/modules/<domain>/` 内；**黄金检验：删 1 个模块目录 + 删 1 行注册 = 干净移除整个功能且全仓编译全绿**。
3. **编译器锁边界（海勒姆定律）**：严禁跨模块直接访问对方私有结构体字段或互斥锁；一切跨域协作必须走 `core/host.HostContext` 暴露的窄服务端口（`Terminal` / `Editor` / `Navigate` / `Confirm` / `Notify` / `Agents` / `Sessions` / `Gateway`）或 `kit/uistore.EventBus` 强类型事件总线。
4. **开闭注册表与接口隔离（OCP + ISP + 帕纳斯信息隐藏）**：
   - 业务积木仅强制实现最小 `host.Feature` 接口；弹窗/抽屉（`OverlayProvider`）、生命周期与退出保护（`LifecycleHook`）、全局命令（`CommandProvider`）、路由参数接收（`RouteReceiver`）、配置节（`ConfigContributor`）、表迁移（`StorageContributor`）按需实现可选能力接口。
   - 新增或更新 Agent 规范一律落在 `drivers/agents/<agent>/`（或 `declarative` 声明式驱动）；新增或更新模型协议一律落在 `drivers/protocols/<proto>/`（星型 Canonical IR + 同协议 Fast-Path 无损透传 + `RawExtras` 保留官方特性），严禁在业务层新增硬编码 `switch agentID` 或 `switch protocol`。
5. **反熵增与 Clean Slate 命名纪律**：代码按稳定业务域概念归位，严禁新增 `p0_*`、`fix*`、`audit*`、`recheck*` 等按迭代/修补轮次命名的生产或测试文件，严禁拼盘式跨城状态结构体；共享基础设施（如泛型串行防抖落盘队列 `kit/uistore.SerialSaveQueue`、统一浮层栈 `kit/uistore.OverlayStack`）统一复用，不重复手写。
6. **16 语国际化规范保持**：维持 `internal/kit/i18n/catalogs/<lang>.json` 的 16 份单语言扁平 JSON（`t_` 前缀小写下划线键 + 无锁 O(1) 运行时查表 + Go AST 无裸中文守卫）。

## 源码草稿与跨环境终端

- 退出时自动保留未保存源码的本地草稿，下次启动恢复；不自动覆盖项目源码。草稿/工作区落盘失败时保留应用，允许重试、完整导出或明确放弃退出。
- WSL 原生目录中启动 Windows 终端时保持原项目目录；兼容的 Shell 使用 WSL UNC 路径，不兼容时提示切换到兼容 Shell 或取消，禁止静默切到用户主目录。
- 桌面错开叠放的层位坐标不得随选中层变化；点击仅显示并置顶，重复点击不隐藏。

## 数据重置与认证切换

- 共享目录重置仅删除已确认属于 AgentDeck 的数据，不确定项保留并在确认界面列明。
- 更换上游且未明确提供新密钥或选择 OAuth 时，不自动复用旧凭据；仅修改模型或其他元数据保留原认证来源。
