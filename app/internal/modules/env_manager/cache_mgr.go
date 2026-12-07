package envmgr

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/winfs"
)

// EcoCacheEntry 描述单个开发生态的全局缓存路径、占用体积与原生安全清理命令
type EcoCacheEntry struct {
	ID             string `json:"id"` // npm | pnpm | yarn | go_build | go_mod | uv | pip | cargo | composer | nuget | bun | gradle | docker | huggingface | ollama | conda | maven | playwright
	Name           string `json:"name"`
	Ecosystem      string `json:"ecosystem"` // node | go | python | rust | php | dotnet | java | ai | container
	Path           string `json:"path"`
	Exists         bool   `json:"exists"`
	SizeBytes      int64  `json:"sizeBytes"`
	FileCount      int    `json:"fileCount"`
	Truncated      bool   `json:"truncated,omitempty"`
	CleanCmd       string `json:"cleanCmd"`
	Caution        bool   `json:"caution,omitempty"` // 如 go modcache / ollama / huggingface 清理后需重新下载依赖或模型
	CanDirectClean bool   `json:"canDirectClean"`
	Hint           string `json:"hint,omitempty"`
}

// EcoCacheReport 汇总目标环境中各生态缓存体积扫描报告
type EcoCacheReport struct {
	Env        envscan.Environment `json:"env"`
	Entries    []EcoCacheEntry     `json:"entries"`
	TotalBytes int64               `json:"totalBytes"`
	ElapsedMs  int64               `json:"elapsedMs"`
	ScannedAt  time.Time           `json:"scannedAt"`
}

// CacheCleanResult 描述清理单个生态缓存后的空间释放反馈
type CacheCleanResult struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	BeforeBytes int64  `json:"beforeBytes"`
	AfterBytes  int64  `json:"afterBytes"`
	FreedBytes  int64  `json:"freedBytes"`
	Command     string `json:"command"`
	Output      string `json:"output,omitempty"`
}

// BatchCacheCleanResult 汇总一键批量清理全部安全缓存的结果
type BatchCacheCleanResult struct {
	Cleaned         []CacheCleanResult `json:"cleaned"`
	Failed          map[string]string  `json:"failed,omitempty"`
	TotalFreedBytes int64              `json:"totalFreedBytes"`
	SkippedCount    int                `json:"skippedCount"`
}

