<div align="center">

<img src="website/public/brand_nexus.svg" width="84" height="84" alt="AgentDeck Logo" />

# AgentDeck (`agent_deck`)

**多 AI 编程工具桌面工作台**

支持 Windows、WSL 与远程 SSH · 16 种界面语言热切换（含阿拉伯语 RTL）

[官方网站](https://agentdeck.itssx.com) · [最新版本清单 (Windows x64)](https://ossacc.itssx.com/releases/agent_deck/update-windows-amd64.json) · [GitHub 仓库](https://github.com/SunSeekerX/agent_deck)

</div>

<p align="center">
  <img src="website/public/previews/agents_dark.webp" alt="AgentDeck Agent 配置中心（深色模式）" width="100%" />
</p>

> AgentDeck 用于统一管理 Windows、WSL 与 SSH 环境下的主流 AI 编程工具，集配置与上游切换、对话历史搜索、本地协议网关、多终端并发、代码工作台、SSH/SFTP 及常用系统开发工具于一体。

---

## 界面预览

### 深浅主题 · Agent 配置与上游切换

<table>
  <tr>
    <td width="50%" align="center">
      <img src="website/public/previews/agents_dark.webp" alt="Agent 配置中心 · 深色模式" width="100%" /><br />
      <sub><b>深色模式</b> · 自动识别软件 / IDE / CLI / 插件形态、当前认证方式与版本更新</sub>
    </td>
    <td width="50%" align="center">
      <img src="website/public/previews/agents_light.webp" alt="Agent 配置中心 · 浅色模式" width="100%" /><br />
      <sub><b>浅色模式</b> · 一键切换护眼外观，支持列表底部快速切换多套上游配置</sub>
    </td>
  </tr>
</table>

### 代码工作台与并发终端

<table>
  <tr>
    <td width="50%" align="center">
      <img src="website/public/previews/canvas_light.webp" alt="代码工作台" width="100%" /><br />
      <sub><b>代码工作台</b> · 左侧固定源码编辑区 + 右侧多项目终端画布与小地图</sub>
    </td>
    <td width="50%" align="center">
      <img src="website/public/previews/terminal_dark.webp" alt="并发终端工作台" width="100%" /><br />
      <sub><b>并发终端</b> · 上区并发运行多条 WSL Agent 对话，底部常驻本地开发服务抽屉</sub>
    </td>
  </tr>
</table>

### 本地协议网关与统一对话历史

<table>
  <tr>
    <td width="50%" align="center">
      <img src="website/public/previews/gateway_dark.webp" alt="本地协议网关" width="100%" /><br />
      <sub><b>本地协议网关</b> · 支持多协议转发互转、故障自动切换、请求日志与用量统计</sub>
    </td>
    <td width="50%" align="center">
      <img src="website/public/previews/sessions_light.webp" alt="对话历史中心" width="100%" /><br />
      <sub><b>对话历史</b> · 跨环境全文搜索对话、折叠查看思考过程与文件改动、一键终端续聊</sub>
    </td>
  </tr>
</table>

### 系统与开发工具

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/hardware_info_dark.webp" alt="硬件配置与 AI 算力评估" width="100%" /><br />
      <sub><b>硬件信息</b> · CPU / 显卡 / 内存 / 硬盘配置检测与本地模型运行评估</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/disk_lens_light.webp" alt="空间占用分析" width="100%" /><br />
      <sub><b>空间分析</b> · 快速扫描 Windows 与 WSL 磁盘占用、识别软件目录与残留</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/win_tweak_dark.webp" alt="Windows 系统优化" width="100%" /><br />
      <sub><b>Win 优化</b> · 常用 Windows 10/11 开发者设置、去广告精简与快照一键还原</sub>
    </td>
    <td width="50%" align="center">
      <img src="website/public/previews/software_dark.webp" alt="软件管理" width="100%" /><br />
      <sub><b>软件管理</b> · 已装软件一览、WinGet 关联、批量卸载与卸载残留清理</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/junk_cleaner_dark.webp" alt="垃圾清理" width="100%" /><br />
      <sub><b>垃圾清理</b> · 分级缓存与构建产物清理，保护 AI 工具配置与登录态</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/ssh_workbench_dark.webp" alt="SSH 工作台" width="100%" /><br />
      <sub><b>SSH 工作台</b> · 分组主机树、多屏终端、实时资源状态与 SFTP 文件直编</sub>
    </td>
  </tr>
</table>

### 多语言实时切换

<p align="center">
  <img src="website/public/previews/about_rtl_ar.webp" alt="多语言实时切换与阿拉伯语 RTL" width="88%" />
</p>

---

## 主要功能

### 1. AI 编程工具管理

- **Agent 配置与上游切换**：自动发现 Windows、WSL 与 SSH 下的 Claude Code、Codex、Gemini CLI、Grok Build、OpenCode、Kiro、Cursor、Antigravity 等 39 种主流 AI 编程工具形态及自定义配置；识别当前认证方式与生效端点，支持多套上游方案一键切换、保留注释安全编辑、Diff 对比、自动快照回滚及官方版本更新检查。
- **OAuth 多账号管理**：本地加密保存多账号凭据，支持快速查看与切换。
- **统一对话历史**：自动汇总各工具本地对话记录，支持跨环境全文搜索、Markdown 与思考过程展示、工具调用与 Diff 统计，并可在终端一键恢复对话。
- **本地协议网关**：支持直连、按规则路由与聚合故障转移，兼容 Claude Messages、OpenAI Responses / Chat、Gemini、Grok 与 Kiro 协议，内置请求记录、流量统计与密钥防泄漏保护。
- **MCP / Rules / Skills 同步**：跨多款工具统一同步 MCP 服务配置、规则文件（`CLAUDE.md`、`AGENTS.md`、`GEMINI.md` 等）与技能目录。
- **快速引导、费用账本与命令速查**：提供新手接入引导、费用与配额统计、常用命令速查及多模型对比对话。

### 2. 终端、代码与远程工作台

- **代码工作台与终端画布**：支持 `.deck_ws.json` 与 VS Code `.code-workspace` 工作区导入；左侧固定源码编辑，右侧自由编排多个项目与 Agent 终端（叠放、平铺与分屏）。
- **并发终端**：自动同步 Windows Terminal 与 WSL 环境，支持多 Agent 并发任务启动、2×2 监看视图、待处理状态提醒、底部开发服务抽屉与下拉终端。
  - 双击可选中网址、域名或文件路径；按住 `Ctrl` 悬停预览目标，左键打开网页或跳转源码行号；终端程序接管鼠标时按住 `Shift` 选择文本。
- **SSH 与双栏 SFTP**：支持主机分组、跳板机、端口转发、加密凭据保存、双栏文件传输与远端文件外部编辑。
- **本地只读 MCP Server**：可通过 stdio 向外部 AI 提供本地会话与规则检索。

### 3. 系统与开发工具

- **硬件信息**：检测本机 CPU、显卡、内存、硬盘与外设信息，评估本地模型运行能力。
- **空间分析**：快速扫描 Windows 磁盘与 WSL 占用，识别目录归属与卸载残留，支持回收站安全删除与右键菜单。
- **环境管理**：集成 `nvm` / `fnm` / `uv` / `rustup` / JDK / Go 等版本管理，可视化编辑环境变量与 PATH（含备份还原）、清理开发缓存与更新全局包。
- **Win 优化、软件管理、驱动管理与垃圾清理**：常用 Windows 10/11 设置优化、软件批量卸载与残留扫描、官方渠道驱动巡检备份、开发构建产物与缓存清理。
- **网络诊断与测速**：检测常用站点与 AI 接口连通性与分段延迟、直连与代理带宽对比、查看端口占用、Hosts 与系统代理。
- **安全写入与占用解锁**：写入配置前自动校验语法并生成快照备份；遇到文件被占用时可定位占用进程并解除重试。

---

## 分发方式与数据目录

- **便携版 (Portable ZIP)**：解压即用，全部配置、缓存与备份保存在程序同目录 `.\data\` 下。
- **安装版 (Windows Setup EXE)**：默认免管理员安装至 `%LOCALAPPDATA%\Programs\agent_deck`，用户数据保存在 `%APPDATA%\agent_deck`，支持内置检查更新、自动备份与覆盖升级。

---

## 开发与构建（Windows）

环境要求：Windows Go `1.27.3+`、MinGW-w64 UCRT (`gcc`/`g++`)、NSIS (`makensis.exe`，打包安装包用)。

```powershell
pnpm native:libs      # 同步原生运行库至 app/lib/
pnpm demo             # 演示模式启动（不触碰本机真实配置）
pnpm demo:dark        # 深色演示模式启动
pnpm dev              # 开发模式启动（数据隔离在 %APPDATA%\agent_deck_dev）
pnpm dev:real         # 开发模式挂载真实数据目录联调
pnpm test             # 运行单元测试与无头 UI 测试
pnpm vet              # 运行 go vet 静态检查
pnpm build            # 编译正式版 agent_deck.exe
pnpm pkg              # 打包便携 ZIP + Windows 安装包 + 校验清单至 dist/
pnpm pkg:small        # 极限压缩打包
pnpm pkg:verify       # 全量测试 + 打包
pnpm release          # 打包并发布更新源
pnpm release:next     # 版本号 +1 后打包发布
pnpm web:build        # 构建 website/ 静态站点
```

详细工程规范、分层约束与本地协议参考路径见 [AGENTS.md](AGENTS.md) 与 [CLAUDE.md](CLAUDE.md)。

---

## 命令行参数

```powershell
.\app\agent_deck.exe --version               # 查看当前版本号与构建信息
.\app\agent_deck.exe --portable              # 便携模式（数据保存在程序旁 .\data\）
.\app\agent_deck.exe --real-data             # 开发模式下挂载真实数据目录
.\app\agent_deck.exe --data-dir D:\tmp\ad    # 指定自定义数据目录
.\app\agent_deck.exe --demo                  # 演示模式
.\app\agent_deck.exe --demo --theme dark     # 深色演示模式
.\app\agent_deck.exe --module sessions       # 启动直达指定模块
.\app\agent_deck.exe --config D:\tmp\ad.toml # 指定配置文件路径
```
