package cpamanager

import (
	"archive/tar"
	"archive/zip"
	"bytes"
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
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	defaultCPARepo        = "router-for-me/CLIProxyAPI"
	defaultGitHubAPIBase  = "https://api.github.com"
	defaultGitHubBase     = "https://github.com"
	maxArchiveExtractSize = 256 << 20 // 256 MiB safety cap
)

var cpaVersionPattern = regexp.MustCompile(`(?i)CLIProxyAPI\s+Version:\s*v?([0-9]+\.[0-9]+\.[0-9A-Za-z._+-]+)`)

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func NormalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return v
}

func FormatVersion(v string) string {
	n := NormalizeVersion(v)
	if n == "" {
		return ""
	}
	return "v" + n
}

func CPABinaryNameForOS(goos string) string {
	if goos == "windows" {
		return "cli-proxy-api.exe"
	}
	return "cli-proxy-api"
}

func PluginFileNameForOS(goos string) string {
	switch goos {
	case "darwin":
		return RouterPluginName + ".dylib"
	case "windows":
		return RouterPluginName + ".dll"
	default:
		return RouterPluginName + ".so"
	}
}

// DetectInstalledCPAVersion runs `<binary> -h` and extracts `CLIProxyAPI Version: X.Y.Z`.
func DetectInstalledCPAVersion(ctx context.Context, binaryPath string) (string, error) {
	if _, err := os.Stat(binaryPath); err != nil {
		return "", err
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, binaryPath, "-h")
	out, err := cmd.CombinedOutput()
	if ver := ParseCPAVersionOutput(string(out)); ver != "" {
		return ver, nil
	}
	if err != nil {
		return "", fmt.Errorf("detect CPA version from %s: %w", binaryPath, err)
	}
	return "", fmt.Errorf("could not parse CPA version from %s output", binaryPath)
}

func ParseCPAVersionOutput(output string) string {
	matches := cpaVersionPattern.FindStringSubmatch(output)
	if len(matches) >= 2 {
		return NormalizeVersion(matches[1])
	}
	return ""
}