// FormatByteSize 将字节数格式化为易读的 KB / MB / GB 字符串
func FormatByteSize(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b >= gb:
		return fmt.Sprintf("%.2f GB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// ScanEcoCaches 按需并发探测各开发生态真实缓存目录并计算占用空间（冷启动绝不自动扫盘）
func ScanEcoCaches(ctx context.Context, env envscan.Environment) EcoCacheReport {
	start := time.Now()
	if env.Kind == envscan.KindWSL {
		return scanWSLEcoCaches(ctx, env, start)
	}

	home := env.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	localApp := env.LocalAppDataDir
	if localApp == "" {
		localApp = os.Getenv("LOCALAPPDATA")
	}

	// Pre-read deterministic Go & npm cache directories directly from config files without spawning CLIs.
	goCacheFast, goModCacheFast := readGoCacheDirsFast(env)
	npmCacheFast := readNpmCacheDirFast(env)

	type probeSpec struct {
		id, name, eco, cleanCmd, hint string
		caution                       bool
		noDirectClean                 bool
		resolveDir                    func(context.Context) string
	}

	specs := []probeSpec{
		{
			id: "npm", name: "npm Cache", eco: "node",
			cleanCmd: "npm cache clean --force",
			hint:     "npm package download cache",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("npm"); err != nil {
					return ""
				}
				if npmCacheFast != "" && dirExistsCross(npmCacheFast) {
					return npmCacheFast
				}
				if out, err := runCmdHiddenCross(c, 3*time.Second, "npm", "config", "get", "cache"); err == nil {
					if d := strings.TrimSpace(firstLineCross(out)); d != "" && d != "undefined" {
						return d
					}
				}
				if npmCacheFast != "" {
					return npmCacheFast
				}
				if localApp != "" {
					return filepath.Join(localApp, "npm-cache")
				}
				return ""
			},
		},
		{
			id: "pnpm", name: "pnpm Store", eco: "node",
			cleanCmd: "pnpm store prune",
			hint:     "Prunes unreferenced packages from pnpm global content-addressable store",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("pnpm"); err != nil {
					return ""
				}
				if out, err := runCmdHiddenCross(c, 3*time.Second, "pnpm", "store", "path"); err == nil {
					return strings.TrimSpace(firstLineCross(out))
				}
				return ""
			},
		},
		{
			id: "yarn", name: "Yarn Cache", eco: "node",
			cleanCmd: "yarn cache clean",
			hint:     "Yarn package download cache",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("yarn"); err != nil {
					return ""
				}
				if out, err := runCmdHiddenCross(c, 3*time.Second, "yarn", "cache", "dir"); err == nil {
					return strings.TrimSpace(firstLineCross(out))
				}
				return ""
			},
		},
		{
			id: "bun", name: "Bun Package Cache", eco: "node",
			cleanCmd: "bun pm cache rm",
			hint:     "Bun global install cache",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("bun"); err != nil {
					return ""
				}
				if home != "" {
					return filepath.Join(home, ".bun", "install", "cache")
				}
				return ""
			},
		},
		{
			id: "go_build", name: "Go Build Cache", eco: "go",
			cleanCmd: "go clean -cache",
			hint:     "Incremental Go compilation artifacts (safe to clean anytime)",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("go"); err != nil {
					return ""
				}
				if goCacheFast != "" && dirExistsCross(goCacheFast) {
					return goCacheFast
				}
				if out, err := runCmdHiddenCross(c, 2500*time.Millisecond, "go", "env", "GOCACHE"); err == nil {
					return strings.TrimSpace(firstLineCross(out))
				}
				return goCacheFast
			},
		},
		{
			id: "go_mod", name: "Go Module Cache", eco: "go",
			cleanCmd: "go clean -modcache",
			caution:  true,
			hint:     "Downloaded Go modules (cleaning requires re-downloading dependencies on next build)",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("go"); err != nil {
					return ""
				}
				if goModCacheFast != "" && dirExistsCross(goModCacheFast) {
					return goModCacheFast
				}
				if out, err := runCmdHiddenCross(c, 2500*time.Millisecond, "go", "env", "GOMODCACHE"); err == nil {
					return strings.TrimSpace(firstLineCross(out))
				}
				return goModCacheFast
			},
		},
		{
			id: "uv", name: "uv Cache", eco: "python",
			cleanCmd: "uv cache clean",
			hint:     "Astral uv wheel & archive cache",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("uv"); err != nil {
					return ""
				}
				if d := strings.TrimSpace(os.Getenv("UV_CACHE_DIR")); d != "" && dirExistsCross(d) {
					return d
				}
				if localApp != "" {
					if cand := filepath.Join(localApp, "uv", "cache"); dirExistsCross(cand) {
						return cand
					}
				}
				if out, err := runCmdHiddenCross(c, 2500*time.Millisecond, "uv", "cache", "dir"); err == nil {
					return strings.TrimSpace(firstLineCross(out))
				}
				return ""
			},
		},
		{
			id: "pip", name: "Python pip Cache", eco: "python",
			cleanCmd: "pip cache purge",
			hint:     "Python pip wheel & HTTP download cache",
			resolveDir: func(c context.Context) string {
				if d := strings.TrimSpace(os.Getenv("PIP_CACHE_DIR")); d != "" && dirExistsCross(d) {
					return d
				}
				if localApp != "" {
					if cand := filepath.Join(localApp, "pip", "cache"); dirExistsCross(cand) {
						return cand
					}
				}
				if _, err := exec.LookPath("pip"); err == nil {
					if out, err := runCmdHiddenCross(c, 2500*time.Millisecond, "pip", "cache", "dir"); err == nil {
						return strings.TrimSpace(firstLineCross(out))
					}
				}
				return ""
			},
		},
		{
			id: "cargo", name: "Cargo Registry Cache", eco: "rust",
			cleanCmd: "clean ~/.cargo/registry/{cache,src}",
			hint:     "Downloaded crate tarballs and unpacked sources (preserves ~/.cargo/bin and config.toml)",
			resolveDir: func(_ context.Context) string {
				cargoHome := strings.TrimSpace(os.Getenv("CARGO_HOME"))
				if cargoHome == "" && home != "" {
					cargoHome = filepath.Join(home, ".cargo")
				}
				if cargoHome == "" {
					return ""
				}
				regDir := filepath.Join(cargoHome, "registry")
				if dirExistsCross(regDir) {
					return regDir
				}
				return ""
			},
		},
		{
			id: "composer", name: "Composer Cache", eco: "php",
			cleanCmd: "composer clear-cache",
			hint:     "PHP Composer archive & repo cache",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("composer"); err != nil {
					return ""
				}
				if out, err := runCmdHiddenCross(c, 3*time.Second, "composer", "config", "cache-dir"); err == nil {
					if d := strings.TrimSpace(firstLineCross(out)); d != "" {
						return d
					}
				}
				if localApp != "" {
					cand := filepath.Join(localApp, "Composer")
					if dirExistsCross(cand) {
						return cand
					}
				}
				return ""
			},
		},
		{
			id: "nuget", name: ".NET NuGet HTTP Cache", eco: "dotnet",
			cleanCmd: "dotnet nuget locals http-cache --clear",
			hint:     "NuGet HTTP download cache (preserves installed global packages)",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("dotnet"); err != nil {
					return ""
				}
				if out, err := runCmdHiddenCross(c, 3*time.Second, "dotnet", "nuget", "locals", "http-cache", "--list"); err == nil {
					if _, after, ok := strings.Cut(firstLineCross(out), "http-cache:"); ok {
						return strings.TrimSpace(after)
					}
				}
				if localApp != "" {
					cand := filepath.Join(localApp, "NuGet", "v3-cache")
					if dirExistsCross(cand) {
						return cand
					}
				}
				return ""
			},
		},
		{
			id: "gradle", name: "Gradle Cache", eco: "java",
			cleanCmd: "clean ~/.gradle/caches",
			caution:  true,
			hint:     "Gradle downloaded dependencies & build cache",
			resolveDir: func(_ context.Context) string {
				if home == "" {
					return ""
				}
				cand := filepath.Join(home, ".gradle", "caches")
				if dirExistsCross(cand) {
					return cand
				}
				return ""
			},
		},
		{
			id: "docker", name: "Docker BuildKit & Images", eco: "container",
			cleanCmd:      "docker builder prune -f",
			caution:       true,
			noDirectClean: true,
			hint:          "Docker BuildKit cache and virtual disk data (inspect via docker system df; prune build cache in terminal)",
			resolveDir: func(_ context.Context) string {
				if localApp != "" {
					cand := filepath.Join(localApp, "Docker", "wsl")
					if dirExistsCross(cand) {
						return cand
					}
				}
				if _, err := exec.LookPath("docker"); err == nil && home != "" {
					cand := filepath.Join(home, ".docker", "buildx")
					if dirExistsCross(cand) {
						return cand
					}
				}
				return ""
			},
		},
		{
			id: "huggingface", name: "Hugging Face Cache", eco: "ai",
			cleanCmd: "clean ~/.cache/huggingface",
			caution:  true,
			hint:     "Downloaded Hugging Face models & datasets (cleaning requires re-downloading model weights)",
			resolveDir: func(_ context.Context) string {
				if hf := strings.TrimSpace(os.Getenv("HF_HOME")); hf != "" && dirExistsCross(hf) {
					return hf
				}
				if home == "" {
					return ""
				}
				cand := filepath.Join(home, ".cache", "huggingface")
				if dirExistsCross(cand) {
					return cand
				}
				return ""
			},
		},
		{
			id: "ollama", name: "Ollama Models", eco: "ai",
			cleanCmd:      "ollama list",
			caution:       true,
			noDirectClean: true,
			hint:          "Local Ollama LLM weights (marked Caution to prevent accidental loss; remove individual models via ollama rm)",
			resolveDir: func(_ context.Context) string {
				if om := strings.TrimSpace(os.Getenv("OLLAMA_MODELS")); om != "" && dirExistsCross(om) {
					return om
				}
				if home == "" {
					return ""
				}
				cand := filepath.Join(home, ".ollama", "models")
				if dirExistsCross(cand) {
					return cand
				}
				return ""
			},
		},
		{
			id: "conda", name: "Conda Package Cache", eco: "python",
			cleanCmd: "conda clean --all -y",
			hint:     "Conda package tarballs & index cache (safe to clean; preserves virtual environments)",
			resolveDir: func(c context.Context) string {
				if _, err := exec.LookPath("conda"); err == nil {
					if out, err := runCmdHiddenCross(c, 3*time.Second, "conda", "info", "--base"); err == nil {
						if base := strings.TrimSpace(firstLineCross(out)); base != "" {
							pkgs := filepath.Join(base, "pkgs")
							if dirExistsCross(pkgs) {
								return pkgs
							}
						}
					}
				}
				if home != "" {
					for _, rel := range [][]string{
						{".conda", "pkgs"},
						{"miniconda3", "pkgs"},
						{"anaconda3", "pkgs"},
						{"miniforge3", "pkgs"},
					} {
						cand := filepath.Join(append([]string{home}, rel...)...)
						if dirExistsCross(cand) {
							return cand
						}
					}
				}
				return ""
			},
		},
		{
			id: "maven", name: "Maven Repository Cache", eco: "java",
			cleanCmd: "clean ~/.m2/repository",
			caution:  true,
			hint:     "Downloaded Maven JAR repository (cleaning requires re-downloading dependencies on next build)",
			resolveDir: func(_ context.Context) string {
				if home == "" {
					return ""
				}
				cand := filepath.Join(home, ".m2", "repository")
				if dirExistsCross(cand) {
					return cand
				}
				return ""
			},
		},
		{
			id: "playwright", name: "Playwright Browsers", eco: "node",
			cleanCmd: "clean ms-playwright cache",
			hint:     "Downloaded Playwright headless browser binaries (re-installable via npx playwright install)",
			resolveDir: func(_ context.Context) string {
				if pw := strings.TrimSpace(os.Getenv("PLAYWRIGHT_BROWSERS_PATH")); pw != "" && pw != "0" && dirExistsCross(pw) {
					return pw
				}
				if localApp != "" {
					cand := filepath.Join(localApp, "ms-playwright")
					if dirExistsCross(cand) {
						return cand
					}
				}
				if home != "" {
					cand := filepath.Join(home, ".cache", "ms-playwright")
					if dirExistsCross(cand) {
						return cand
					}
				}
				return ""
			},
		},
	}

	entries := make([]EcoCacheEntry, len(specs))
	present := make([]bool, len(specs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)

	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, s probeSpec) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			dir := strings.TrimSpace(s.resolveDir(ctx))
			if dir == "" {
				return
			}
			dir = filepath.Clean(dir)
			exists := dirExistsCross(dir)
			var sizeBytes int64
			var fileCnt int
			var truncated bool
			if exists {
				if s.id == "cargo" {
					// Cargo 仅统计安全可清理的 cache 与 src 子目录，不计入 index
					for _, sub := range []string{"cache", "src"} {
						sb, fc, tr := measureDirSizeBounded(ctx, filepath.Join(dir, sub), 4*time.Second, 150000)
						sizeBytes += sb
						fileCnt += fc
						if tr {
							truncated = true
						}
					}
				} else {
					sizeBytes, fileCnt, truncated = measureDirSizeBounded(ctx, dir, 4*time.Second, 150000)
				}
			}
			present[idx] = true
			canDirect := exists && !s.noDirectClean
			if s.id == "conda" && canDirect {
				if _, err := exec.LookPath("conda"); err != nil {
					canDirect = false
				}
			}
			entries[idx] = EcoCacheEntry{
				ID:             s.id,
				Name:           s.name,
				Ecosystem:      s.eco,
				Path:           dir,
				Exists:         exists,
				SizeBytes:      sizeBytes,
				FileCount:      fileCnt,
				Truncated:      truncated,
				CleanCmd:       s.cleanCmd,
				Caution:        s.caution,
				CanDirectClean: canDirect,
				Hint:           s.hint,
			}
		}(i, sp)
	}
	wg.Wait()

	var out []EcoCacheEntry
	var total int64
	for i, ok := range present {
		if !ok {
			continue
		}
		out = append(out, entries[i])
		total += entries[i].SizeBytes
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SizeBytes != out[j].SizeBytes {
			return out[i].SizeBytes > out[j].SizeBytes
		}
		return out[i].Name < out[j].Name
	})

	return EcoCacheReport{
		Env:        env,
		Entries:    out,
		TotalBytes: total,
		ElapsedMs:  time.Since(start).Milliseconds(),
		ScannedAt:  time.Now(),
	}
}

