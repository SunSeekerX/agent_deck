package lsp

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const maxLSPArchiveBytes int64 = 250 * 1024 * 1024 // 250 MiB safety ceiling

// InstallProgress reports incremental progress while downloading or installing an LSP server.
type InstallProgress struct {
	Stage   string // "prepare" | "download" | "extract" | "install" | "done"
	Percent int    // 0..100
	Message string
}

// InstallServer installs an official LSP server on-demand into an isolated <serversRootDir>/<spec.ID>/ directory.
func InstallServer(ctx context.Context, spec ServerSpec, serversRootDir string, onProgress func(InstallProgress)) (string, error) {
	if !ValidateServerID(spec.ID) {
		return "", fmt.Errorf("invalid lsp server id: %q", spec.ID)
	}
	if strings.TrimSpace(serversRootDir) == "" {
		return "", errors.New("lsp servers root directory is empty")
	}
	emit := func(stage string, pct int, msg string) {
		if onProgress != nil {
			onProgress(InstallProgress{Stage: stage, Percent: pct, Message: msg})
		}
	}
	rootClean := filepath.Clean(strings.TrimSpace(serversRootDir))
	if err := os.MkdirAll(rootClean, 0o755); err != nil {
		return "", fmt.Errorf("prepare lsp root directory: %w", err)
	}
	targetDir := filepath.Join(rootClean, spec.ID)
	stagingDir, err := os.MkdirTemp(rootClean, ".staging_"+spec.ID+"_")
	if err != nil {
		return "", fmt.Errorf("prepare lsp staging directory: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	switch spec.InstallMethod {
	case InstallMethodGoInstall:
		err = installViaGo(ctx, spec, stagingDir, emit)
	case InstallMethodNpmPrefix:
		err = installViaNpm(ctx, spec, stagingDir, emit)
	case InstallMethodGitHubZip:
		err = installViaGitHubRelease(ctx, spec, stagingDir, emit)
	default:
		return "", fmt.Errorf("server %s does not support automatic installation", spec.ID)
	}
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	resolved, err := commitStagedServerDir(rootClean, spec.ID, targetDir, stagingDir, spec.ExecutableNames)
	if err != nil {
		return "", err
	}
	committed = true
	emit("done", 100, resolved)
	return resolved, nil
}

// commitStagedServerDir validates the staged installation binary, swaps it atomically over targetDir,
// and rolls back to the previous installation if the swap fails.
func commitStagedServerDir(rootClean, serverID, targetDir, stagingDir string, exeNames []string) (string, error) {
	return swapServerDir(rootClean, serverID, targetDir, stagingDir, func(dir string) string { return findBinaryInDir(dir, exeNames) })
}

func swapServerDir(rootClean, serverID, targetDir, stagingDir string, resolve func(string) string) (string, error) {
	if resolve(stagingDir) == "" {
		return "", fmt.Errorf("installed %s but executable was not found in staging %s", serverID, stagingDir)
	}
	backupDir := ""
	if info, err := os.Lstat(targetDir); err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("invalid installation directory %s", targetDir)
		}
		backupDir = filepath.Join(rootClean, fmt.Sprintf(".backup_%s_%d", serverID, time.Now().UnixNano()))
		if err = os.Rename(targetDir, backupDir); err != nil {
			return "", fmt.Errorf("replace previous lsp installation: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	restore := func(cause error) error {
		if backupDir != "" {
			if err := os.Rename(backupDir, targetDir); err != nil {
				return errors.Join(cause, fmt.Errorf("restore previous installation from %s: %w", backupDir, err))
			}
		}
		return cause
	}
	if err := os.Rename(stagingDir, targetDir); err != nil {
		return "", restore(fmt.Errorf("commit lsp installation: %w", err))
	}
	resolved := resolve(targetDir)
	if resolved == "" {
		cause := fmt.Errorf("installed %s but executable was not found in %s", serverID, targetDir)
		if err := os.Rename(targetDir, stagingDir); err != nil {
			return "", errors.Join(cause, fmt.Errorf("rollback failed moving %s to staging (previous installation %s): %w", targetDir, backupDir, err))
		}
		return "", restore(cause)
	}
	if backupDir != "" {
		if err := os.RemoveAll(backupDir); err != nil {
			return resolved, fmt.Errorf("installed %s but failed to remove backup %s: %w", serverID, backupDir, err)
		}
	}
	return resolved, nil
}

// UninstallServer safely removes an on-demand installed server directory under <serversRootDir>/<serverID>.
func UninstallServer(serversRootDir, serverID string) error {
	if !ValidateServerID(serverID) {
		return fmt.Errorf("invalid lsp server id: %q", serverID)
	}
	rootClean := filepath.Clean(strings.TrimSpace(serversRootDir))
	if rootClean == "" || rootClean == "." || rootClean == string(filepath.Separator) {
		return errors.New("refusing to uninstall from unsafe root directory")
	}
	target := filepath.Join(rootClean, serverID)
	rel, err := filepath.Rel(rootClean, target)
	if err != nil || rel == "." || rel == ".." || strings.ContainsAny(rel, `/\`) {
		return errors.New("refusing to remove path outside lsp_servers root")
	}
	return os.RemoveAll(target)
}

func runInstallCmd(ctx context.Context, bin string, args []string, dir string, extraEnv []string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	prepareHiddenCmd(cmd)
	cmd.WaitDelay = 1200 * time.Millisecond
	if dir != "" {
		cmd.Dir = dir
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	outTail := &boundedTailBuffer{max: 4096}
	cmd.Stdout = outTail
	cmd.Stderr = outTail
	if err := cmd.Start(); err != nil {
		return err
	}
	guard := attachProcessGuard(cmd)
	if runtime.GOOS == "windows" && guard == nil {

		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("could not attach installer to a Windows job")
	}
	err := cmd.Wait()
	if guard != nil {
		guard.Close()
	}
	if err != nil {
		if tail := outTail.String(); tail != "" {
			return fmt.Errorf("%w: %s", err, tail)
		}
		return err
	}
	return nil
}

func installViaGo(ctx context.Context, spec ServerSpec, targetDir string, emit func(string, int, string)) error {
	goBin, err := exec.LookPath("go")
	if err != nil || goBin == "" {
		return errors.New("go toolchain not found in PATH")
	}
	binDir := filepath.Join(targetDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	emit("install", 20, "go install "+spec.InstallPackage)
	return runInstallCmd(ctx, goBin, []string{"install", spec.InstallPackage}, targetDir, []string{"GOBIN=" + binDir})
}

func installViaNpm(ctx context.Context, spec ServerSpec, targetDir string, emit func(string, int, string)) error {
	npmBin, err := exec.LookPath("npm")
	if err != nil || npmBin == "" {
		return errors.New("npm not found in PATH")
	}
	emit("install", 20, "npm install "+spec.InstallPackage)
	execBin, args := unwrapWindowsCmdShim(npmBin, []string{
		"install", "--no-audit", "--no-fund", "--no-save", "--prefix", targetDir, spec.InstallPackage,
	})
	return runInstallCmd(ctx, execBin, args, targetDir, nil)
}

type githubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

func installViaGitHubRelease(ctx context.Context, spec ServerSpec, targetDir string, emit func(string, int, string)) error {
	if spec.GitHubRepo == "" {
		return errors.New("github repo not configured")
	}
	emit("prepare", 5, "Querying latest release for "+spec.GitHubRepo)
	client := &http.Client{Timeout: 5 * time.Minute}
	apiURL := "https://api.github.com/repos/" + spec.GitHubRepo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "AgentDeck-LSP-Installer/1")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch release metadata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github api returned status %d", resp.StatusCode)
	}
	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&rel); err != nil {
		return fmt.Errorf("decode release metadata: %w", err)
	}

	assetName, assetURL, assetSize := selectPlatformReleaseAsset(rel, spec.ID)
	if assetURL == "" {
		return fmt.Errorf("no compatible %s/%s asset found in %s (%s)", runtime.GOOS, runtime.GOARCH, spec.GitHubRepo, rel.TagName)
	}
	if assetSize > maxLSPArchiveBytes {
		return fmt.Errorf("release asset exceeds %d MiB safety limit", maxLSPArchiveBytes/(1024*1024))
	}

	emit("download", 15, "Downloading "+assetName)
	tmpFile := filepath.Join(targetDir, ".download_"+filepath.Base(assetName))
	defer os.Remove(tmpFile)

	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return err
	}
	dlReq.Header.Set("User-Agent", "AgentDeck-LSP-Installer/1")
	dlResp, err := client.Do(dlReq)
	if err != nil {
		return fmt.Errorf("download asset: %w", err)
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with status %d", dlResp.StatusCode)
	}
	total := dlResp.ContentLength
	if total <= 0 {
		total = assetSize
	}

	out, err := os.Create(tmpFile)
	if err != nil {
		return err
	}
	var copied int64
	buf := make([]byte, 64*1024)
	lastPct := 15
	for {
		n, rerr := dlResp.Body.Read(buf)
		if n > 0 {
			copied += int64(n)
			if copied > maxLSPArchiveBytes {
				_ = out.Close()
				return fmt.Errorf("download exceeded %d MiB safety limit", maxLSPArchiveBytes/(1024*1024))
			}
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				return werr
			}
			if total > 0 {
				pct := 15 + int((copied*65)/total)
				if pct > 80 {
					pct = 80
				}
				if pct >= lastPct+5 {
					lastPct = pct
					emit("download", pct, fmt.Sprintf("Downloading %s (%d%%)", assetName, pct))
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = out.Close()
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}

	emit("extract", 85, "Extracting "+assetName)
	lowName := strings.ToLower(assetName)
	switch {
	case strings.HasSuffix(lowName, ".zip"):
		return extractZipSafe(tmpFile, targetDir)
	case strings.HasSuffix(lowName, ".gz") && !strings.HasSuffix(lowName, ".tar.gz"):
		binName := spec.ID
		if len(spec.ExecutableNames) > 0 {
			binName = spec.ExecutableNames[0]
		}
		if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(binName), ".exe") {
			binName += ".exe"
		}
		binDir := filepath.Join(targetDir, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			return err
		}
		return extractSingleGzip(tmpFile, filepath.Join(binDir, binName))
	default:
		return fmt.Errorf("unsupported archive format: %s", assetName)
	}
}

func selectPlatformReleaseAsset(rel githubRelease, serverID string) (name, url string, size int64) {
	osTokens := []string{"windows", "win32", "win64", "pc-windows"}
	if runtime.GOOS == "darwin" {
		osTokens = []string{"darwin", "macos", "apple-darwin"}
	} else if runtime.GOOS == "linux" {
		osTokens = []string{"linux"}
	}
	archTokens := []string{"x86_64", "amd64", "x64", "win32-x64", "windows-x64"}
	if runtime.GOARCH == "arm64" {
		archTokens = []string{"aarch64", "arm64"}
	}

	bestScore := -1
	for _, a := range rel.Assets {
		low := strings.ToLower(a.Name)
		if strings.HasSuffix(low, ".sha256") || strings.HasSuffix(low, ".sig") || strings.HasSuffix(low, ".vsix") || strings.HasSuffix(low, ".deb") {
			continue
		}
		isZip := strings.HasSuffix(low, ".zip")
		isSingleGz := strings.HasSuffix(low, ".gz") && !strings.HasSuffix(low, ".tar.gz")
		if !isZip && !isSingleGz {
			continue
		}
		osMatched := false
		for _, tok := range osTokens {
			if strings.Contains(low, tok) {
				osMatched = true
				break
			}
		}
		if !osMatched {
			continue
		}
		score := 10
		if isZip {
			score += 5
		}
		archMatched := false
		for _, tok := range archTokens {
			if strings.Contains(low, tok) {
				archMatched = true
				break
			}
		}
		if archMatched {
			score += 10
		} else if runtime.GOARCH == "amd64" && (strings.Contains(low, "arm64") || strings.Contains(low, "aarch64") || strings.Contains(low, "ia32")) {
			continue
		}
		if serverID == "rust_analyzer" && strings.Contains(low, "msvc") {
			score += 4
		}
		if strings.Contains(low, "clangd-windows") {
			score += 4
		}
		if score > bestScore {
			bestScore = score
			name = a.Name
			url = a.BrowserDownloadURL
			size = a.Size
		}
	}
	return name, url, size
}

func extractZipSafe(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	destClean := filepath.Clean(destDir)
	var totalWritten int64
	for _, f := range zr.File {
		relPath := filepath.Clean(filepath.FromSlash(f.Name))
		if filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "..") {
			return fmt.Errorf("unsafe zip entry path: %s", f.Name)
		}
		targetPath := filepath.Join(destClean, relPath)
		relCheck, rerr := filepath.Rel(destClean, targetPath)
		if rerr != nil || strings.HasPrefix(relCheck, "..") {
			return fmt.Errorf("zip slip blocked: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(targetPath, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode()
		if mode == 0 {
			mode = 0o755
		}
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		n, cerr := io.Copy(out, io.LimitReader(rc, maxLSPArchiveBytes-totalWritten+1))
		_ = rc.Close()
		werr := out.Close()
		if cerr != nil {
			return cerr
		}
		if werr != nil {
			return werr
		}
		totalWritten += n
		if totalWritten > maxLSPArchiveBytes {
			return errors.New("extracted archive exceeds safety ceiling")
		}
	}
	return nil
}

func extractSingleGzip(gzPath, outPath string) error {
	return extractSingleGzipLimit(gzPath, outPath, maxLSPArchiveBytes)
}

func extractSingleGzipLimit(gzPath, outPath string, limit int64) error {
	in, err := os.Open(gzPath)
	if err != nil {
		return err
	}
	defer in.Close()
	gr, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	defer gr.Close()
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	n, cerr := io.Copy(out, io.LimitReader(gr, limit+1))
	werr := out.Close()
	if cerr != nil {
		_ = os.Remove(outPath)
		return cerr
	}
	if werr != nil {
		_ = os.Remove(outPath)
		return werr
	}
	if n > limit {
		_ = os.Remove(outPath)
		return errors.New("extracted gzip binary exceeds safety ceiling")
	}
	return nil
}