func (m *Manager) githubAPIBase() string {
	if m.GitHubAPIBase != "" {
		return strings.TrimRight(m.GitHubAPIBase, "/")
	}
	if env := strings.TrimSpace(os.Getenv("CPA_POOL_GITHUB_API_BASE_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	return defaultGitHubAPIBase
}

func (m *Manager) githubBase() string {
	if m.GitHubBase != "" {
		return strings.TrimRight(m.GitHubBase, "/")
	}
	if env := strings.TrimSpace(os.Getenv("CPA_POOL_GITHUB_BASE_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	return defaultGitHubBase
}

func (m *Manager) cpaRepo() string {
	if m.CPARepo != "" {
		return m.CPARepo
	}
	if env := strings.TrimSpace(os.Getenv("CPA_POOL_CPA_REPO")); env != "" {
		return env
	}
	return defaultCPARepo
}

func (m *Manager) targetOS() string {
	if m.GOOS != "" {
		return m.GOOS
	}
	return runtime.GOOS
}

func (m *Manager) targetArch() string {
	if m.GOARCH != "" {
		return m.GOARCH
	}
	return runtime.GOARCH
}

func (m *Manager) httpClient() *http.Client {
	if m.HTTPClient != nil {
		return m.HTTPClient
	}
	return &http.Client{Timeout: 2 * time.Minute}
}

// ResolveLatestCPAVersion queries GitHub Releases API for the latest CLIProxyAPI release.
func (m *Manager) ResolveLatestCPAVersion(ctx context.Context) (string, *githubRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/latest", m.githubAPIBase(), m.cpaRepo())
	rel, err := m.fetchGitHubRelease(ctx, url)
	if err != nil {
		return "", nil, err
	}
	ver := NormalizeVersion(rel.TagName)
	if ver == "" {
		return "", nil, fmt.Errorf("latest release returned empty tag_name")
	}
	return ver, rel, nil
}

func (m *Manager) fetchGitHubRelease(ctx context.Context, url string) (*githubRelease, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "cpa-pool-cpamanager")
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub API %s returned HTTP %d", url, resp.StatusCode)
	}
	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode GitHub release JSON: %w", err)
	}
	return &rel, nil
}

// DownloadAndInstallCPA downloads the requested CLIProxyAPI version and atomically
// installs the binary into destPath, keeping a temporary backup for rollback on failure.
func (m *Manager) DownloadAndInstallCPA(ctx context.Context, version string, preloadedRelease *githubRelease, destPath string) (string, error) {
	ver := NormalizeVersion(version)
	if ver == "" {
		return "", errors.New("target CPA version is empty")
	}
	goos := m.targetOS()
	goarch := m.targetArch()

	downloadURLs, err := m.resolveCPADownloadURLs(ctx, ver, goos, goarch, preloadedRelease)
	if err != nil {
		return "", err
	}

	tmpDir, err := os.MkdirTemp(filepath.Dir(destPath), ".cpa-download-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	var lastErr error
	var extractedPath string
	for _, dlURL := range downloadURLs {
		archivePath, archiveType, dlErr := m.downloadToTemp(ctx, dlURL, tmpDir)
		if dlErr != nil {
			lastErr = dlErr
			continue
		}
		binPath, extErr := extractCPABinary(archivePath, archiveType, goos, tmpDir)
		if extErr != nil {
			lastErr = extErr
			continue
		}
		extractedPath = binPath
		break
	}
	if extractedPath == "" {
		return "", fmt.Errorf(m.t("下载并解压 CLIProxyAPI v%s 失败: %w", "failed to download/extract CLIProxyAPI v%s: %w"), ver, lastErr)
	}

	if goos != "windows" {
		if err := os.Chmod(extractedPath, 0o755); err != nil {
			return "", err
		}
	}

	if err := atomicReplaceFile(extractedPath, destPath); err != nil {
		return "", fmt.Errorf(m.t("替换 CPA 可执行文件失败: %w", "failed to replace CPA binary: %w"), err)
	}
	return ver, nil
}

func (m *Manager) resolveCPADownloadURLs(ctx context.Context, ver, goos, goarch string, rel *githubRelease) ([]string, error) {
	if custom := strings.TrimSpace(os.Getenv("CPA_POOL_CPA_DOWNLOAD_URL")); custom != "" {
		return []string{custom}, nil
	}

	// First try GitHub Releases API to match exact asset filename.
	if rel == nil {
		tagURL := fmt.Sprintf("%s/repos/%s/releases/tags/v%s", m.githubAPIBase(), m.cpaRepo(), ver)
		if fetched, err := m.fetchGitHubRelease(ctx, tagURL); err == nil {
			rel = fetched
		}
	}
	if rel != nil && len(rel.Assets) > 0 {
		if matched := matchReleaseAsset(rel.Assets, goos, goarch); matched != "" {
			return []string{matched}, nil
		}
	}

	// Deterministic fallback URLs matching CLIProxyAPI release naming conventions.
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	archAliases := archCandidates(goarch)
	urls := make([]string, 0, len(archAliases)*2)
	for _, arch := range archAliases {
		urls = append(urls, fmt.Sprintf("%s/%s/releases/download/v%s/CLIProxyAPI_%s_%s_%s.%s",
			m.githubBase(), m.cpaRepo(), ver, ver, goos, arch, ext))
		urls = append(urls, fmt.Sprintf("%s/%s/releases/download/v%s/CLIProxyAPI_v%s_%s_%s.%s",
			m.githubBase(), m.cpaRepo(), ver, ver, goos, arch, ext))
	}
	return urls, nil
}

func archCandidates(goarch string) []string {
	switch strings.ToLower(goarch) {
	case "amd64":
		return []string{"amd64", "x86_64"}
	case "arm64":
		return []string{"arm64", "aarch64"}
	default:
		return []string{goarch}
	}
}

func matchReleaseAsset(assets []githubAsset, goos, goarch string) string {
	osTokens := []string{strings.ToLower(goos)}
	if goos == "darwin" {
		osTokens = append(osTokens, "macos")
	}
	archTokens := archCandidates(goarch)

	bestScore := -1
	bestURL := ""
	for _, a := range assets {
		name := strings.ToLower(a.Name)
		if !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".tgz") && !strings.HasSuffix(name, ".zip") {
			continue
		}
		if strings.Contains(name, "checksum") || strings.Contains(name, "sha256") || strings.Contains(name, "plus") || strings.Contains(name, "no-plugin") || strings.Contains(name, "no_plugin") {
			continue
		}
		osOK := false
		for _, tok := range osTokens {
			if strings.Contains(name, "_"+tok+"_") || strings.Contains(name, "-"+tok+"-") || strings.Contains(name, tok) {
				osOK = true
				break
			}
		}
		if !osOK {
			continue
		}
		archOK := false
		for _, tok := range archTokens {
			if strings.Contains(name, tok) {
				archOK = true
				break
			}
		}
		if !archOK {
			continue
		}
		score := 1
		if strings.Contains(name, "cliproxyapi") {
			score += 3
		}
		// Prefer standard glibc / default build over musl/static variants if both exist.
		if !strings.Contains(name, "musl") {
			score += 2
		}
		if goos == "windows" && strings.HasSuffix(name, ".zip") {
			score += 2
		}
		if goos != "windows" && (strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz")) {
			score += 2
		}
		if score > bestScore {
			bestScore = score
			bestURL = a.BrowserDownloadURL
		}
	}
	return bestURL
}

func (m *Manager) downloadToTemp(ctx context.Context, url, tmpDir string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "cpa-pool-cpamanager")
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}

	archiveType := "tar.gz"
	lowerURL := strings.ToLower(url)
	if strings.HasSuffix(lowerURL, ".zip") {
		archiveType = "zip"
	} else if !strings.HasSuffix(lowerURL, ".tar.gz") && !strings.HasSuffix(lowerURL, ".tgz") {
		archiveType = "raw"
	}

	archivePath := filepath.Join(tmpDir, "download."+archiveType)
	f, err := os.Create(archivePath)
	if err != nil {
		return "", "", err
	}
	_, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxArchiveExtractSize))
	closeErr := f.Close()
	if copyErr != nil {
		return "", "", copyErr
	}
	if closeErr != nil {
		return "", "", closeErr
	}
	return archivePath, archiveType, nil
}