// CleanEcoCache 优先调用对应生态原生清理命令安全清理缓存，并返回清理前后空间变化
func CleanEcoCache(ctx context.Context, env envscan.Environment, entry EcoCacheEntry) (CacheCleanResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CacheCleanResult{}, err
	}
	if env.Kind == envscan.KindWSL {
		return cleanWSLEcoCache(ctx, env, entry)
	}
	before := entry.SizeBytes
	var out string
	var err error

	switch entry.ID {
	case "npm":
		out, err = runCmdHiddenCross(ctx, 60*time.Second, "npm", "cache", "clean", "--force")
	case "pnpm":
		out, err = runCmdHiddenCross(ctx, 60*time.Second, "pnpm", "store", "prune")
	case "yarn":
		out, err = runCmdHiddenCross(ctx, 60*time.Second, "yarn", "cache", "clean")
	case "bun":
		out, err = runCmdHiddenCross(ctx, 45*time.Second, "bun", "pm", "cache", "rm")
	case "go_build":
		out, err = runCmdHiddenCross(ctx, 60*time.Second, "go", "clean", "-cache")
	case "go_mod":
		out, err = runCmdHiddenCross(ctx, 90*time.Second, "go", "clean", "-modcache")
	case "uv":
		out, err = runCmdHiddenCross(ctx, 60*time.Second, "uv", "cache", "clean")
	case "pip":
		out, err = runCmdHiddenCross(ctx, 60*time.Second, "pip", "cache", "purge")
	case "composer":
		out, err = runCmdHiddenCross(ctx, 45*time.Second, "composer", "clear-cache")
	case "nuget":
		out, err = runCmdHiddenCross(ctx, 45*time.Second, "dotnet", "nuget", "locals", "http-cache", "--clear")
	case "cargo":
		// 严格限定仅清理 ~/.cargo/registry/cache 与 ~/.cargo/registry/src，绝不触碰 bin 或配置
		if err = safeCleanCargoRegistrySubdirs(ctx, entry.Path); err == nil {
			out = "cleaned cargo registry/cache and registry/src"
		}
	case "gradle":
		if err = safeCleanGradleCaches(ctx, entry.Path); err == nil {
			out = "cleaned gradle caches"
		}
	case "conda":
		out, err = runCmdHiddenCross(ctx, 90*time.Second, "conda", "clean", "--all", "-y")
	case "maven":
		if err = safeCleanMavenRepository(ctx, entry.Path); err == nil {
			out = "cleaned maven repository cache"
		}
	case "playwright":
		if err = safeCleanPlaywrightCache(ctx, entry.Path); err == nil {
			out = "cleaned playwright browser cache"
		}
	case "huggingface":
		if err = safeCleanHuggingFaceCache(ctx, entry.Path); err == nil {
			out = "cleaned huggingface cache"
		}
	case "docker", "ollama":
		return CacheCleanResult{}, i18n.NewError("t_err_envmgr_cache_manual_only", "{name} requires manual terminal cleanup to protect images/models: {cmd}", i18n.Args{"name": entry.Name, "cmd": entry.CleanCmd}, nil)
	default:
		return CacheCleanResult{}, i18n.NewError("t_err_envmgr_cache_unsupported", "Unsupported cache target: {id}", i18n.Args{"id": entry.ID}, nil)
	}
	if err != nil {
		return CacheCleanResult{}, i18n.NewError("t_err_envmgr_cache_clean_failed", "Failed to clean {name} ({output})", i18n.Args{"name": entry.Name, "output": strings.TrimSpace(out)}, err)
	}

	var after int64
	if entry.ID == "cargo" {
		for _, sub := range []string{"cache", "src"} {
			sb, _, _ := measureDirSizeBounded(ctx, filepath.Join(entry.Path, sub), 3*time.Second, 150000)
			after += sb
		}
	} else if dirExistsCross(entry.Path) {
		after, _, _ = measureDirSizeBounded(ctx, entry.Path, 3*time.Second, 150000)
	}
	freed := before - after
	if freed < 0 {
		freed = 0
	}
	return CacheCleanResult{
		ID:          entry.ID,
		Name:        entry.Name,
		BeforeBytes: before,
		AfterBytes:  after,
		FreedBytes:  freed,
		Command:     entry.CleanCmd,
		Output:      strings.TrimSpace(out),
	}, nil
}

