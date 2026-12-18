package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"agent_deck/internal/drivers/protocols/ir"
)

// A grant is stored only in the encrypted task, never parsed from model input.
// MCP metadata pins the approved route without discovering other servers on a timer.
type ScheduledTool struct {
	Name        string
	Kind        string
	Fingerprint string
	ServerID    string `json:",omitempty"`
	RemoteName  string `json:",omitempty"`
	Description string `json:",omitempty"`
	Schema      string `json:",omitempty"`
}

const maxScheduledTools = 64

func (q Request) scheduledTool(name string) (ScheduledTool, bool) {
	for _, g := range q.ScheduledTools {
		if g.Name == name {
			return g, true
		}
	}
	return ScheduledTool{}, false
}

func scheduledCustomTool(c CustomToolSpec) ScheduledTool {
	c = c.Normalized()
	data, _ := json.Marshal(c)
	return ScheduledTool{Name: c.Name, Kind: c.Kind, Fingerprint: digest(data)}
}

func (rt *Runtime) ScheduleToolOptions(ctx context.Context, q Request) []ScheduledTool {
	if rt == nil || q.PlanMode || q.PermissionMode.Effective() != PermAuto {
		return nil
	}
	tc := newToolContext(rt, "", q, Source{}, false, nil)
	var out []ScheduledTool
	for _, name := range []string{"run_command", "job_start", "job_kill", "delegate_cli"} {
		if !tc.isBuiltinEnabled(name) || name == "delegate_cli" && (!q.AllowCLIDelegate || len(rt.cliSources()) == 0) {
			continue
		}
		out = append(out, ScheduledTool{Name: name, Kind: "builtin"})
	}
	for _, name := range tc.customOrder {
		out = append(out, scheduledCustomTool(tc.customTools[name]))
	}
	if q.DisableMCPBridge || rt.mcp == nil {
		return out
	}
	tools, _ := rt.mcp.DiscoverTools(ctx)
	for _, t := range tools {
		if _, custom := tc.customTools[t.FullName]; custom || isBuiltinToolName(t.FullName) {
			continue
		}
		schema, err := json.Marshal(normalizeMCPInputSchema(t.InputSchema))
		if err != nil || len(schema) > 64<<10 {
			continue
		}
		route, ok := rt.mcp.lookupRoute(t.FullName)
		if !ok || route.ToolName != t.ToolName || route.ServerID != t.ServerID {
			continue
		}
		rt.mcp.mu.Lock()
		entry := rt.mcp.entries[t.ServerID]
		rt.mcp.mu.Unlock()
		if entry.Fingerprint == "" {
			continue
		}
		out = append(out, ScheduledTool{Name: t.FullName, Kind: "mcp", ServerID: t.ServerID, RemoteName: t.ToolName, Description: capUTF8Bytes(t.Description, 1024), Schema: string(schema), Fingerprint: entry.Fingerprint})
	}
	return out
}

func (b *MCPBridge) scheduleRouteMatches(g ScheduledTool, client mcpTransportClient) bool {
	if b == nil || g.Kind != "mcp" || g.Fingerprint == "" || g.RemoteName == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.entries[g.ServerID].Fingerprint == g.Fingerprint && (client == nil || b.clients[g.ServerID] == client)
}

func (tc *toolContext) scheduledMCPDefs() []ir.ToolDef {
	var defs []ir.ToolDef
	for _, g := range tc.req.ScheduledTools {
		if !tc.rt.mcp.scheduleRouteMatches(g, nil) {
			continue
		}
		var schema map[string]any
		if json.Unmarshal([]byte(g.Schema), &schema) != nil {
			continue
		}
		defs = append(defs, ir.ToolDef{Name: g.Name, Kind: "function", Description: g.Description, InputSchema: schema})
	}
	return defs
}

func requiresScheduleGrant(name string) bool {
	return !isBuiltinToolName(name) || toolRisk(name) == RiskExec
}

func (tc *toolContext) scheduleAllows(name string) bool {
	if !tc.scheduledMode {
		return true
	}
	if isScheduledBlockedTool(name) {
		return false
	}
	if !requiresScheduleGrant(name) {
		return true
	}
	if tc.req.PermissionMode.Effective() != PermAuto || tc.isPlanActive() {
		return false
	}
	g, ok := tc.req.scheduledTool(name)
	if !ok {
		return false
	}
	if isBuiltinToolName(name) {
		return g.Kind == "builtin" && tc.isBuiltinEnabled(name) && (name != "delegate_cli" || tc.req.AllowCLIDelegate)
	}
	if c, exists := tc.customTools[name]; exists {
		return g == scheduledCustomTool(c)
	}
	return !tc.req.DisableMCPBridge && tc.mcpToolNames[name] && tc.rt != nil && tc.rt.mcp.scheduleRouteMatches(g, nil)
}

func validateScheduleGrants(q Request) error {
	if len(q.ScheduledTools) > maxScheduledTools {
		return ErrLimit
	}
	seen := map[string]bool{}
	for _, g := range q.ScheduledTools {
		if g.Name == "" || len(g.Name) > 256 || strings.TrimSpace(g.Name) != g.Name || seen[g.Name] || isScheduledBlockedTool(g.Name) || !requiresScheduleGrant(g.Name) {
			return ErrScope
		}
		seen[g.Name] = true
		switch g.Kind {
		case "builtin":
			if !isBuiltinToolName(g.Name) || toolRisk(g.Name) != RiskExec {
				return ErrScope
			}
		case "command", "http":
			if !slices.ContainsFunc(q.CustomTools, func(c CustomToolSpec) bool { return c.Enabled && scheduledCustomTool(c) == g }) {
				return ErrScope
			}
		case "mcp":
			if q.DisableMCPBridge || isBuiltinToolName(g.Name) || !isValidMCPToolName(g.Name) || g.ServerID == "" || g.RemoteName == "" || g.Fingerprint == "" || len(g.Schema) > 64<<10 || !json.Valid([]byte(g.Schema)) {
				return ErrScope
			}
		default:
			return ErrScope
		}
	}
	return nil
}
