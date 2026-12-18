package lsp

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	InstallMethodGoInstall = "go_install"
	InstallMethodNpmPrefix = "npm_prefix"
	InstallMethodGitHubZip = "github_zip"
	InstallMethodManual    = "manual"
)

const (
	SourceInstalled  = "installed"
	SourceSystemPath = "system_path"
	SourceCustom     = "custom"
	SourceMissing    = "missing"
)

// ServerSpec defines an official or user-configured LSP language server.
type ServerSpec struct {
	ID              string
	DisplayName     string
	Summary         string
	LanguageIDs     []string
	Extensions      []string
	ExecutableNames []string
	ExecutableByExt map[string][]string
	Args            []string
	RootMarkers     []string
	InstallMethod   string
	InstallPackage  string
	GitHubRepo      string
	AssetKeywords   []string
	PrerequisiteBin string
	DocsURL         string
	IsCustom        bool
	CustomCommand   string
}

// CustomServerSpec is the decoupled configuration shape passed in by L3 workspace settings.
type CustomServerSpec struct {
	ID          string
	DisplayName string
	Command     string
	Args        []string
	Extensions  []string
	LanguageIDs []string
	Enabled     bool
}

// ServerStatus is a read-only UI snapshot describing one LSP extension's availability and runtime state.
type ServerStatus struct {
	Spec             ServerSpec
	Source           string
	ResolvedPath     string
	Running          bool
	RunningRoots     []string
	PrerequisiteOK   bool
	PrerequisiteHint string
	LastError        string
}

// BuiltinSpecs returns the official curated catalog of on-demand LSP language servers.
// None of these binaries are bundled in AgentDeck's installer; they are reused from PATH or downloaded on demand.
func BuiltinSpecs() []ServerSpec {
	return []ServerSpec{
		{
			ID:              "gopls",
			DisplayName:     "Go (gopls)",
			Summary:         "Official Go language server",
			LanguageIDs:     []string{"go"},
			Extensions:      []string{".go"},
			ExecutableNames: []string{"gopls"},
			RootMarkers:     []string{"go.work", "go.mod"},
			InstallMethod:   InstallMethodGoInstall,
			InstallPackage:  "golang.org/x/tools/gopls@latest",
			PrerequisiteBin: "go",
			DocsURL:         "https://pkg.go.dev/golang.org/x/tools/gopls",
		},
		{
			ID:              "vtsls",
			DisplayName:     "TypeScript / JavaScript (vtsls)",
			Summary:         "Official VS Code TypeScript/JS LSP wrapper",
			LanguageIDs:     []string{"typescript", "javascript", "typescriptreact", "javascriptreact"},
			Extensions:      []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"},
			ExecutableNames: []string{"vtsls"},
			Args:            []string{"--stdio"},
			RootMarkers:     []string{"tsconfig.json", "jsconfig.json", "package.json"},
			InstallMethod:   InstallMethodNpmPrefix,
			InstallPackage:  "@vtsls/language-server",
			PrerequisiteBin: "npm",
			DocsURL:         "https://github.com/yioneko/vtsls",
		},
		{
			ID:              "pyright",
			DisplayName:     "Python (pyright)",
			Summary:         "Fast static type checker and Python language server",
			LanguageIDs:     []string{"python"},
			Extensions:      []string{".py", ".pyi"},
			ExecutableNames: []string{"pyright-langserver"},
			Args:            []string{"--stdio"},
			RootMarkers:     []string{"pyrightconfig.json", "pyproject.toml", "setup.py", "requirements.txt"},
			InstallMethod:   InstallMethodNpmPrefix,
			InstallPackage:  "pyright",
			PrerequisiteBin: "npm",
			DocsURL:         "https://github.com/microsoft/pyright",
		},
		{
			ID:              "rust_analyzer",
			DisplayName:     "Rust (rust-analyzer)",
			Summary:         "Official Rust language server",
			LanguageIDs:     []string{"rust"},
			Extensions:      []string{".rs"},
			ExecutableNames: []string{"rust-analyzer"},
			RootMarkers:     []string{"Cargo.toml"},
			InstallMethod:   InstallMethodGitHubZip,
			GitHubRepo:      "rust-lang/rust-analyzer",
			AssetKeywords:   []string{"rust-analyzer"},
			DocsURL:         "https://rust-analyzer.github.io/",
		},
		{
			ID:              "clangd",
			DisplayName:     "C / C++ (clangd)",
			Summary:         "LLVM C/C++ language server",
			LanguageIDs:     []string{"c", "cpp"},
			Extensions:      []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx"},
			ExecutableNames: []string{"clangd"},
			Args:            []string{"--background-index"},
			RootMarkers:     []string{"compile_commands.json", "CMakeLists.txt", ".clangd"},
			InstallMethod:   InstallMethodGitHubZip,
			GitHubRepo:      "clangd/clangd",
			AssetKeywords:   []string{"clangd"},
			DocsURL:         "https://clangd.llvm.org/",
		},
		{
			ID:              "yaml_ls",
			DisplayName:     "YAML (yaml-language-server)",
			Summary:         "Red Hat YAML schema and diagnostics server",
			LanguageIDs:     []string{"yaml"},
			Extensions:      []string{".yaml", ".yml"},
			ExecutableNames: []string{"yaml-language-server"},
			Args:            []string{"--stdio"},
			RootMarkers:     []string{".git"},
			InstallMethod:   InstallMethodNpmPrefix,
			InstallPackage:  "yaml-language-server",
			PrerequisiteBin: "npm",
			DocsURL:         "https://github.com/redhat-developer/yaml-language-server",
		},
		{
			ID:              "web_ls",
			DisplayName:     "HTML / CSS / JSON (vscode-langservers)",
			Summary:         "VS Code extracted HTML, CSS/SCSS/Less and JSON language servers",
			LanguageIDs:     []string{"html", "css", "scss", "less", "json", "jsonc"},
			Extensions:      []string{".html", ".htm", ".css", ".scss", ".less", ".json", ".jsonc"},
			ExecutableNames: []string{"vscode-html-language-server", "vscode-css-language-server", "vscode-json-language-server"},
			ExecutableByExt: map[string][]string{
				".html":  {"vscode-html-language-server"},
				".htm":   {"vscode-html-language-server"},
				".css":   {"vscode-css-language-server"},
				".scss":  {"vscode-css-language-server"},
				".less":  {"vscode-css-language-server"},
				".json":  {"vscode-json-language-server"},
				".jsonc": {"vscode-json-language-server"},
			},
			Args:            []string{"--stdio"},
			RootMarkers:     []string{"package.json", ".git"},
			InstallMethod:   InstallMethodNpmPrefix,
			InstallPackage:  "vscode-langservers-extracted",
			PrerequisiteBin: "npm",
			DocsURL:         "https://github.com/hrsh7th/vscode-langservers-extracted",
		},
		{
			ID:              "lua_ls",
			DisplayName:     "Lua (lua-language-server)",
			Summary:         "Lua language server with sumneko annotations",
			LanguageIDs:     []string{"lua"},
			Extensions:      []string{".lua"},
			ExecutableNames: []string{"lua-language-server"},
			RootMarkers:     []string{".luarc.json", ".luarc.jsonc", ".git"},
			InstallMethod:   InstallMethodGitHubZip,
			GitHubRepo:      "LuaLS/lua-language-server",
			AssetKeywords:   []string{"lua-language-server"},
			DocsURL:         "https://luals.github.io/",
		},
	}
}