func safeCleanCargoRegistrySubdirs(ctx context.Context, regDir string) error {
	clean := filepath.Clean(strings.TrimSpace(regDir))
	low := strings.ToLower(filepath.ToSlash(clean))
	if !strings.HasSuffix(low, "/.cargo/registry") && !strings.HasSuffix(low, "/cargo/registry") {
		return fmt.Errorf("refusing to clean unexpected cargo registry path: %s", clean)
	}
	for _, sub := range []string{"cache", "src"} {
		target := filepath.Join(clean, sub)
		if dirExistsCross(target) {
			if err := removeCacheTree(ctx, target); err != nil {
				return err
			}
		}
	}
	return nil
}

func safeCleanGradleCaches(ctx context.Context, gradleCachesDir string) error {
	clean := filepath.Clean(strings.TrimSpace(gradleCachesDir))
	low := strings.ToLower(filepath.ToSlash(clean))
	if !strings.HasSuffix(low, "/.gradle/caches") {
		return fmt.Errorf("refusing to clean unexpected gradle cache path: %s", clean)
	}
	return removeCacheTree(ctx, clean)
}

func safeCleanMavenRepository(ctx context.Context, mavenRepoDir string) error {
	clean := filepath.Clean(strings.TrimSpace(mavenRepoDir))
	low := strings.ToLower(filepath.ToSlash(clean))
	if !strings.HasSuffix(low, "/.m2/repository") {
		return fmt.Errorf("refusing to clean unexpected maven repository path: %s", clean)
	}
	return removeCacheTree(ctx, clean)
}

