# AgentDeck 协作与架构规则

开发前按改动核对 [CLAUDE.md](CLAUDE.md) 的目录、工具链和验证要求。涉及界面、协议、性能、更新或数据恢复时查对应章节与 [DEC.md](DEC.md) 中的相关决定。既有决定继续有效。

## 核心纪律

- 全程中文沟通，保持代码简洁、模块职责清晰、无空壳抽象。
- 命名偏好：文件夹名与文件名优先使用下划线 `_` 连接，禁用连字符 `-`（便于鼠标双击整体选中复制；仅第三方框架或标准强制约定的路径/文件名如 `icon-dev.png`、`zh-Hans` 除外）。
- 决策交互偏好：遇到架构、交互形态或命名等需用户拍板的关键决策时，优先通过选择器给出带 `(Recommended)` 推荐标记的最佳实践选项供选择。
- 界面按钮偏好：除日夜模式、语言切换、弹窗/抽屉关闭（`×`）等零认知成本的通用图标外，其余功能与操作按钮（含顶栏快捷入口、卡片/列表操作行、抽屉工具栏）一律带清晰简短的文字标签，避免纯图标按钮。
- 极简低噪与去啰嗦界面铁律：
  - **拒绝二次重复标题栏与啰嗦副标题**：主侧栏/分区导航已清晰标明当前页面，主内容区不再堆砌「厚重卡片框 + 重复模块大标题 + 长段副标题介绍」；存在高频操作或状态徽标时收口为单行紧凑工具条，无顶部操作时直接省略顶部栏（如偏好设置全页模式）。
  - **自解释选项零废话说明**：打开方式（完整页面/右侧抽屉）、语言、时区、外观、主题、字体等一眼看懂的选项采用紧凑分段按钮或芯片行，**不配冗长描述与双行解释卡片**；仅在涉及不可逆操作、重启生效或非直觉副作用时保留极短单行提示，减轻视觉与阅读负担。
  - **低眩光三层色阶与去边框降噪**：禁用刺眼纯白 `#ffffff`、高饱和荧光色与“边框套边框”，浅色采用三层哑光冷雾白（侧栏/次级槽 `#e6eaf1` < 画布 `#edf0f5` < 卡片 `#f8fafc`），深色采用深邃曜石（侧栏 `#10151f` < 画布 `#131823` < 卡片 `#1b2232`，文字 `#d8e1ee`），主色克制用钴蓝（`#2563eb` / `#3b82f6`）；优先用表面色阶差与极轻阴影分层，输入/下拉/分段轨道平时靠微凹色阶识别，仅聚焦、筛选生效或报错时显边线/光环；亮度滑块（`35%~100%`）整屏统一同步压暗无布局副作用，对比度滑块（`80%~135%`）靠拉开色阶深度与文字清晰度提升层次（严禁加粗边框充当对比度）；列表与表格模块的多选勾选列及中文批量操作条默认常驻显示，未勾选时置灰禁用（禁勾选后才弹出导致布局跳动）。
  - **全局克制丝滑切换动效**：主侧栏与设置/二级导航激活指示条使用 `ui.Show(isActive, ...)` + `uikit.NavIndicatorMotion` / `uikit.TabIndicatorMotion` 实现弹簧滑翔（仅随激活项变化触发，严禁 hover 重建节点），按钮/芯片统一带 `uikit.ControlMotion`，全部模块页及子页签/分区切换统一挂 `uikit.PageEnterMotion`（140ms 纯 GPU 淡入轻浮，静置 0 FPS）。
  - **主题字号、右键菜单与原生控件统一**：全窗口（含独立浮窗/Quake 窗/提权窗）启用 `c.SetMenuPresentation(ui.PopoverMenus)`，并将 `ui.Theme.FontSize` 对齐正文紧凑密度 **`p.FS(12)`**（随用户字号缩放），消除右键菜单与内置控件偏大；界面 chrome 零硬编码 `FontSize(字面量)` 与零裸 `ui.Text`；分段控件统一用 `uikit.RenderSegmented`（保留 ARIA `RadioGroup` 与方向键导航）。
  - **弹窗安全区、居中与退场动效**：使用 `TitleBarHiddenInset` 的窗口，所有弹窗/抽屉/Toast 统一通过 `uikit.OverlaySafeTop(c)`（下限 46px，`c.TitleBar().Peek()` 零未追踪读）与 `uikit.OverlayMaxHeightFunc` 避让系统顶栏与原生关闭按钮；`ui.Overlay` 内遮罩与居中容器须同为**直接一级子节点**并分别挂 `BackdropMotion`/`ModalMotion`，避免退场动效失效。
  - **弹出菜单锚点生命周期铁律（防移动鼠标菜单消失）**：MyGo 中所有 `.Menu(...)` / `.PopoverMenuButton(...)` / `.ContextMenu(...)` 都会向当前响应式作用域（`ui.Show` / `ui.DynamicOn` / `ui.For`）注册 `reactive.OnCleanup(t.close)`，锚点一旦卸载或重建就会瞬间强制关闭已展开的弹出菜单。**严禁**将带弹出菜单的按钮放进仅靠 `hover` 保活的 `ui.Show(hovered)` / `ui.Show(isActive || hovered)`（鼠标移向菜单离开原行时 `OnHover(false)` 卸载按钮导致菜单秒消失），也**严禁**放进随高频无关状态（`termRev`、hover、计时器、裸 `rev`）重建的 `ui.DynamicOn`；**标准写法**：在 `ui.Show` 之外声明 `openSig := ui.NewSignal(false)`，按钮改用 `.PopoverMenuButton(build, ui.PopoverMenuButtonOptions{Open: openSig})`，并在所有包裹该按钮的 `ui.Show` 条件中显式追加 `|| openSig.Get()` 保活（同时保持锚点行悬停态高亮），工具栏菜单按钮优先放在不随无关状态重建的稳定外层作用域（受 `app/arch_guard_test.go` AST 门禁与无头指针离行单测双重守卫）。
  - **响应式信号洁净、防回跳滚轮与编辑器/Diff 体验**：渲染体或点击回调内非响应式读取 `c.Theme()`/`CursorPos()` 须包 `ui.Untrack`（回归单测断言 `tt.Untracked() == 0`）；`AttachResponsiveWheelScroll` 须检测外部滚距变化重置目标杜绝反向回跳；配置/冲突/历史 Diff 默认采用可双侧拖选复制的 `editor.DiffSplit`（保留切换统一视图），代码编辑器支持聚焦态 `Ctrl+=/-/0` 与 `Ctrl+滚轮` 独立缩放、原生 GPU 文件小地图、VS Code 风格未保存指示及「顶部横排 ↔ 左侧可拖宽垂直标签栏 + 按项目分组下拉」双形态。
  - **三态配置高光、短路径直达与窄窗版本韧性**：已启用或偏离默认值的配置/开关行渲染左侧 `2–3px` 主题色竖条 + 低饱和自适应底色并同行常显生效模式标签；待保存修改采用琥珀色竖条 + 暖色底板 + 可一键单行还原胶囊（联动回滚互斥项与临时预选态）；搜索框、筛选芯片与下拉器激活/非默认态同步高亮边框与底色，分组标题与偏好面板显示已开/待保存计数徽标、非默认圆点与一键恢复默认；高频路径 ≤ 2～3 步（禁 `opacity: 0` 悬停隐藏操作按钮，前置阻塞内联一键处理，全文拖选复制不误触）；品牌区、底部常驻状态条（侧栏收起仍可见）及关于/设置区常显构建自动注入版本号，高优异常/更新告警在最小窗口尺寸下独立保底常显可点。