// AllSpecs merges built-in official specs with enabled custom user specs.
func AllSpecs(custom []CustomServerSpec) []ServerSpec {
	out := BuiltinSpecs()
	for _, cs := range custom {
		if !cs.Enabled || strings.TrimSpace(cs.ID) == "" || strings.TrimSpace(cs.Command) == "" {
			continue
		}
		exts := make([]string, 0, len(cs.Extensions))
		for _, e := range cs.Extensions {
			e = strings.ToLower(strings.TrimSpace(e))
			if e == "" {
				continue
			}
			if !strings.HasPrefix(e, ".") {
				e = "." + e
			}
			exts = append(exts, e)
		}
		name := strings.TrimSpace(cs.DisplayName)
		if name == "" {
			name = cs.ID
		}
		out = append(out, ServerSpec{
			ID:              strings.TrimSpace(cs.ID),
			DisplayName:     name,
			Summary:         cs.Command,
			LanguageIDs:     append([]string(nil), cs.LanguageIDs...),
			Extensions:      exts,
			ExecutableNames: []string{strings.TrimSpace(cs.Command)},
			Args:            append([]string(nil), cs.Args...),
			RootMarkers:     []string{".git"},
			InstallMethod:   InstallMethodManual,
			IsCustom:        true,
			CustomCommand:   strings.TrimSpace(cs.Command),
		})
	}
	return out
}

// FindSpecByID looks up a server specification by ID.
func FindSpecByID(id string, custom []CustomServerSpec) (ServerSpec, bool) {
	id = strings.TrimSpace(id)
	for _, spec := range AllSpecs(custom) {
		if strings.EqualFold(spec.ID, id) {
			return spec, true
		}
	}
	return ServerSpec{}, false
}