func safeCleanPlaywrightCache(ctx context.Context, pwDir string) error {
	clean := filepath.Clean(strings.TrimSpace(pwDir))
	low := strings.ToLower(filepath.ToSlash(clean))
	if !strings.HasSuffix(low, "/ms-playwright") && !strings.Contains(low, "ms-playwright") {
		return fmt.Errorf("refusing to clean unexpected playwright cache path: %s", clean)
	}
	if len(clean) <= 4 {
		return fmt.Errorf("refusing to clean root path: %s", clean)
	}
	return removeCacheTree(ctx, clean)
}

func safeCleanHuggingFaceCache(ctx context.Context, hfDir string) error {
	clean := filepath.Clean(strings.TrimSpace(hfDir))
	low := strings.ToLower(filepath.ToSlash(clean))
	if !strings.HasSuffix(low, "/huggingface") && !strings.Contains(low, "/huggingface/") {
		return fmt.Errorf("refusing to clean unexpected huggingface cache path: %s", clean)
	}
	if len(clean) <= 4 {
		return fmt.Errorf("refusing to clean root path: %s", clean)
	}
	return removeCacheTree(ctx, clean)
}

func removeCacheTree(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stats := winfs.DeleteTreeWithinRoot(ctx, filepath.Dir(path), path, 0, false, nil)
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(stats.Errors) > 0 {
		return fmt.Errorf("clean cache: %s", strings.Join(stats.Errors, "; "))
	}
	if stats.SkippedLocked > 0 || stats.SkippedReparse > 0 {
		return fmt.Errorf("cache cleanup incomplete: locked=%d linked=%d", stats.SkippedLocked, stats.SkippedReparse)
	}
	return nil
}

