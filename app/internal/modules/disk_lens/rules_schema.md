# AgentDeck 空间分析规则包规范（v2，兼容 v1）

本规范定义 AgentDeck「空间分析 (`internal/disklens`)」软件归属与清理建议规则库的数据格式，既用于内置基线 `rules_builtin.json`，也用于后期在线下发服务及用户自定义标注导出。

## 1. 在线分发建议（零运维静态托管 -> 可无缝演进 API）

在线服务只需暴露两个静态或动态 JSON 端点（支持 CDN / GitHub Releases / Cloudflare R2 / 自建 HTTP 服务）：

1. **清单端点 `manifest.json`**（客户端配此 URL，自动携带 `If-None-Match` ETag 增量检查）：
```json
{
  "schema_version": 2,
  "version": "2026.12.04.1",
  "min_app_version": "1.0.0",
  "rules_url": "https://cdn.example.com/agentdeck/disk_rules_v2.json.zst",
  "sha256": "<64-char lowercase sha256 of rules_url body>",
  "entry_count": 1500,
  "updated_at": "2026-12-04T02:00:00Z",
  "changelog": "新增常见国产软件与 AI 本地模型目录识别规则"
}
```
2. **规则包端点 `disk_rules_v2.json` 或 `disk_rules_v2.json.zst`**：
   - 客户端自动识别 Zstd 魔数（`28 B5 2F FD`）解压，亦可直接返回明文 JSON；
   - 5,000 条规则经 Zstd 压缩后仅约 150~300 KB，下载后强制比对 `sha256` 并原子写入本地 `<data_dir>/rules/disk_rules_online.json`。

## 2. 规则包结构 (`RuleBundle`)

```json
{
  "schema_version": 2,
  "version": "2026.12.04.1",
  "updated_at": "2026-12-04T02:00:00Z",
  "apps": {
    "wechat": {
      "name": { "zh-Hans": "微信", "en": "WeChat" },
      "vendor": "Tencent",
      "category": "social",
      "icon": "wechat",
      "detect_uninstall_keys": ["WeChat", "微信"],
      "detect_exes": ["WeChat.exe", "Weixin.exe"]
    }
  },
  "rules": [
    {
      "id": "wechat_files_win",
      "app_id": "wechat",
      "os": "windows",
      "paths": [
        "%USERPROFILE%\\Documents\\WeChat Files",
        "%APPDATA%\\Tencent\\WeChat"
      ],
      "role": "user_data",
      "safety": "caution",
      "check_leftover": true,
      "note": {
        "zh-Hans": "微信聊天记录、图片与接收文件，删除前请先备份或使用微信内置存储管理清理。",
        "en": "WeChat chat history, media and received files. Back up before deleting."
      }
    }
  ]
}
```

## 3. 字段约定

- `os`：`windows` | `wsl` | `any`
- `paths` 变量展开：
  - Windows：`%LOCALAPPDATA%`、`%APPDATA%`、`%PROGRAMDATA%`、`%USERPROFILE%`、`%PROGRAMFILES%`、`%PROGRAMFILES(X86)%`、`%WINDIR%`、`%TEMP%`、`*\...`（任意盘符根）
  - WSL：`~`（自动匹配 `/home/*` 与 `/root`）、绝对路径（如 `/var/lib/docker`）
- `literal`：v2 新增。设为 `true` 时，`paths` 按完整字面路径匹配，不展开 `*`、Windows 环境变量。用户自定义标记导出时必须设置此字段并使用 `schema_version: 2`，防止旧客户端把合法文件名误当作通配规则。WSL 路径区分大小写，并保留反斜杠及空格。
- `dir_names`：任意项目目录内出现的特征目录名（如 `node_modules`、`target`、`.venv`）
- `file_exts`：大文件特征扩展名（如 `.gguf`、`.safetensors`、`.vhdx`）
- `role`：`cache` | `logs` | `temp` | `build` | `models` | `user_data` | `program` | `system` | `backup` | `vhdx` | `other`
- `safety`：
  - `safe`（绿色）：缓存/临时/构建产物，可安全删除
  - `reauth`（青色）：清理后需重新登录或重新下载依赖/模型
  - `caution`（琥珀色）：重要用户数据/聊天记录/工程文件，须核实后删除
  - `system`（红色锁定）：操作系统核心目录，界面默认禁止直接删除
- `check_leftover`：设为 `true` 时，若本机卸载注册表、AppX 与常见安装路径均未检出对应 `apps[app_id]`，自动标注为「疑似已卸载残留」。