// MatchServerForFile returns the best matching ServerSpec for a filename/path (custom specs win over built-ins).
func MatchServerForFile(filename string, custom []CustomServerSpec) (ServerSpec, bool) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	if ext == "" {
		return ServerSpec{}, false
	}
	specs := AllSpecs(custom)
	// Prefer custom specs first so user overrides work predictably.
	for _, spec := range specs {
		if !spec.IsCustom {
			continue
		}
		for _, e := range spec.Extensions {
			if e == ext {
				return spec, true
			}
		}
	}
	for _, spec := range specs {
		if spec.IsCustom {
			continue
		}
		for _, e := range spec.Extensions {
			if e == ext {
				return spec, true
			}
		}
	}
	return ServerSpec{}, false
}

// ResolveExecutable locates the server binary without spawning any subprocesses.
// Resolution order (per DEC.md): custom explicit command -> system PATH -> isolated <serversRootDir>/<id>/.
func ResolveExecutable(spec ServerSpec, serversRootDir, filename string) (resolvedPath string, source string) {
	if spec.IsCustom && spec.CustomCommand != "" {
		if filepath.IsAbs(spec.CustomCommand) || strings.ContainsAny(spec.CustomCommand, `/\`) {
			if isRegularFile(spec.CustomCommand) {
				return spec.CustomCommand, SourceCustom
			}
		}
		if p, err := exec.LookPath(spec.CustomCommand); err == nil && p != "" {
			return p, SourceCustom
		}
		return "", SourceMissing
	}

	candidates := ExecutableNamesForFile(spec, filename)
	for _, name := range candidates {
		for _, variant := range platformExecutableVariants(name) {
			if p, err := exec.LookPath(variant); err == nil && p != "" {
				return p, SourceSystemPath
			}
		}
	}
	if serversRootDir != "" && spec.ID != "" {
		baseDir := filepath.Join(serversRootDir, spec.ID)
		if p := findBinaryInDir(baseDir, candidates); p != "" {
			return p, SourceInstalled
		}
	}
	return "", SourceMissing
}

// DetectServerStatus probes local installation & prerequisite status purely via filesystem lookups (0 subprocesses).
func DetectServerStatus(spec ServerSpec, serversRootDir string) ServerStatus {
	resolved, src := ResolveExecutable(spec, serversRootDir, "")
	prereqOK := true
	prereqHint := ""
	if spec.PrerequisiteBin != "" {
		if p, err := exec.LookPath(spec.PrerequisiteBin); err != nil || p == "" {
			prereqOK = false
			prereqHint = spec.PrerequisiteBin
		}
	}
	return ServerStatus{
		Spec:             spec,
		Source:           src,
		ResolvedPath:     resolved,
		PrerequisiteOK:   prereqOK,
		PrerequisiteHint: prereqHint,
	}
}

// ExecutableNamesForFile returns the expected executable basenames for filename under spec.
func ExecutableNamesForFile(spec ServerSpec, filename string) []string {
	if filename != "" && len(spec.ExecutableByExt) > 0 {
		ext := strings.ToLower(filepath.Ext(filename))
		if names := spec.ExecutableByExt[ext]; len(names) > 0 {
			return names
		}
	}
	return spec.ExecutableNames
}

func platformExecutableVariants(name string) []string {
	if runtime.GOOS != "windows" {
		return []string{name}
	}
	low := strings.ToLower(name)
	if strings.HasSuffix(low, ".exe") || strings.HasSuffix(low, ".cmd") || strings.HasSuffix(low, ".bat") {
		return []string{name}
	}
	return []string{name + ".exe", name + ".cmd", name}
}

func findBinaryInDir(baseDir string, names []string) string {
	if st, err := os.Stat(baseDir); err != nil || !st.IsDir() {
		return ""
	}
	// Check standard isolated subdirectories first.
	subDirs := []string{
		filepath.Join(baseDir, "bin"),
		filepath.Join(baseDir, "node_modules", ".bin"),
		baseDir,
	}
	// Also inspect one nested archive root directory (e.g. clangd_19.1.0/bin/clangd.exe).
	if entries, err := os.ReadDir(baseDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() && ent.Name() != "bin" && ent.Name() != "node_modules" {
				sub := filepath.Join(baseDir, ent.Name())
				subDirs = append(subDirs, filepath.Join(sub, "bin"), sub)
			}
		}
	}
	for _, dir := range subDirs {
		for _, name := range names {
			for _, variant := range platformExecutableVariants(name) {
				candidate := filepath.Join(dir, variant)
				if isRegularFile(candidate) {
					return candidate
				}
			}
		}
	}
	return ""
}

func isRegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// ValidateServerID ensures a server ID is strictly safe as a single directory component.
func ValidateServerID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return id != "." && id != ".."
}