- 极致性能原则：追求原生 GPU 级极致流畅与低占用。高频 60/120fps 交互路径（平移、缩放、拖拽、滚屏）严禁同步磁盘写入、全量缓冲扫描或冗余每帧大对象分配（状态落盘走防抖异步）；无限画布实施视口视锥裁剪与叠放按需挂载（仅顶层可见终端渲染完整终端网格，被叠放遮挡终端仅渲染轻量 34px 标题状态条），静态矢量图标与元数据惰性解析缓存，重型扫描/索引/I/O 全程后台异步不阻塞主线程。
- 代码工作台与空间画布约定：文件预览与源码编辑固定于独立内容区（不随画布缩放，支持一键收起与拖宽）；无限画布专注组织多项目领地的开发任务终端与 AI Agent 终端，支持垂直露标题叠放与一键平铺切换；键盘焦点不在终端或输入框时按住 `Space` 即默认切换全画布抓手拖动（打字态原样保留空格）。
- 窗口与首页体验约定：主窗口最小尺寸下限为 `1080 × 680`（缩放高于 100% 时同步抬升并受显示器工作区安全裁切）；默认开启「记住上次关闭时的窗口位置与尺寸」（`remember_window_bounds = true`）与「关闭窗口时最小化到系统托盘」（`enable_tray = true`、`close_to_tray = true`）；Agent 首页提供「系统/环境 + 安装形态（软件/IDE、CLI、插件）+ 主力/运行中/可更新」正交筛选，支持识别桌面软件/IDE/CLI/插件安装形态、列表正下方一键快捷切换上游配置、真实登录/认证方式与生效端点精准识别、官方最新版本自动检测与一键触发官方更新（更新完成后自动刷新版本与配置状态），以及一键快速打开。
- 版本号偏好：应用版本号严格采用单整数递增规则（`1`、`2`、`3`…，界面展示 `v1`、`v2`、`v3`，不再使用 `x.y.z` 三段式；通过 `npm run version:next` 递增或 `npm run version:set <N>` 指定；Windows PE `VS_FIXEDFILEINFO` 自动映射为 `N.0.0.0` 满足系统规范）。
- 最高性能打包与分发规范：`npm run build` / `npm run pkg` 默认直接编译打包、跳过耗时全量单元测试（需发版测试门禁时显式执行 `npm run pkg:verify` / `npm run build:verify`）；默认使用 `genicon` 缓存 + `-buildvcs=false` + 零拷贝 NTFS 硬链接暂存 + 并行 `.NET ZipFile (Fastest)` + NSIS `zlib` 极速压缩 + `.NET SHA256`（不依赖 PowerShell `Get-FileHash`/`Compress-Archive` 模块；需极限最小体积时显式执行 `npm run pkg:small`）；发布文件夹名称统一小写下划线 `agent_deck`（便携 ZIP 解压根目录 `agent_deck/`、NSIS 默认安装路径 `$LOCALAPPDATA\Programs\agent_deck`），便携版全部数据固定保存在所在目录 `.\data\` 下；所有可分发产物统一输出到仓库根目录 `dist/`（`D:\code\ssx\agent_deck\dist\`，执行 `npm run pkg:open` 一键打开）。
- 严格依赖在线发布的 `github.com/egoist/mygo` 版本，不通过 `replace` 绑定本机目录。
- MyGo 视图与窗口操作仅在主线程执行；全量扫描、SQLite 索引、文件监听、代理转发与外部命令启动均在后台 goroutine 运行，通过 `Window.Update` 安全回写状态。
- 协议转换、配置路径与会话解析以各官方 CLI（Claude Code、Codex、Gemini CLI、Grok Build、OpenCode、Kiro、Cursor、Antigravity 等）实际规范为准，不臆造字段；处理相关问题时按 [CLAUDE.md](CLAUDE.md) 所列本地官方源码/逆向目录与 `CLIProxyAPI` / `sub2api` / `cc-switch` / `new-api` / `llysc` 等参考项目核对请求数据链路，最终以官方参数与路径为准。
- 对外界面与文案简约铁律：底层架构、存储引擎、内部协议实现与部署细节只留在指导文件（`AGENTS.md` / `CLAUDE.md` / `DEC.md`），严禁在官网、桌面应用界面文案或 `README.md` 中宣传底层技术栈、架构分层或使用“次世代/重炮/底座/硬核/全链路”等堆砌式宣传语；应用内「存储」页不展示底层数据库引擎徽章，「关于」页默认折叠技术栈与依赖明细。
- 所有对真实 Agent 配置文件的写入必须经过：语法校验 -> 快照备份 -> 临时文件原子替换；严禁静默覆盖损坏配置或强杀运行中的终端会话。
- 开发态调试体验规范：开发环境默认自动展开 MyGo 原生 UI Inspector；集成底部可调高 DevTools 网络调试停靠面板（`Ctrl+Shift+L` + 顶栏 Dev 实时请求数/异常数徽标），通过 `app/mygo.json` + DEV 徽章图标与 `build.ps1` 构建期正式 `.syso` 严格区分任务管理器/任务栏中的 `AgentDeck Dev` 与正式版 `AgentDeck`；正式发布版经 `-tags mygo_noinspector` 彻底剥离全部开发调试代码与面板。
- 严禁在 WSL 中对本仓库执行依赖安装、编译、构建或运行命令（含 Go 与前端 `npm`/`pnpm`）：代码编辑可在 WSL 下进行，但 **所有依赖安装（`npm install`/`pnpm install`）、编译、构建、测试、打包、前端 `website/` 调试与真机验证一律统一调用 Windows 原生工具链**（防止 WSL 生成 Linux `.bin` 软链或 Linux 原生二进制导致 Windows 终端报错），遵循有界超时与进程树回收纪律；临时验证产物放 `.agent_tmp/YYYYMMDD_任务名/`。
- 官网偏好（`website/`）：围绕产品能力、实机界面、3D 交互展台（仅纯产品功能介绍，零底层架构与引擎术语）、支持工具与双形态下载保持简约直观；视觉默认「曜石夜色 + 一键热切冷雾纸白」并保留「纯享 3D 工坊」交互；技术实现采用 React 19 + TypeScript + Vite + 纯 Three.js（全站位图仅用 WebP、矢量仅用 SVG），纯静态产物 `website/dist/` 适配 Jenkins + Nginx 并动态读取 `/releases/update-windows-amd64.json`。

## 最简实现与禁止过度防御

- 默认信任内部调用契约、类型系统、框架保证及已完成的上游校验，同一数据同一约束只校验一次。
- 新增防御、兼容、兜底及异常处理必须有明确的触发路径或业务契约依据，禁止以“以防万一”“未来可能”为由添加。
- 禁止无依据的判空、类型转换、默认值、重复校验、异常吞噬和静默降级。内部契约被破坏时应暴露错误并修复源头。
- 不为假想需求预留扩展点、配置项、兼容层或抽象层。
- 保留必要的系统边界校验、安全、权限、并发、幂等、数据一致性及明确约定的业务容错。
- 每次实现完成后，主动检查本次 Diff，删除所有没有实际必要性的防御分支、兜底、抽象和冗余代码，在保持业务正确性的前提下交付最简实现。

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

## 极致性能量化红线与反模式防复发铁律

面向 60/120fps 原生 GPU 体验与低功耗常驻，新增与改动代码必须守住以下 8 条量化红线（严禁重犯历史高频性能反模式）：

1. **UI 主线程帧预算（`< 1ms` 视图构建、0 系统调用、0 全量深拷）**：`View()`/`Render()` 内严禁调用文件/注册表/SQLite/DPAPI/子进程/`exec.LookPath`/正则编译，严禁每帧深拷贝大切片（`Catalog()`、`AllSessions()`、`Environments()`、`EditBuf.String()`）或急切求值 `pick(cond, i18n.Tf(...), ...)`；列表过滤/排序/聚合/徽标/脏态判定一律基于单调版本号 + `kit/uistore.Memo` 做到命中 `O(1)` 零分配；超过 **60 行** 的滚动列表/大纲/文件树必须虚拟化（`ui.List` 或固定行高视口裁切）。
2. **流式渲染节流与拖拽防抖**：AI 流式输出/终端预览严禁逐 token 触发 `win.Update` 与 `+=` 字符串拼接，须走 `strings.Builder` + `≥33ms`（≤30Hz）合并刷帧 + 增量块级渲染；分割条/窗口/画布高频拖拽落盘必须延迟快照防抖（`≥300ms`），严禁 `delay=0` 每像素触发 `AtomicWriteFile`/`FlushFileBuffers`；终端雷达/预览严禁周期全量导出 `term.Text()`（一律复用有界环形缓冲 `OutputPreview`）。
3. **静置与托盘零唤醒（0 FPS / 0 Hz 轮询）**：严禁常驻短间隔轮询（如 `WaitForSingleObject(25ms)` 40Hz 唤醒、无条件 1Hz `win.Update()` GPU 重绘、空队列常驻 `time.Ticker`）；阻塞等待一律事件驱动（`WaitForMultipleObjects(INFINITE)` + 取消事件），定时刷新须实现 `host.TickNeedChecker` 按需唤醒 UI，窗口隐藏至托盘后后台低频维护走 `mygo.RunOnMain` 不触发 GPU 重绘。
4. **零无谓子进程与 WSL 9P 节流**：纯 Win32 API / 注册表 / 确定性本地元数据可完成的探测（内存/电源/启动项/Defender 排除项、AppX `AppModel\Repository\Packages`、`GetExtendedTcpTable/UdpTable`、`nvml.dll`、`DnsFlushResolverCache`、`npm/cargo/pip` 包元数据、`.cmd` shim 指向 `package.json`）严禁冷启 `powershell.exe`/`reg.exe`/`netstat`/`ipconfig`/`nvidia-smi`/`cmd.exe`；必要子进程须批量合并（禁止循环内逐项 `exec.Command`）、并发加 `singleflight` 防惊群；`\\wsl.localhost` 9P 路径优先单次 `os.ReadDir` 或 WSL 侧单进程批处理（`rg`/`git grep`/单脚本），禁止循环百次串行 9P `os.Stat`/`ReadFile`。
5. **DPAPI / 凭据边界与锁粒度**：Windows `CryptUnprotectData` 为跨进程 LSASS RPC（~0.5–1.5ms/次），严禁出现在 UI 渲染帧、列表刷新、网关每请求热路径或批量去重循环中；列表/去重仅查未加密元数据列，高频只读凭据在业务层以 `atomic.Pointer` 缓存并在变更时失效，严禁在 L0 `secret_vault` 做绕过 `VaultLockManager` 锁屏清零边界的全局明文缓存。
6. **存储索引与零拷贝协议热路径**：
   - **DuckDB**：禁止循环逐行 `INSERT`/`ON CONFLICT DO UPDATE`（~15ms/行）；批量写入须在 Go 内存预聚合小时桶/槽位 + 显式列名多行 SQL `INSERT`（异步微批刷盘，退出 5s 宽限期同步落盘），维持 `SetMaxOpenConns(1)` 防死锁；0 Parquet 归档直查热表跳过 `UNION ALL`/`QUALIFY`，有归档先谓词下推再合并去重。
   - **SQLite / FTS5 / 算法**：前缀查询禁用 `LIKE 'prefix:%'`（默认大小写不敏感失效 B-Tree 索引），改用 `>= 'prefix:' AND < 'prefix;'`；禁 N+1 点查与冷启干净状态全删重建镜像；FTS5 CJK 1–2 字词元禁加 `*` 通配，词元化/向量化在锁外零分配预计算；热路径禁 $O(N^2)$（如循环 `utf8.Valid`、倒置 `S×A` 重复原子写盘）。
   - **网关与日志**：日志脱敏/SSE 用量解析先做逐正则字节/关键词门控再进正则或 JSON；同协议透传无变更直接零拷贝返回原 `[]byte`（严禁无条件 `Unmarshal+Marshal` 破坏 Prompt Cache 键序，须守住 `thought_signature` 与非法 ID 检查）；协议解码走单趟 `map[string]json.RawMessage` 杜绝 4–6 遍重复解析；无关配置变更禁调用 `CloseIdleConnections()`，不可达主机按传输层错误短路同 `Host` 候选 URL。
7. **SFTP 流水线与启动/编译/资源红线**：
   - SFTP 统一收口 `L2 internal/drivers/sftp`（禁止跨模块拷贝漂移），默认开启并发读写流水线（`UseConcurrentReads/Writes` + `ReadFrom/WriteTo`）、禁持全局锁发网络 RTT、续传优先远端 `head -c | sha256sum`（平滑回退）。
   - **包 `init()` 零重计算**：严禁 `init()` 解析多 MB JSON/全量 SVG/扫盘（`i18n` 按语种 `sync.Once` 懒加载并守住 `errcode` 仅查已加载语种；图标/字体按需解码，内置小图标限幅 `≤128×128`）；`SharedReadOnly` 子进程不分配 64 MB 字节缓存；重型 CGO 驱动（如 `duckdb-go/v2`）走独立驱动包按需注册、开发/测试启用动态链接、独立 `t.TempDir()` 单测加 `t.Parallel()`，核心热路径配套 `Benchmark*` 回归守卫。
8. **3D 官网（`website/`）渲染与首包红线**：3D 热点投影/鼠标倾斜严禁 `setState` 触发 React 重渲染（直写 DOM `ref.style.transform`）；禁用触发全屏二次渲染的 `transmission` 材质（改用 PBR `clearcoat` 反射玻璃），重复网格合批/实例化，暗/亮 `PMREM` 双缓存复用，离屏/隐藏/定格收敛即停 `requestAnimationFrame`；`vite.config.ts` 显式拆分 `react-dom/client`+`scheduler`，3D 引擎与 16 语种词表全部动态按需懒加载，字体子集 WOFF2，位图严格 WebP+SVG。

## 源码草稿与跨环境终端

- 退出时自动保留未保存源码的本地草稿，下次启动恢复；不自动覆盖项目源码。草稿/工作区落盘失败时保留应用，允许重试、完整导出或明确放弃退出。
- WSL 原生目录中启动 Windows 终端时保持原项目目录；兼容的 Shell 使用 WSL UNC 路径，不兼容时提示切换到兼容 Shell 或取消，禁止静默切到用户主目录。
- 桌面错开叠放的层位坐标不得随选中层变化；点击仅显示并置顶，重复点击不隐藏。

## 数据重置与认证切换

- 共享目录重置仅删除已确认属于 AgentDeck 的数据，不确定项保留并在确认界面列明。
- 更换上游且未明确提供新密钥或选择 OAuth 时，不自动复用旧凭据；仅修改模型或其他元数据保留原认证来源。
