<div align="center">

<img src="website/public/brand_nexus.svg" width="84" height="84" alt="AgentDeck Logo" />

# AgentDeck (`agent_deck`)

**面向多 AI 编程智能体的原生 GPU 桌面集合工作台**

纯 Go 1.27 + MyGo (`v1.0.0-beta.6`) 原生 GPU UI（零 Electron / 零 WebView2 依赖） · 五层嵌入式本地数据底座 · 16 语实时热切换（含阿拉伯语原生 RTL）

[3D 官方网站](https://agentdeck.itssx.com) · [最新版本清单 (Windows x64)](https://ossacc.itssx.com/releases/agent_deck/update-windows-amd64.json) · [GitHub 仓库](https://github.com/SunSeekerX/agent_deck)

</div>

<p align="center">
  <img src="website/public/previews/agents_dark.webp" alt="AgentDeck v3 Agent 配置中心（曜石夜色）" width="100%" />
</p>

> AgentDeck 将 Windows 本机、WSL 与远程 SSH 中的 **39 款主流 AI 编程智能体** 统一收口于一座原生 GPU 工作台——集配置管理与上游秒切、并发终端指挥塔、无限画布代码工作台、6 协议星型本地网关、全 Agent 对话历史混合检索、SSH/SFTP、以及硬件体检/空间分析/系统优化/软件与驱动管理等 **23 个垂直业务积木模块** 于一身。

---

## 实机界面预览（2560 × 1600 原生 GPU 直出）

### 护眼日夜双模式 · Agent 配置与上游秒切

<table>
  <tr>
    <td width="50%" align="center">
      <img src="website/public/previews/agents_dark.webp" alt="Agent 配置中心 · 曜石夜色" width="100%" /><br />
      <sub><b>曜石夜色</b> · 自动识别软件/IDE/CLI/插件形态、真实认证方式与官方安全更新</sub>
    </td>
    <td width="50%" align="center">
      <img src="website/public/previews/agents_light.webp" alt="Agent 配置中心 · 冷雾纸白" width="100%" /><br />
      <sub><b>冷雾纸白</b> · 一键热切护眼主题，卡片/列表底部多文件上游配置方案秒切</sub>
    </td>
  </tr>
</table>

### 无限画布代码工作台 & 并发终端指挥塔

<table>
  <tr>
    <td width="50%" align="center">
      <img src="website/public/previews/canvas_light.webp" alt="无限画布代码工作台" width="100%" /><br />
      <sub><b>无限画布工作台</b> · 固定源码/文档区 + 视口裁剪多项目终端领地 + 鸟瞰小地图</sub>
    </td>
    <td width="50%" align="center">
      <img src="website/public/previews/terminal_dark.webp" alt="并发终端指挥塔 · 宽屏终端坞" width="100%" /><br />
      <sub><b>宽屏终端坞 (ConPTY + Ghostty VT)</b> · 上区 WSL Agent 叠放 + 底部 Win 常驻服务</sub>
    </td>
  </tr>
</table>

### 协议路由网关 & 全 Agent 统一对话历史

<table>
  <tr>
    <td width="50%" align="center">
      <img src="website/public/previews/gateway_dark.webp" alt="本地协议转换与聚合网关" width="100%" /><br />
      <sub><b>本地协议网关</b> · 6 协议星型互转、24h 流量趋势、DuckDB 2.0 分析与安全护栏</sub>
    </td>
    <td width="50%" align="center">
      <img src="website/public/previews/sessions_light.webp" alt="统一对话历史中心" width="100%" /><br />
      <sub><b>对话历史中心</b> · Zvec + FTS5 毫秒混合检索、折叠思考链、文件 Diff 与一键终端续聊</sub>
    </td>
  </tr>
</table>

### 硬件体检 · 极速空间分析 · Win 优化 · 软件与垃圾清理

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/hardware_info_dark.webp" alt="硬件配置与 AI 算力评估" width="100%" /><br />
      <sub><b>硬件配置与 AI 算力评估</b> · CPU/GPU/DDR5/NVMe 拓扑识别与本地模型推理评分</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/disk_lens_light.webp" alt="空间占用分析" width="100%" /><br />
      <sub><b>NTFS $MFT + WSL 空间分析</b> · 百万文件秒级直扫、软件归属识别与系统防误删护栏</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/win_tweak_dark.webp" alt="Windows 系统优化与安全精简" width="100%" /><br />
      <sub><b>Win 优化</b> · 105 项声明式调优、UCPD 与 Defender 态势、场景预设与永久 Baseline 回退</sub>
    </td>
    <td width="50%" align="center">
      <img src="website/public/previews/software_dark.webp" alt="专业软件管理" width="100%" /><br />
      <sub><b>软件管理</b> · 18ms 首屏 Win32/Store 盘点、WinGet 联动、静默批量卸载与深度残留清理</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/junk_cleaner_dark.webp" alt="分级透明垃圾清理" width="100%" /><br />
      <sub><b>垃圾清理</b> · 零注册表清理、AI 智能体安全缓存净化、运行中进程保护与回收站隔离</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/ssh_workbench_dark.webp" alt="SSH 多主机工作台" width="100%" /><br />
      <sub><b>SSH 多主机工作台</b> · 树形主机/跳板分组、双分屏原生 GPU 终端与实时资源监控条</sub>
    </td>
  </tr>
</table>

### 16 种开发语言热切换与阿拉伯语原生 RTL

<p align="center">
  <img src="website/public/previews/about_rtl_ar.webp" alt="16 语言原生阿拉伯语 RTL 镜像" width="88%" />
</p>

---

## 核心能力全景（23 个垂直业务积木）

### 1. AI 智能体中枢（`GroupAgents`）

- **全生态 Agent 配置中心与上游秒切 (`modules/agents`)**：自动发现 Windows + WSL + SSH 下 **39 款主流 AI 编程智能体**（Claude Code、Codex CLI、Gemini CLI、Grok Build、OpenCode、Kiro、Cursor、Antigravity、Copilot CLI、Cline、Roo Code、Hermes、Pi、Kimi Code、OpenClaw、Aider、Goose 等）及任意自定义配置文件；精准识别桌面/IDE/CLI/插件形态、真实 OAuth/API 认证来源与生效端点，支持卡片/表格双视图、多文件上游方案一键切换、本地模型模板、语法高亮源码编辑 + 文件小地图 + 实时 Diff 对比与官方版本更新检测。
- **OAuth 多账号保险库 (`modules/accounts`)**：Windows DPAPI 加密托管多账号凭据与切换轨道。
- **统一对话历史中心 (`modules/sessions`)**：并发增量扫描各 Agent 原生会话（JSONL / SQLite / JSON），基于 **Zvec Proxima + 原生 C SQLite FTS5** 实现毫秒级中英文混合检索，原生 GPU 渲染 Markdown、折叠思考链、工具调用与 `+N -M` Diff，支持 Turn 大纲、跨 Agent 交接与内置终端一键恢复续聊。
- **本地协议路由与聚合网关 (`modules/gateway`)**：支持 **Direct / Routing / Aggregation** 三模式，严格对齐 **Claude Messages / OpenAI Responses / OpenAI Chat / Google Gemini / xAI Grok Responses / Kiro** 线格式（同协议零拷贝透传保留 Prompt Cache 键序），内置 429/5xx 故障转移、24 小时 DuckDB 流量趋势与中转密钥防漏安全护栏。
- **MCP / Rules & Skills 安全同步中心 (`modules/mcp_sync`)**：跨 9 类 Agent 原生 Schema（JSON / JSONC / TOML）统一同步 MCP 服务器、规则文件（`CLAUDE.md` / `AGENTS.md` / `GEMINI.md` 等）与 Skills 目录。
- **快速引导、费用账本、命令速查与多模型竞技场 (`quickstart` / `cost_ledger` / `cmd_guide` / `chat`)**：中转目录模型探测一键接入、AI 费用与 5h/7d 配额窗口统计、180+ 官方命令速查与多模型对比对话。

### 2. 终端、代码与远程工作台（`GroupConnect`）

- **代码工作台与无限空间画布 (`modules/code_workspace`)**：专属 `.deck_ws.json` 与 VS Code `.code-workspace` 万能解析导入；源码编辑区（含文件小地图与独立缩放）固定不缩放，无限画布专注组织多项目开发终端领地（桌面错开 / 垂直叠放 / 书脊叠放 / 一键平铺 / 宽屏终端坞 / 2×2 监工矩阵），视口视锥裁剪与非顶层 34px 轻量状态条确保 60/120fps 流畅。
- **多 Agent 并发终端指挥塔 (`modules/terminal`)**：基于 ConPTY + Ghostty `libghostty-vt` 原生 GPU 渲染，自动同步 Windows Terminal Profile，支持状态提醒雷达（`Alt+N` 秒切待处理对话）、分屏/拆出独立窗与 Quake 下拉终端。
- **SSH 多主机工作台 & 双栏 SFTP (`modules/ssh` / `modules/sftp`)**：支持跳板机继承、端口转发隧道、DPAPI 主密码加密库、并发流水线 SFTP 传输与远端外部编辑。
- **内置本地只读 MCP Server (`modules/mcp_server`)**：对外以标准只读 MCP 暴露本地会话与工作台检索能力。

### 3. 系统诊断与开发者运维（`GroupTools`）

- **硬件配置与 AI 算力评估 (`modules/hardware_info`)**：零子进程原生识别 CPU/GPU/内存颗粒与频率/NVMe/显示器/网卡/音频与固件拓扑，评估本地大模型推理算力与量化推荐。
- **NTFS `$MFT` + WSL 原生空间分析 (`modules/disk_lens`)**：按需 UAC 提权直读 `$MFT`（百万级文件秒级完成）+ 内嵌静态 Linux Helper 绕过 9P 秒扫 WSL 与 `ext4.vhdx` 膨胀诊断，集成四层软件归属识别与 Windows 原生 Shell 右键菜单。
- **环境管理与开发者工具商店 (`modules/env_manager`)**：薄壳集成 `nvm` / `fnm` / `uv` / `rustup` / JDK / Go / PHP / .NET，可视化管理 Windows/WSL 环境变量与 PATH（含冲突诊断与快照回滚）、生态缓存清理、项目版本绑定及全局包升级。
- **Win 优化 (`modules/win_tweak`)**：105 项兼容 Windows 10/11 的声明式优化、UCPD 与 Defender 态势、一键场景预设、写前永久 Baseline 快照回退与按需 UAC 提权。
- **软件管理、驱动管理与垃圾清理 (`software_manager` / `driver_manager` / `junk_cleaner`)**：18ms 盘点 Win32/Store 软件与深度残留、纯官方渠道驱动巡检与 DriverStore 清理、分级透明零注册表垃圾清理（保护 AI 记忆与凭据）。
- **分层网络诊断与多线程测速 (`modules/network`)**：DNS/TCP/TLS/TTFB 分段测速、直连 vs 代理双轮带宽对比、端口占用/Hosts/系统代理管理。
- **文件占用解除与安全原子写 (`kit/filelock` + `kit/formats`)**：基于 Windows Restart Manager (`rstrtmgr.dll`) 精准识别占用进程并支持一键解除重试；所有配置文件写入均经语法校验 -> 快照备份 -> 临时文件原子替换（保留 JSONC/TOML/`.env` 原有注释）。

---

## 架构与五层嵌入式本地数据底座

### 四层同心圆 + 垂直业务积木（Go AST 自动化门禁守卫）

```text
L0 internal/kit/      # 零业务语义基础件（i18n 16语 / formats / filelock / secret_vault / uistore / winelev / winfs）
L1 internal/core/     # 平台微内核（host 积木契约 / uikit 设计系统 / config / storage 五层底座 / updater）
L2 internal/drivers/  # 双轴可插拔驱动（protocols 星型 IR + Fast-Path / agents 能力驱动 / ssh / terminal / sftp / winclean / windrv）
L3 internal/modules/  # 23 个垂直业务积木（同层零互引，删 1 目录 + 删 1 行注册 = 干净移除整个功能）
L4 internal/shell/    # 极薄工作台外壳（窗口/托盘、布局容器、统一浮层栈、命令面板与模块装配）
```

### 本地五层高性能数据引擎（`internal/core/storage`）

| 层级 | 引擎 | 职责 | 落盘位置 |
| :--- | :--- | :--- | :--- |
| **热缓存层** | `Otter v2` + `FastCache` | 进程内纳秒级无锁 S3-FIFO 对象缓存 + 堆外零 GC 字节缓存 | 内存 |
| **核心事务层** | `Turso Rust (tursogo)` MVCC | 会话元数据、SSH 主机/隧道/凭据、OAuth 多账号库、变更记录 | `core/agent_deck.db` |
| **高吞吐 KV 层** | `CockroachDB Pebble v2` (zstd) | 会话详情压缩缓存、终端分页缓冲、网关抓包缓冲 | `kv/pebble/` |
| **列存分析层** | `DuckDB 2.0 LTS` + Parquet | 代理网关请求流水、小时级预聚合统计、测速与主机监控时序 | `analytics/metrics.duckdb` |
| **混合检索层** | `Alibaba Zvec` + 原生 C `SQLite FTS5` | Proxima HNSW 向量 + BM25 与 `trigram` 精确中文子串 RRF 融合检索 | `search/zvec/` & `fallback_fts.db` |

- **双形态分发与隔离目录**：
  - **绿色免安装便携 ZIP**：根目录仅含 `agent_deck.exe`、`portable.flag`、`lib/` 与 `resources/`，全部配置、数据库、快照、备份与索引固定保存在所在目录 `.\data\` 下；
  - **Windows NSIS 安装包**：默认安装至 `$LOCALAPPDATA\Programs\agent_deck`（免 UAC），数据落 `%APPDATA%\agent_deck`，支持升级前自动全量备份与覆盖平滑升级。

---

## 快速开发与构建（Windows）

依赖：Windows Go `1.27.3+` + MinGW-w64 UCRT (`gcc`/`g++`，用于 `CGO_ENABLED=1` 静态链接 DuckDB 2.0 与原生 C SQLite，不引入外部 MinGW DLL) + NSIS (`makensis.exe`，用于生成安装向导；在线拉取 `github.com/egoist/mygo`，无本地 `replace`；仓库根 `package.json` 仅作快捷命令入口，无需根级 `node_modules`）。

```powershell
pnpm native:libs      # 一键拉取并同步原生库至 app/lib/ (ghostty-vt.dll + zvec_c_api.dll + conpty)
pnpm demo             # 热重载演示模式（不触碰本机真实配置）
pnpm demo:dark        # 热重载深邃夜间演示模式
pnpm dev              # 热重载开发模式（自动隔离至 %APPDATA%\agent_deck_dev，自动展开 UI Inspector + 网络面板）
pnpm dev:real         # 热重载开发模式并显式挂载真实生产数据目录联调（界面标识 DEV · REAL）
pnpm test             # 运行全部包单元测试与无头 UI 交互测试
pnpm vet              # 运行 go vet 静态检查
pnpm icon:gen         # 重新生成 4x 超采样应用图标 PNG 与 Windows .syso
pnpm build            # 编译 Release 版 agent_deck.exe（含 objdump 静态链接纯净校验）
pnpm pkg              # 极速并行双产物打包：绿色便携 ZIP + Windows NSIS 安装包 + SHA256SUMS + 更新清单
pnpm pkg:small        # 极限压缩打包（LZMA Solid + Optimal ZIP）
pnpm pkg:verify       # 全量测试门禁 + 双产物打包
pnpm release          # 极限压缩打包 + 上传 RustFS (ossacc.itssx.com) + 自动保留最近 3 个版本
pnpm release:next     # 版本号 +1 后一键打包上传（网页与客户端自动更新，无需重发官网）
pnpm release:upload   # 直接上传已有 dist/ 产物并清理旧版
pnpm release:dry      # 发布流程安全演练（不写远端）
pnpm verify:ui        # Job Object 托管真机窗口日夜双模式截图验收
```

---

## 站点与发布架构

- **官方网站**：`https://agentdeck.itssx.com`（`website/` 3D 展示官网由 Jenkins 依据 `website/Jenkinsfile` 自动构建并部署至 Nginx）
- **开源仓库**：`https://github.com/SunSeekerX/agent_deck`
- **版本分发与自动更新源**：`https://ossacc.itssx.com/releases/agent_deck/update-windows-amd64.json`（本地通过 `app/scripts/release_s3.mjs` 推送至 S3 兼容对象存储，自动建桶/配置只读策略与 CORS，并保留最近 3 个历史版本；本地上传端点与密钥存放在根目录 `.env.release.local` 并由 `.gitignore` 严格忽略）

发布与恢复机制：

- 发布、续传和历史清理共用远端执行权；第二个任务立即提示冲突并退出，不排队。对象存储必须正确支持 `If-None-Match`、`If-Match` 和 ETag，脚本会先验证这些能力。
- 发布失败后保留 `dist/` 原文件，执行 `npm run release:upload` 自动校验并复用已上传文件、补完根清单。同版本文件内容不同必须递增版本；旧参数 `--overwrite-incomplete` 仅兼容同内容续传，不再删除或覆盖文件。
- 根 `update-windows-amd64.json` 是发布提交点，包含当前两个包的 SHA256；根 `SHA256SUMS.txt` 是随后同步的副本。同步失败时，重试同一版本会补齐副本。
- 默认保留最近 3 个正式发布版本；更高版本的待恢复上传不计入历史名额。删除前将精确对象清单写入 `<prefix>/.release/state.json`，中途失败后，下次发布或 `node app/scripts/release_s3.mjs --prune-only` 会继续清理。不要手工删除这个状态文件。
- 正常失败会释放执行权。断电或进程被强制终止留下执行权时，脚本会输出持有者标识；确认原任务已经停止后，执行 `node app/scripts/release_s3.mjs --unlock <标识>` 解除，再重试原命令。执行权不按时间自动抢占，避免仍在执行的旧删除请求影响新发布；状态文件不记录主机地址、本地路径或凭据。

---

## 命令行启动参数

```powershell
.\app\agent_deck.exe --version               # 输出当前版本号与构建信息
.\app\agent_deck.exe --portable              # 便携模式（全部数据落于可执行文件旁 .\data\）
.\app\agent_deck.exe --real-data             # 开发模式下显式挂载真实生产数据目录联调
.\app\agent_deck.exe --data-dir D:\tmp\ad    # 指定自定义隔离数据目录
.\app\agent_deck.exe --demo                  # 演示模式
.\app\agent_deck.exe --demo --theme dark     # 深邃夜间演示模式
.\app\agent_deck.exe --module sessions       # 启动直达对话历史中心
.\app\agent_deck.exe --config D:\tmp\ad.toml # 指定隔离应用配置
```