func extractCPABinary(archivePath, archiveType, goos, tmpDir string) (string, error) {
	wantName := CPABinaryNameForOS(goos)
	outPath := filepath.Join(tmpDir, wantName)

	switch archiveType {
	case "raw":
		if err := copyFile(archivePath, outPath, 0o755); err != nil {
			return "", err
		}
		return outPath, nil

	case "tar.gz":
		f, err := os.Open(archivePath)
		if err != nil {
			return "", err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", fmt.Errorf("gzip open: %w", err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return "", fmt.Errorf("tar read: %w", err)
			}
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			base := filepath.Base(hdr.Name)
			if isCPABinaryFileName(base, goos) {
				out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
				if err != nil {
					return "", err
				}
				_, copyErr := io.Copy(out, io.LimitReader(tr, maxArchiveExtractSize))
				closeErr := out.Close()
				if copyErr != nil {
					return "", copyErr
				}
				if closeErr != nil {
					return "", closeErr
				}
				return outPath, nil
			}
		}
		return "", fmt.Errorf("未在 tar.gz 压缩包中找到 %s", wantName)

	case "zip":
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			return "", fmt.Errorf("zip open: %w", err)
		}
		defer zr.Close()
		for _, zf := range zr.File {
			if zf.FileInfo().IsDir() {
				continue
			}
			base := filepath.Base(zf.Name)
			if isCPABinaryFileName(base, goos) {
				rc, err := zf.Open()
				if err != nil {
					return "", err
				}
				out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
				if err != nil {
					_ = rc.Close()
					return "", err
				}
				_, copyErr := io.Copy(out, io.LimitReader(rc, maxArchiveExtractSize))
				_ = rc.Close()
				closeErr := out.Close()
				if copyErr != nil {
					return "", copyErr
				}
				if closeErr != nil {
					return "", closeErr
				}
				return outPath, nil
			}
		}
		return "", fmt.Errorf("未在 zip 压缩包中找到 %s", wantName)

	default:
		return "", fmt.Errorf("unsupported archive type %q", archiveType)
	}
}

func isCPABinaryFileName(base, goos string) bool {
	lower := strings.ToLower(strings.TrimSpace(base))
	if goos == "windows" {
		return lower == "cli-proxy-api.exe" || lower == "cliproxyapi.exe"
	}
	return lower == "cli-proxy-api" || lower == "cliproxyapi"
}