// FilterSafeCleanableCaches 筛选全部可安全一键清理的缓存项（必须满足 Exists && !Caution && CanDirectClean）
func FilterSafeCleanableCaches(entries []EcoCacheEntry) []EcoCacheEntry {
	out := make([]EcoCacheEntry, 0, len(entries))
	for _, e := range entries {
		if e.Exists && !e.Caution && e.CanDirectClean {
			out = append(out, e)
		}
	}
	return out
}

// CleanAllSafeCaches 批量清理目标环境中全部安全可直清缓存（严格跳过 Caution 及只读引导项）
func CleanAllSafeCaches(ctx context.Context, env envscan.Environment, entries []EcoCacheEntry) (BatchCacheCleanResult, error) {
	safe := FilterSafeCleanableCaches(entries)
	res := BatchCacheCleanResult{
		Cleaned:      make([]CacheCleanResult, 0, len(safe)),
		SkippedCount: len(entries) - len(safe),
	}
	for _, entry := range safe {
		if ctx != nil && ctx.Err() != nil {
			return res, ctx.Err()
		}
		cr, err := CleanEcoCache(ctx, env, entry)
		if err != nil {
			if res.Failed == nil {
				res.Failed = map[string]string{}
			}
			res.Failed[entry.ID] = err.Error()
			continue
		}
		res.Cleaned = append(res.Cleaned, cr)
		res.TotalFreedBytes += cr.FreedBytes
	}
	return res, nil
}

