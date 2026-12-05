# AgentDeck 中转站目录规范与社区收录指南 (`relay_directory_v1`)

`internal/relaydir` 采用与 `internal/disklens` 相同的三层只读合并架构，向新手快速引导（Quickstart）提供干净、去重、无第三方返佣追踪的主流中转站与官方接口目录：

1. **内置精选基线 (`builtin`)**：随应用二进制内嵌（`//go:embed relay_directory_builtin.json`），零网络即可离线使用。
2. **在线增量目录 (`online`)**：通过 `manifest.json` + `.json` / `.json.zst`（支持 `ETag` 304 与 `SHA256` 强校验）按需同步。
3. **用户本地自定义 (`user`)**：保存在 `<DataRoot>/relay_dir/user_relays.json`，最高优先级覆盖，永不丢失。

## 清单格式 (`manifest.json`)

```json
{
  "schema_version": 1,
  "version": "2026.12.04",
  "updated_at": "2026-12-04T04:00:00Z",
  "entry_count": 31,
  "bundle_url": "https://example.com/relay_directory_v1.json.zst",
  "sha256": "<hex>"
}
```

## 链接洁净与透明原则

- **自动剥离追踪参数**：所有 `homepage`、`get_key_url`、`endpoints`、`lines` 均经过 `relaydir.SanitizeURL`，强制剔除 `aff`、`ref`、`invite`、`invitecode`、`code`、`r`、`utm_*`、`from`、`source`、`via` 等第三方推广/返佣参数。
- **非 LLM 站点过滤**：自动排除住宅代理 IP、指纹浏览器、静态 CDN 与社交媒体等与 AI 编程无关的域名。
- **跨仓库品牌去重**：通过 `CanonicalBrandKey` 自动合并同一服务商的多个主域或镜像域（例如 `packyapi.ai` / `packyapi.com` / `cf.api.fan`），保留完整多线路列表供客户端测速。
- **赞助透明标注**：若社区收录赞助商站点，须显式标注 `"is_sponsor": true`（界面显示「赞助支持」徽标），与生态/实测中转站清晰区分。

## 本地运行开源聚合与去重工具

```bash
cd app
go run ./cmd/relay_sync -out ../dist/relay_directory -fetch-oss -probe
```

也可通过 `-extra community_pr.yaml` 合入社区 PR 候选并自动输出带 SHA256 校验的 `manifest.json`、`relay_directory_v1.json` 和 `relay_directory_v1.json.zst`。