// InstallRouterPluginBinary ensures cpa-pool-router.<so|dylib|dll> exists in pluginsDir.
// Resolution order:
//  1. Explicit env CPA_POOL_ROUTER_PLUGIN_PATH
//  2. Pre-packaged file next to cpa-pool executable (<exeDir>/cpa-pool-router.<ext> or <exeDir>/plugins/...)
//  3. Existing non-empty plugin file already inside pluginsDir (unless force=true)
//  4. Local source build from <repoRoot>/cpa-pool-router if present (requires Go + C compiler)
func (m *Manager) InstallRouterPluginBinary(ctx context.Context, pluginsDir, repoRoot string, force bool) (pluginPath string, source string, err error) {
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		return "", "", err
	}
	fileName := PluginFileNameForOS(m.targetOS())
	destPath := filepath.Join(pluginsDir, fileName)

	// 1. Explicit env override
	if explicit := strings.TrimSpace(os.Getenv("CPA_POOL_ROUTER_PLUGIN_PATH")); explicit != "" {
		if info, statErr := os.Stat(explicit); statErr == nil && !info.IsDir() && info.Size() > 0 {
			if filepath.Clean(explicit) != filepath.Clean(destPath) {
				if err := copyFile(explicit, destPath, 0o755); err != nil {
					return "", "", err
				}
			}
			return destPath, "env:" + explicit, nil
		}
	}

	// 2. Adjacent to executable
	exeDir := m.executableDir()
	adjacentCandidates := []string{
		filepath.Join(exeDir, fileName),
		filepath.Join(exeDir, "plugins", fileName),
	}
	for _, cand := range adjacentCandidates {
		if filepath.Clean(cand) == filepath.Clean(destPath) {
			continue
		}
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() && info.Size() > 0 {
			if err := copyFile(cand, destPath, 0o755); err != nil {
				return "", "", err
			}
			return destPath, "bundled:" + cand, nil
		}
	}

	// 3. Existing plugin already installed (skip rebuild unless forced)
	if !force {
		if info, statErr := os.Stat(destPath); statErr == nil && !info.IsDir() && info.Size() > 0 {
			return destPath, "existing", nil
		}
	}

	// 4. Local source build if repo cpa-pool-router directory exists
	srcCandidates := []string{}
	if strings.TrimSpace(repoRoot) != "" {
		srcCandidates = append(srcCandidates, filepath.Join(repoRoot, RouterPluginName))
	}
	if cwd, cwdErr := os.Getwd(); cwdErr == nil {
		srcCandidates = append(srcCandidates,
			filepath.Join(cwd, RouterPluginName),
			filepath.Join(filepath.Dir(cwd), RouterPluginName),
		)
	}
	for _, srcDir := range srcCandidates {
		if _, statErr := os.Stat(filepath.Join(srcDir, "go.mod")); statErr == nil {
			if _, lookErr := exec.LookPath("go"); lookErr == nil {
				tmpOut := filepath.Join(pluginsDir, fileName+".tmp")
				buildCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				cmd := exec.CommandContext(buildCtx, "go", "build", "-buildmode=c-shared", "-o", tmpOut, ".")
				cmd.Dir = srcDir
				cmd.Env = append(os.Environ(), "CGO_ENABLED=1")
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				cmd.Stdout = &stderr
				runErr := cmd.Run()
				cancel()
				if runErr == nil {
					_ = os.Remove(strings.TrimSuffix(tmpOut, filepath.Ext(tmpOut)) + ".h")
					if err := atomicReplaceFile(tmpOut, destPath); err != nil {
						return "", "", err
					}
					return destPath, "built:" + srcDir, nil
				}
				_ = os.Remove(tmpOut)
				return "", "", fmt.Errorf(m.t("本地编译 %s 失败: %w (%s)", "failed to build %s locally: %w (%s)"), fileName, runErr, strings.TrimSpace(stderr.String()))
			}
		}
	}

	// 5. Fallback: if existing file exists even on force when no other source available
	if info, statErr := os.Stat(destPath); statErr == nil && !info.IsDir() && info.Size() > 0 {
		return destPath, "existing", nil
	}

	return "", "", errors.New(m.tf(
		"未找到路由插件 %s。请将对应平台的 %s 放在 cpa-pool 同级目录（或 %s）后重新执行，或设置 CPA_POOL_ROUTER_PLUGIN_PATH",
		"router plugin %s not found. Place %s next to cpa-pool (or in %s) and retry, or set CPA_POOL_ROUTER_PLUGIN_PATH",
		fileName, fileName, pluginsDir,
	))
}

func atomicReplaceFile(srcPath, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	backupPath := destPath + ".bak"
	hadOld := false
	if _, err := os.Stat(destPath); err == nil {
		hadOld = true
		_ = os.Remove(backupPath)
		if err := os.Rename(destPath, backupPath); err != nil {
			return fmt.Errorf("backup existing file %s: %w", destPath, err)
		}
	}
	if err := os.Rename(srcPath, destPath); err != nil {
		// Cross-device rename fallback via copy.
		if copyErr := copyFile(srcPath, destPath, 0o755); copyErr != nil {
			if hadOld {
				_ = os.Rename(backupPath, destPath)
			}
			return fmt.Errorf("replace %s: %w (copy fallback: %v)", destPath, err, copyErr)
		}
		_ = os.Remove(srcPath)
	}
	if hadOld {
		_ = os.Remove(backupPath)
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