// measureDirSizeBounded performs a bounded concurrent os.ReadDir walk with strict deadline and file-count caps.
func measureDirSizeBounded(ctx context.Context, root string, maxDur time.Duration, maxFiles int) (total int64, count int, truncated bool) {
	if !dirExistsCross(root) {
		return 0, 0, false
	}
	deadline := time.Now().Add(maxDur)
	var (
		totalBytes atomic.Int64
		fileCount  atomic.Int64
		stopFlag   atomic.Bool
		truncFlag  atomic.Bool
	)

	shouldStop := func() bool {
		if stopFlag.Load() {
			return true
		}
		if ctx != nil && ctx.Err() != nil {
			truncFlag.Store(true)
			stopFlag.Store(true)
			return true
		}
		if time.Now().After(deadline) {
			truncFlag.Store(true)
			stopFlag.Store(true)
			return true
		}
		return false
	}

	// Bounded concurrent work queue (4 workers) traversing subdirectories in parallel.
	const maxWorkers = 4
	var (
		mu       sync.Mutex
		cond     = sync.NewCond(&mu)
		queue    = []string{root}
		inFlight int
	)

	var wg sync.WaitGroup
	for w := 0; w < maxWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				for len(queue) == 0 && inFlight > 0 && !stopFlag.Load() {
					cond.Wait()
				}
				if stopFlag.Load() || (len(queue) == 0 && inFlight == 0) {
					mu.Unlock()
					return
				}
				// Pop from stack (LIFO keeps queue memory bounded on deep trees).
				n := len(queue) - 1
				dir := queue[n]
				queue = queue[:n]
				inFlight++
				mu.Unlock()

				if !shouldStop() {
					entries, err := os.ReadDir(dir)
					if err == nil {
						var subDirs []string
						var localBytes int64
						var localFiles int64
						for _, d := range entries {
							if d.IsDir() {
								subDirs = append(subDirs, filepath.Join(dir, d.Name()))
								continue
							}
							localFiles++
							if maxFiles > 0 && int(fileCount.Load()+localFiles) > maxFiles {
								truncFlag.Store(true)
								stopFlag.Store(true)
								break
							}
							if (localFiles&255) == 0 && shouldStop() {
								break
							}
							if info, ierr := d.Info(); ierr == nil {
								localBytes += info.Size()
							}
						}
						if localBytes > 0 {
							totalBytes.Add(localBytes)
						}
						if localFiles > 0 {
							newCount := fileCount.Add(localFiles)
							if maxFiles > 0 && int(newCount) > maxFiles {
								truncFlag.Store(true)
								stopFlag.Store(true)
							}
						}
						if len(subDirs) > 0 && !stopFlag.Load() {
							mu.Lock()
							queue = append(queue, subDirs...)
							if len(subDirs) == 1 {
								cond.Signal()
							} else {
								cond.Broadcast()
							}
							mu.Unlock()
						}
					}
				}

				mu.Lock()
				inFlight--
				if stopFlag.Load() || (len(queue) == 0 && inFlight == 0) {
					cond.Broadcast()
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return totalBytes.Load(), int(fileCount.Load()), truncFlag.Load()
}

func dirExistsCross(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// --- WSL 侧缓存统计与清理 ---

func scanWSLEcoCaches(ctx context.Context, env envscan.Environment, start time.Time) EcoCacheReport {
	if runtime.GOOS != "windows" {
		return EcoCacheReport{Env: env, ScannedAt: time.Now()}
	}
	script := `
export PATH="$HOME/.local/bin:$HOME/.cargo/bin:$HOME/.bun/bin:/usr/local/go/bin:$PATH"
if [ -d "$HOME/.nvm/versions/node" ]; then last=$(ls -1 "$HOME/.nvm/versions/node" 2>/dev/null | sort -V | tail -n 1); [ -n "$last" ] && export PATH="$HOME/.nvm/versions/node/$last/bin:$PATH"; fi
ids=(); dirs=()
add_cache() { id="$1"; dir="$2"; if [ -n "$dir" ] && [ -d "$dir" ]; then ids+=("$id"); dirs+=("$dir"); fi; }
npm_cache="${NPM_CONFIG_CACHE:-}"
if [ -z "$npm_cache" ] && [ -f "$HOME/.npmrc" ]; then npm_cache=$(grep -E '^[[:space:]]*cache[[:space:]]*=' "$HOME/.npmrc" 2>/dev/null | tail -n 1 | cut -d= -f2- | tr -d "\"' \r"); fi
[ -z "$npm_cache" ] && [ -d "$HOME/.npm" ] && npm_cache="$HOME/.npm"
if [ -z "$npm_cache" ] && command -v npm >/dev/null 2>&1; then npm_cache=$(npm config get cache 2>/dev/null | head -n 1); fi
add_cache npm "$npm_cache"
pnpm_store="${XDG_DATA_HOME:-$HOME/.local/share}/pnpm/store"
if [ ! -d "$pnpm_store" ] && command -v pnpm >/dev/null 2>&1; then pnpm_store=$(pnpm store path 2>/dev/null | head -n 1); fi
add_cache pnpm "$pnpm_store"
go_env_file="${GOENV:-${XDG_CONFIG_HOME:-$HOME/.config}/go/env}"
go_cache="${GOCACHE:-}"
if [ -z "$go_cache" ] && [ -f "$go_env_file" ]; then go_cache=$(grep -E '^GOCACHE=' "$go_env_file" 2>/dev/null | tail -n 1 | cut -d= -f2- | tr -d "\"'\r"); fi
[ -z "$go_cache" ] && go_cache="${XDG_CACHE_HOME:-$HOME/.cache}/go-build"
add_cache go_build "$go_cache"
go_mod="${GOMODCACHE:-}"
if [ -z "$go_mod" ] && [ -f "$go_env_file" ]; then go_mod=$(grep -E '^GOMODCACHE=' "$go_env_file" 2>/dev/null | tail -n 1 | cut -d= -f2- | tr -d "\"'\r"); fi
if [ -z "$go_mod" ]; then gp="${GOPATH:-$HOME/go}"; go_mod="$gp/pkg/mod"; fi
add_cache go_mod "$go_mod"
add_cache uv "${UV_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/uv}"
add_cache pip "${PIP_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/pip}"
add_cache cargo "${CARGO_HOME:-$HOME/.cargo}/registry/cache"
add_cache bun "$HOME/.bun/install/cache"
add_cache huggingface "${HF_HOME:-$HOME/.cache/huggingface}"
ol_dir="${OLLAMA_MODELS:-$HOME/.ollama/models}"; if [ -d "$ol_dir" ]; then add_cache ollama "$ol_dir"; elif [ -d "/usr/share/ollama/.ollama/models" ]; then add_cache ollama "/usr/share/ollama/.ollama/models"; fi
add_cache maven "$HOME/.m2/repository"
add_cache playwright "${PLAYWRIGHT_BROWSERS_PATH:-$HOME/.cache/ms-playwright}"
for cdir in "$HOME/.conda/pkgs" "$HOME/miniconda3/pkgs" "$HOME/anaconda3/pkgs" "$HOME/miniforge3/pkgs"; do if [ -d "$cdir" ]; then add_cache conda "$cdir"; break; fi; done
if [ -d "$HOME/.docker/buildx" ]; then add_cache docker "$HOME/.docker/buildx"; elif command -v docker >/dev/null 2>&1; then printf 'CACHE|docker|/var/lib/docker|0\n'; fi
if [ "${#dirs[@]}" -gt 0 ]; then
  du -sb -- "${dirs[@]}" 2>/dev/null | while IFS=$(printf '\t') read -r sz dpath; do
    for i in "${!dirs[@]}"; do
      if [ "${dirs[$i]}" = "$dpath" ]; then
        printf 'CACHE|%s|%s|%s\n' "${ids[$i]}" "$dpath" "${sz:-0}"
      fi
    done
  done
fi
`
	out, _ := runWSLCommandCross(ctx, 12*time.Second, env, script)
	meta := map[string]struct {
		name, eco, cleanCmd, hint string
		caution                   bool
		canDirectClean            bool
	}{
		"npm":         {"npm Cache", "node", "npm cache clean --force", "WSL npm download cache", false, true},
		"pnpm":        {"pnpm Store", "node", "pnpm store prune", "WSL pnpm store", false, true},
		"go_build":    {"Go Build Cache", "go", "go clean -cache", "WSL Go build cache", false, true},
		"go_mod":      {"Go Module Cache", "go", "go clean -modcache", "WSL Go module cache", true, true},
		"uv":          {"uv Cache", "python", "uv cache clean", "WSL uv cache", false, true},
		"pip":         {"Python pip Cache", "python", "pip3 cache purge", "WSL pip cache", false, true},
		"cargo":       {"Cargo Registry Cache", "rust", "rm -rf ~/.cargo/registry/cache ~/.cargo/registry/src", "WSL Cargo crate cache", false, true},
		"bun":         {"Bun Package Cache", "node", "bun pm cache rm", "WSL Bun cache", false, true},
		"docker":      {"Docker BuildKit & Images", "container", "docker builder prune -f", "WSL Docker build cache & images (inspect via docker system df)", true, false},
		"huggingface": {"Hugging Face Cache", "ai", "rm -rf \"${HF_HOME:-$HOME/.cache/huggingface}/hub\"", "WSL Hugging Face model cache", true, true},
		"ollama":      {"Ollama Models", "ai", "ollama list", "WSL Ollama LLM weights (Caution: remove individually via ollama rm)", true, false},
		"conda":       {"Conda Package Cache", "python", "conda clean --all -y", "WSL Conda package tarball cache", false, true},
		"maven":       {"Maven Repository Cache", "java", "rm -rf ~/.m2/repository", "WSL Maven JAR repository cache", true, true},
		"playwright":  {"Playwright Browsers", "node", "rm -rf \"${PLAYWRIGHT_BROWSERS_PATH:-$HOME/.cache/ms-playwright}\"", "WSL Playwright browser cache", false, true},
	}

	var entries []EcoCacheEntry
	var total int64
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		parts := strings.SplitN(line, "|", 4)
		if len(parts) != 4 || parts[0] != "CACHE" {
			continue
		}
		m, ok := meta[parts[1]]
		if !ok {
			continue
		}
		sz, _ := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
		entries = append(entries, EcoCacheEntry{
			ID:             parts[1],
			Name:           m.name,
			Ecosystem:      m.eco,
			Path:           strings.TrimSpace(parts[2]),
			Exists:         true,
			SizeBytes:      sz,
			CleanCmd:       m.cleanCmd,
			Caution:        m.caution,
			CanDirectClean: m.canDirectClean,
			Hint:           m.hint,
		})
		total += sz
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].SizeBytes > entries[j].SizeBytes })
	return EcoCacheReport{
		Env:        env,
		Entries:    entries,
		TotalBytes: total,
		ElapsedMs:  time.Since(start).Milliseconds(),
		ScannedAt:  time.Now(),
	}
}

