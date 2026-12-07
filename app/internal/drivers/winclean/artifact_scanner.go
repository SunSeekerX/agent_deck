package winclean

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/winfs"
)

type artifactRule struct {
	Ecosystem      string
	ArtifactDir    string   // 目标产物目录名（小写）
	NextToAny      []string // 同级必须至少存在其一（支持后缀通配如 *.csproj）
	ContainsAny    []string // 产物目录内必须至少存在其一（为空表示无需目录内验证）
	Tier           RiskTier
	RequireExclude []string // 同级若存在则排除（例如 Go go.mod 存在时绝不把 vendor 当 PHP Composer 删）
}

// builtinArtifactRules 融合 kondo (23 类语言) + npkill (nextTo+contains 双验) 精华，
// 刻意排除 Unreal Saved/、Unity Build(s)/、Go vendor/ 与 .NET bin/ 等易伤成品/存档的目录。
var builtinArtifactRules = []artifactRule{
	// Node / JS / TS
	{Ecosystem: "node", ArtifactDir: "node_modules", NextToAny: []string{"package.json"}, Tier: TierReview},
	{Ecosystem: "node", ArtifactDir: ".next", NextToAny: []string{"package.json"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: ".nuxt", NextToAny: []string{"package.json"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: ".svelte-kit", NextToAny: []string{"package.json"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: ".angular", NextToAny: []string{"package.json"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: ".turbo", NextToAny: []string{"package.json", "turbo.json"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: ".nx", NextToAny: []string{"nx.json", "package.json"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: ".parcel-cache", NextToAny: []string{"package.json"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: ".vite", NextToAny: []string{"package.json"}, ContainsAny: []string{"deps"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: ".output", NextToAny: []string{"package.json"}, ContainsAny: []string{"nitro.json"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: ".docusaurus", NextToAny: []string{"package.json"}, ContainsAny: []string{"DONT-EDIT-THIS-FOLDER"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: "storybook-static", NextToAny: []string{"package.json"}, Tier: TierSafe},
	{Ecosystem: "node", ArtifactDir: "coverage", NextToAny: []string{"package.json"}, ContainsAny: []string{"lcov.info", "coverage-final.json"}, Tier: TierSafe},

	// Rust (Cargo)
	{Ecosystem: "rust", ArtifactDir: "target", NextToAny: []string{"Cargo.toml"}, Tier: TierReview},
	{Ecosystem: "rust", ArtifactDir: ".xwin-cache", NextToAny: []string{"Cargo.toml"}, Tier: TierSafe},

	// Python
	{Ecosystem: "python", ArtifactDir: "__pycache__", NextToAny: []string{"*.py", "pyproject.toml", "setup.py"}, Tier: TierSafe},
	{Ecosystem: "python", ArtifactDir: ".pytest_cache", NextToAny: []string{"pyproject.toml", "pytest.ini", "setup.cfg", "tox.ini"}, ContainsAny: []string{"CACHEDIR.TAG"}, Tier: TierSafe},
	{Ecosystem: "python", ArtifactDir: ".mypy_cache", NextToAny: []string{"pyproject.toml", "mypy.ini", "setup.cfg"}, ContainsAny: []string{"CACHEDIR.TAG"}, Tier: TierSafe},
	{Ecosystem: "python", ArtifactDir: ".ruff_cache", NextToAny: []string{"pyproject.toml", "ruff.toml", ".ruff.toml"}, ContainsAny: []string{"CACHEDIR.TAG"}, Tier: TierSafe},
	{Ecosystem: "python", ArtifactDir: ".tox", NextToAny: []string{"tox.ini", "pyproject.toml"}, Tier: TierSafe},
	{Ecosystem: "python", ArtifactDir: ".nox", NextToAny: []string{"noxfile.py"}, Tier: TierSafe},
	{Ecosystem: "python", ArtifactDir: ".ipynb_checkpoints", NextToAny: []string{"*.ipynb"}, Tier: TierSafe},
	{Ecosystem: "python", ArtifactDir: ".venv", NextToAny: []string{"pyproject.toml", "requirements.txt", "setup.py"}, ContainsAny: []string{"pyvenv.cfg"}, Tier: TierReview},
	{Ecosystem: "python", ArtifactDir: "venv", NextToAny: []string{"pyproject.toml", "requirements.txt", "setup.py"}, ContainsAny: []string{"pyvenv.cfg"}, Tier: TierReview},

	// Java / Kotlin / Gradle / Maven
	{Ecosystem: "java", ArtifactDir: "target", NextToAny: []string{"pom.xml"}, Tier: TierSafe},
	{Ecosystem: "java", ArtifactDir: "build", NextToAny: []string{"build.gradle", "build.gradle.kts"}, Tier: TierSafe},
	{Ecosystem: "java", ArtifactDir: ".gradle", NextToAny: []string{"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"}, Tier: TierSafe},
	{Ecosystem: "java", ArtifactDir: ".cxx", NextToAny: []string{"build.gradle", "build.gradle.kts"}, Tier: TierSafe},

	// .NET (仅安全清理 obj，不碰可能含手工 DLL 的 bin)
	{Ecosystem: "dotnet", ArtifactDir: "obj", NextToAny: []string{"*.csproj", "*.fsproj", "*.vbproj"}, ContainsAny: []string{"project.assets.json"}, Tier: TierSafe},

	// Flutter / Dart
	{Ecosystem: "flutter", ArtifactDir: "build", NextToAny: []string{"pubspec.yaml"}, Tier: TierSafe},
	{Ecosystem: "flutter", ArtifactDir: ".dart_tool", NextToAny: []string{"pubspec.yaml"}, Tier: TierSafe},

	// C / C++ CMake
	{Ecosystem: "cmake", ArtifactDir: "CMakeFiles", NextToAny: []string{"CMakeCache.txt"}, Tier: TierSafe},
	{Ecosystem: "cmake", ArtifactDir: "cmake-build-debug", NextToAny: []string{"CMakeLists.txt"}, ContainsAny: []string{"CMakeCache.txt"}, Tier: TierSafe},
	{Ecosystem: "cmake", ArtifactDir: "cmake-build-release", NextToAny: []string{"CMakeLists.txt"}, ContainsAny: []string{"CMakeCache.txt"}, Tier: TierSafe},

	// PHP Composer (必须同时有 composer.json 且内含 autoload.php，且同级无 go.mod)
	{Ecosystem: "php", ArtifactDir: "vendor", NextToAny: []string{"composer.json"}, ContainsAny: []string{"autoload.php"}, RequireExclude: []string{"go.mod"}, Tier: TierReview},

	// Zig / Swift / Elixir / Scala / Haskell / Elm
	{Ecosystem: "zig", ArtifactDir: ".zig-cache", NextToAny: []string{"build.zig"}, Tier: TierSafe},
	{Ecosystem: "zig", ArtifactDir: "zig-cache", NextToAny: []string{"build.zig"}, Tier: TierSafe},
	{Ecosystem: "swift", ArtifactDir: ".build", NextToAny: []string{"Package.swift"}, Tier: TierSafe},
	{Ecosystem: "elixir", ArtifactDir: "_build", NextToAny: []string{"mix.exs"}, Tier: TierSafe},
	{Ecosystem: "scala", ArtifactDir: ".bloop", NextToAny: []string{"build.sbt"}, Tier: TierSafe},
	{Ecosystem: "haskell", ArtifactDir: ".stack-work", NextToAny: []string{"stack.yaml"}, Tier: TierSafe},
	{Ecosystem: "haskell", ArtifactDir: "dist-newstyle", NextToAny: []string{"*.cabal", "cabal.project"}, ContainsAny: []string{"cache"}, Tier: TierSafe},
	{Ecosystem: "elm", ArtifactDir: "elm-stuff", NextToAny: []string{"elm.json"}, Tier: TierSafe},

	// Unity / Unreal / Godot (刻意排除 Unreal Saved/ 与 Unity Build(s)/)
	{Ecosystem: "unity", ArtifactDir: "Library", NextToAny: []string{"ProjectSettings"}, Tier: TierReview},
	{Ecosystem: "unreal", ArtifactDir: "Intermediate", NextToAny: []string{"*.uproject"}, Tier: TierReview},
	{Ecosystem: "unreal", ArtifactDir: "DerivedDataCache", NextToAny: []string{"*.uproject"}, Tier: TierReview},
	{Ecosystem: "godot", ArtifactDir: ".godot", NextToAny: []string{"project.godot"}, Tier: TierSafe},
}

var artifactRulesByDir = func() map[string][]artifactRule {
	m := make(map[string][]artifactRule, len(builtinArtifactRules))
	for _, r := range builtinArtifactRules {
		key := strings.ToLower(r.ArtifactDir)
		m[key] = append(m[key], r)
	}
	return m
}()

var globalIgnoreDirs = map[string]bool{
	".git":                      true,
	".svn":                      true,
	".hg":                       true,
	"$recycle.bin":              true,
	"system volume information": true,
	".nvm":                      true,
	".rustup":                   true,
	".cargo":                    true,
	".pyenv":                    true,
	".volta":                    true,
	".bun":                      true,
	".vscode":                   true,
	".idea":                     true,
	".vs":                       true,
	"windows":                   true,
	"program files":             true,
	"program files (x86)":       true,
	"programdata":               true,
}

// ScanArtifactsOptions 配置冷项目构建产物波前并发扫描。
type ScanArtifactsOptions struct {
	Roots      []string
	MaxDepth   int // 默认 8
	MinSize    int64
	OnProgress func(scannedDirs int, hits int)
}

// ScanDevArtifacts 使用无锁波前并行 BFS 扫描指定开发者根目录下的全部可重建产物目录。
// 命中产物目录本身停止下钻，但兄弟子目录继续递归，完美支持 Monorepo，同时规避软件安装目录内 node_modules 误杀。
func ScanDevArtifacts(ctx context.Context, opts ScanArtifactsOptions) ([]ArtifactHit, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	maxDepth := opts.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 8
	}
	workers := runtime.NumCPU()
	if workers < 2 {
		workers = 2
	}
	if workers > 8 {
		workers = 8
	}

	type frontierItem struct {
		dir   string
		depth int
	}

	var frontier []frontierItem
	seenRoots := map[string]bool{}
	for _, r := range opts.Roots {
		clean := filepath.Clean(strings.TrimSpace(r))
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seenRoots[key] {
			continue
		}
		seenRoots[key] = true
		if fi, err := os.Stat(clean); err == nil && fi.IsDir() {
			frontier = append(frontier, frontierItem{dir: clean, depth: 0})
		}
	}
	if len(frontier) == 0 {
		return nil, nil
	}

	var allHits []ArtifactHit
	scannedDirs := 0
	lastProg := time.Now()

	for len(frontier) > 0 {
		if err := ctx.Err(); err != nil {
			return allHits, err
		}

		type batchOut struct {
			next []frontierItem
			hits []ArtifactHit
		}
		nWorkers := min(workers, len(frontier))
		jobs := make(chan frontierItem, len(frontier))
		for _, it := range frontier {
			jobs <- it
		}
		close(jobs)

		results := make([]batchOut, nWorkers)
		var wg sync.WaitGroup
		for w := 0; w < nWorkers; w++ {
			wg.Add(1)
			go func(slot int) {
				defer wg.Done()
				var local batchOut
				for item := range jobs {
					if ctx.Err() != nil {
						return
					}
					if isSensitiveArtifactParent(item.dir) {
						continue
					}
					if rep, err := winfs.IsReparsePoint(item.dir); err == nil && rep {
						continue
					}
					entries, err := os.ReadDir(item.dir)
					if err != nil {
						continue
					}
					// 建立同级文件名清单供 nextTo 快速匹配
					siblingNames := make([]string, 0, len(entries))
					for _, e := range entries {
						siblingNames = append(siblingNames, e.Name())
					}

					for _, e := range entries {
						if !e.IsDir() {
							continue
						}
						name := e.Name()
						low := strings.ToLower(name)
						full := filepath.Join(item.dir, name)
						if rep, rerr := winfs.IsReparsePoint(full); rerr == nil && rep {
							continue
						}
						if rules, ok := artifactRulesByDir[low]; ok {
							if matchedRule, matched := matchArtifactRule(item.dir, full, siblingNames, rules); matched {
								hit := buildArtifactHit(ctx, item.dir, full, name, matchedRule)
								if hit.SizeBytes >= opts.MinSize {
									local.hits = append(local.hits, hit)
								}
								// 仅对匹配到的产物目录本身停止下钻，同级其余子目录继续遍历（Monorepo 完整覆盖）
								continue
							}
						}
						if globalIgnoreDirs[low] {
							continue
						}
						if item.depth+1 <= maxDepth {
							local.next = append(local.next, frontierItem{dir: full, depth: item.depth + 1})
						}
					}
				}
				results[slot] = local
			}(w)
		}
		wg.Wait()

		scannedDirs += len(frontier)
		nextCap := 0
		for _, r := range results {
			nextCap += len(r.next)
		}
		nextFrontier := make([]frontierItem, 0, nextCap)
		for _, r := range results {
			nextFrontier = append(nextFrontier, r.next...)
			allHits = append(allHits, r.hits...)
		}
		frontier = nextFrontier

		if opts.OnProgress != nil && time.Since(lastProg) >= 120*time.Millisecond {
			lastProg = time.Now()
			opts.OnProgress(scannedDirs, len(allHits))
		}
	}

	sort.Slice(allHits, func(i, j int) bool {
		if allHits[i].SizeBytes != allHits[j].SizeBytes {
			return allHits[i].SizeBytes > allHits[j].SizeBytes
		}
		return allHits[i].ArtifactPath < allHits[j].ArtifactPath
	})
	return allHits, nil
}

func matchArtifactRule(parentDir, artifactPath string, siblings []string, rules []artifactRule) (artifactRule, bool) {
	for _, r := range rules {
		if len(r.RequireExclude) > 0 && hasAnySibling(siblings, r.RequireExclude) {
			continue
		}
		if len(r.NextToAny) > 0 && !hasAnySibling(siblings, r.NextToAny) {
			continue
		}
		if len(r.ContainsAny) > 0 && !dirContainsAny(artifactPath, r.ContainsAny) {
			continue
		}
		_ = parentDir
		return r, true
	}
	return artifactRule{}, false
}

func hasAnySibling(siblings []string, patterns []string) bool {
	for _, pat := range patterns {
		if strings.HasPrefix(pat, "*.") {
			ext := strings.ToLower(pat[1:])
			for _, s := range siblings {
				if strings.HasSuffix(strings.ToLower(s), ext) {
					return true
				}
			}
			continue
		}
		for _, s := range siblings {
			if strings.EqualFold(s, pat) {
				return true
			}
		}
	}
	return false
}

func dirContainsAny(dir string, names []string) bool {
	for _, n := range names {
		if _, err := os.Lstat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
}

func buildArtifactHit(ctx context.Context, projectRoot, artifactPath, artifactName string, rule artifactRule) ArtifactHit {
	sz, files, hasPnpm := calcArtifactDirStats(ctx, artifactPath, strings.EqualFold(artifactName, "node_modules"))
	lastAct := estimateProjectLastActivity(projectRoot)
	days := 0
	if !lastAct.IsZero() {
		if d := int(time.Since(lastAct).Hours() / 24); d > 0 {
			days = d
		}
	}
	sum := sha256.Sum256([]byte(strings.ToLower(artifactPath)))
	return ArtifactHit{
		ID:           "art_" + hex.EncodeToString(sum[:8]),
		ProjectRoot:  projectRoot,
		ProjectName:  filepath.Base(projectRoot),
		ArtifactPath: artifactPath,
		ArtifactName: artifactName,
		Ecosystem:    rule.Ecosystem,
		SizeBytes:    sz,
		FileCount:    files,
		LastActivity: lastAct,
		InactiveDays: days,
		HasHardlinks: hasPnpm,
		Tier:         rule.Tier,
	}
}

func calcArtifactDirStats(ctx context.Context, dir string, checkPnpm bool) (sizeBytes int64, fileCount int, hasHardlinks bool) {
	if checkPnpm {
		if _, err := os.Lstat(filepath.Join(dir, ".pnpm")); err == nil {
			hasHardlinks = true
		}
	}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return nil
		}
		if p != dir {
			if rep, rerr := winfs.IsReparsePoint(p); rerr == nil && rep {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		if fi, ierr := d.Info(); ierr == nil {
			sizeBytes += fi.Size()
			fileCount++
		}
		return nil
	})
	return sizeBytes, fileCount, hasHardlinks
}

// estimateProjectLastActivity 通过 O(1) 检查 .git/index、.git/logs/HEAD 或顶层源码文件 mtime 估算项目活跃度（兼容 Git Worktree .git 文件）。
func estimateProjectLastActivity(projectRoot string) time.Time {
	var newest time.Time
	consider := func(t time.Time) {
		if t.After(newest) {
			newest = t
		}
	}
	gitEntry := filepath.Join(projectRoot, ".git")
	if fi, err := os.Stat(gitEntry); err == nil {
		if fi.IsDir() {
			for _, rel := range []string{"index", "HEAD", filepath.Join("logs", "HEAD")} {
				if gfi, gerr := os.Stat(filepath.Join(gitEntry, rel)); gerr == nil {
					consider(gfi.ModTime())
				}
			}
			if !newest.IsZero() {
				return newest
			}
		} else {
			// Git Worktree 中 .git 是指向 gitdir 的纯文本文件
			consider(fi.ModTime())
		}
	}
	if entries, err := os.ReadDir(projectRoot); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				low := strings.ToLower(e.Name())
				if _, isArt := artifactRulesByDir[low]; isArt || globalIgnoreDirs[low] {
					continue
				}
			}
			if fi, ierr := e.Info(); ierr == nil {
				consider(fi.ModTime())
			}
		}
	}
	return newest
}

// isSensitiveArtifactParent 移植 npkill isDangerous 防线，防止扫描已安装软件或工具链内部 node_modules。
func isSensitiveArtifactParent(dir string) bool {
	norm := strings.ToLower(strings.ReplaceAll(filepath.Clean(dir), "/", `\`))
	if strings.Contains(norm, `\appdata\roaming`) ||
		strings.Contains(norm, `\program files`) ||
		strings.Contains(norm, `\windows\`) {
		return true
	}
	if strings.Contains(norm, `\appdata\local`) &&
		!strings.Contains(norm, `\appdata\local\temp`) {
		return true
	}
	return false
}