func cleanWSLEcoCache(ctx context.Context, env envscan.Environment, entry EcoCacheEntry) (CacheCleanResult, error) {
	if runtime.GOOS != "windows" {
		return CacheCleanResult{}, i18n.NewError("t_err_envmgr_wsl_windows_only", "WSL commands are only supported on Windows", nil, nil)
	}
	cmd := entry.CleanCmd
	if cmd == "" {
		return CacheCleanResult{}, fmt.Errorf("empty clean command")
	}
	script := `export PATH="$HOME/.local/bin:$HOME/.cargo/bin:$HOME/.bun/bin:/usr/local/go/bin:$PATH"; ` +
		`if [ -d "$HOME/.nvm/versions/node" ]; then last=$(ls -1 "$HOME/.nvm/versions/node" 2>/dev/null | sort -V | tail -n 1); [ -n "$last" ] && export PATH="$HOME/.nvm/versions/node/$last/bin:$PATH"; fi; ` +
		cmd
	out, err := runWSLCommandCross(ctx, 60*time.Second, env, script)
	if err != nil {
		return CacheCleanResult{}, i18n.NewError("t_err_envmgr_cache_clean_failed", "Failed to clean {name} ({output})", i18n.Args{"name": entry.Name, "output": strings.TrimSpace(out)}, err)
	}
	return CacheCleanResult{
		ID:          entry.ID,
		Name:        entry.Name,
		BeforeBytes: entry.SizeBytes,
		AfterBytes:  0,
		FreedBytes:  entry.SizeBytes,
		Command:     cmd,
		Output:      strings.TrimSpace(out),
	}, nil
}
