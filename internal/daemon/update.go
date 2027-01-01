package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"daed-next/internal/model"
)

const releaseAPI = "https://api.github.com/repos/daeuniverse/dae/releases/latest"
const daemonInit = "/etc/init.d/dae"
const coreMaxSize = 96 << 20

var (
	stableCoreVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	dgstSHA256Pattern = regexp.MustCompile(`(?i)SHA2-256\s*=\s*([0-9a-f]{64})`)
	releaseTagInURL   = regexp.MustCompile(`/releases/download/(v[0-9]+\.[0-9]+\.[0-9]+)/`)
)

type CoreRelease struct {
	Installed   bool   `json:"installed"`
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	URL         string `json:"url"`
	Available   bool   `json:"available"`
	Installable bool   `json:"installable"`
	assetURL    string
	digest      string
}

func (m *Manager) setCoreInstallState(installing bool, step string) {
	m.mu.Lock()
	m.coreInstalling = installing
	m.coreInstallStep = step
	showConsole := m.consoleProgress && step != ""
	m.mu.Unlock()
	if showConsole {
		fmt.Printf("  [进度] %s\n", step)
	}
}

// CoreInstallStep returns the current stage for the command-line installer.
func (m *Manager) CoreInstallStep() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.coreInstallStep
}

func (m *Manager) targetInstallDaeBin() (string, bool) {
	if binPath, found := m.resolveDaeBin(); found {
		return binPath, true
	}
	m.mu.Lock()
	configured := strings.TrimSpace(m.daeBin)
	m.mu.Unlock()
	if configured == "" || configured == "dae" || configured == "/usr/bin/dae" {
		return "/usr/bin/dae", false
	}
	if configured == "/usr/local/bin/dae" {
		return "/usr/local/bin/dae", false
	}
	return configured, false
}

func parseDgstSHA256(raw string) (string, bool) {
	if m := dgstSHA256Pattern.FindStringSubmatch(raw); len(m) == 2 {
		return strings.ToLower(m[1]), true
	}
	if hexVal, err := parseFirstSHA256Hex(raw); err == nil {
		return hexVal, true
	}
	return "", false
}

// resolveCoreViaMirrorConsensus queries multiple independent operators concurrently for the official `.dgst` file
// and requires at least two distinct operators to agree on the exact 64-char SHA-256 digest before trusting it.
func resolveCoreViaMirrorConsensus(ctx context.Context, assetName string) (tag string, digest string, err error) {
	if assetName == "" {
		return "", "", fmt.Errorf("当前架构无可用发行包")
	}
	dgstOrig := "https://github.com/daeuniverse/dae/releases/latest/download/" + assetName + ".dgst"
	candidates := buildGitHubAssetCandidates(dgstOrig, true)
	type dgstRes struct {
		hash     string
		tag      string
		operator string
	}
	subCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	ch := make(chan dgstRes, len(candidates))
	for _, urlStr := range candidates {
		op := mirrorOperatorOf(hostOfURL(urlStr))
		go func(u, operator string) {
			body, finalURL, fetchErr := fetchGitHubSingleURL(subCtx, u, 8*time.Second)
			if fetchErr != nil {
				ch <- dgstRes{}
				return
			}
			rawBytes, readErr := io.ReadAll(io.LimitReader(body, 8192))
			body.Close()
			if readErr != nil {
				ch <- dgstRes{}
				return
			}
			if h, ok := parseDgstSHA256(string(rawBytes)); ok {
				var t string
				if m := releaseTagInURL.FindStringSubmatch(finalURL); len(m) == 2 {
					t = m[1]
				}
				ch <- dgstRes{hash: h, tag: t, operator: operator}
				return
			}
			ch <- dgstRes{}
		}(urlStr, op)
	}

	opsByHash := map[string]map[string]bool{}
	tagByHash := map[string]string{}
	var agreedHash string
	for i := 0; i < len(candidates); i++ {
		res := <-ch
		if res.hash == "" {
			continue
		}
		if opsByHash[res.hash] == nil {
			opsByHash[res.hash] = map[string]bool{}
		}
		opsByHash[res.hash][res.operator] = true
		if res.tag != "" && tagByHash[res.hash] == "" {
			tagByHash[res.hash] = res.tag
		}
		if len(opsByHash[res.hash]) >= 2 {
			agreedHash = res.hash
			cancel()
			break
		}
	}
	if agreedHash == "" {
		return "", "", fmt.Errorf("无法从官方 API 及独立备用镜像获取一致的内核 SHA-256 校验值")
	}
	return tagByHash[agreedHash], agreedHash, nil
}

// The separate counters build is an explicit local upload. Keep online
// releases restricted to official stable tags and compare against its base.
const usageCoreVersion = "v2.1.3-daestudio.1"

func coreBaseVersion(version string) string {
	if version == usageCoreVersion {
		return "v2.1.3"
	}
	return version
}

func validCoreInstall(version, expected string, online bool) bool {
	if !online && expected == "" && version == usageCoreVersion {
		return true
	}
	// Independent mirrors can agree on a digest without exposing a tag.
	// In that case the verified download must still be a stable release.
	return stableCoreVersion.MatchString(version) &&
		(version == expected || !online && expected == "" || online && expected == "latest")
}

func (m *Manager) CheckCore(ctx context.Context) (CoreRelease, error) {
	targetBin, found := m.targetInstallDaeBin()
	current := "未安装"
	if found {
		out, err := runCommand(5*time.Second, targetBin, "--version")
		if err != nil {
			return CoreRelease{}, fmt.Errorf("读取 dae 版本失败: %w", err)
		}
		if _, err := fmt.Sscanf(string(out), "dae version %s", &current); err != nil {
			return CoreRelease{}, fmt.Errorf("无法识别当前 dae 版本")
		}
	}

	assetName := coreAssetName()
	base := "https://github.com/daeuniverse/dae/releases/"
	bareWAN := detectDaePID() == 0

	var latestTag, assetDigest, assetDownloadURL string
	var apiErr error

	tryOfficialAPI := func(timeout time.Duration) {
		apiCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		body, _, err := fetchGitHubSingleURL(apiCtx, releaseAPI, timeout)
		if err != nil {
			apiErr = err
			return
		}
		defer body.Close()
		var release struct {
			Tag    string `json:"tag_name"`
			Assets []struct {
				Name   string `json:"name"`
				Digest string `json:"digest"`
			} `json:"assets"`
		}
		if decErr := json.NewDecoder(io.LimitReader(body, 2<<20)).Decode(&release); decErr == nil && stableCoreVersion.MatchString(release.Tag) {
			latestTag = release.Tag
			for _, asset := range release.Assets {
				if asset.Name == assetName && strings.HasPrefix(asset.Digest, "sha256:") {
					d := strings.ToLower(strings.TrimPrefix(asset.Digest, "sha256:"))
					if raw, hexErr := hex.DecodeString(d); hexErr == nil && len(raw) == sha256.Size {
						assetDigest = d
						assetDownloadURL = base + "download/" + release.Tag + "/" + assetName
					}
					break
				}
			}
		}
	}

	tryMirrors := func() error {
		fbTag, fbDigest, fbErr := resolveCoreViaMirrorConsensus(ctx, assetName)
		if fbErr != nil {
			return fbErr
		}
		assetDigest = fbDigest
		if fbTag != "" {
			latestTag = fbTag
			assetDownloadURL = base + "download/" + fbTag + "/" + assetName
		} else {
			latestTag = "latest"
			assetDownloadURL = base + "latest/download/" + assetName
		}
		return nil
	}

	if bareWAN && assetName != "" {
		// On a bare router with no active proxy, query multi-mirror consensus concurrently first (~2s)
		// instead of stalling up to 12s on blocked api.github.com.
		if fbErr := tryMirrors(); fbErr != nil {
			tryOfficialAPI(6 * time.Second)
			if latestTag == "" || assetDigest == "" {
				if apiErr != nil {
					return CoreRelease{}, apiErr
				}
				return CoreRelease{}, fbErr
			}
		}
	} else {
		tryOfficialAPI(8 * time.Second)
		if latestTag == "" || (assetName != "" && assetDigest == "") {
			if fbErr := tryMirrors(); fbErr != nil {
				if apiErr != nil {
					return CoreRelease{}, apiErr
				}
				return CoreRelease{}, fbErr
			}
		}
	}

	tagURL := base + "latest"
	if stableCoreVersion.MatchString(latestTag) {
		tagURL = base + "tag/" + latestTag
	}
	result := CoreRelease{
		Installed: found,
		Current:   current,
		Latest:    latestTag,
		URL:       tagURL,
		assetURL:  assetDownloadURL,
		digest:    assetDigest,
	}
	if !found {
		result.Available = true
	} else if current = coreBaseVersion(current); stableCoreVersion.MatchString(current) && stableCoreVersion.MatchString(latestTag) {
		var a, b [3]int
		fmt.Sscanf(current, "v%d.%d.%d", &a[0], &a[1], &a[2])
		fmt.Sscanf(latestTag, "v%d.%d.%d", &b[0], &b[1], &b[2])
		for i := range a {
			if a[i] != b[i] {
				result.Available = b[i] > a[i]
				break
			}
		}
	}

	allowedPath := targetBin == "/usr/bin/dae" || targetBin == "/usr/local/bin/dae"
	result.Installable = result.Available && result.assetURL != "" && result.digest != "" && !m.mockMode &&
		allowedPath && (!found || !isPackagedCore())
	return result, nil
}

func isPackagedCore() bool {
	if opkgPath, err := exec.LookPath("opkg"); err == nil {
		out, cmdErr := runCommand(3*time.Second, opkgPath, "status", "dae")
		if cmdErr == nil && strings.Contains(string(out), " installed") {
			return true
		}
	}
	if apkPath, err := exec.LookPath("apk"); err == nil {
		if _, cmdErr := runCommand(3*time.Second, apkPath, "info", "-e", "dae"); cmdErr == nil {
			return true
		}
	}
	return false
}

func fetchCore(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	return fetchGitHubRelease(ctx, rawURL)
}

func (m *Manager) InstallCore(ctx context.Context, version string) (resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if !m.coreMu.TryLock() {
		return fmt.Errorf("内核与分流数据库正在后台自动下载安装中，请等待当前任务完成")
	}
	defer m.coreMu.Unlock()

	m.setCoreInstallState(true, "正在查询官方最新稳定版 dae 内核信息…")
	defer func() {
		if resultErr != nil {
			m.setCoreInstallState(false, "安装失败："+resultErr.Error())
			m.appendLog("error", "内核运行环境安装失败: "+resultErr.Error())
		} else {
			m.setCoreInstallState(false, "")
		}
	}()

	if err := m.requireBTF(); err != nil {
		return err
	}
	if err := checkDownloadSpace(); err != nil {
		return err
	}
	release, err := m.CheckCore(ctx)
	if err != nil && ctx.Err() == nil && !m.IsCoreInstalled() && (version == "" || version == "latest") {
		if fallback, ok := bundledCoreRelease(); ok && !m.mockMode && !isPackagedCore() && (m.daeBin == "dae" || m.daeBin == "/usr/bin/dae" || m.daeBin == "/usr/local/bin/dae") {
			release = fallback
			err = nil
			m.appendLog("warn", "版本查询失败，使用安装包锁定的官方版本 "+fallback.Latest)
		}
	}
	if err != nil {
		m.appendLog("error", "查询官方 dae 内核版本失败: "+err.Error())
		return err
	}
	if !release.Installable || (version != "" && version != "latest" && release.Latest != "latest" && version != release.Latest) {
		return fmt.Errorf("该版本当前不可安装，请重新检查")
	}

	targetBin, hadPrevious := m.targetInstallDaeBin()
	if err := os.MkdirAll(filepath.Dir(targetBin), 0o755); err != nil {
		return err
	}

	// Stage the compressed archive in RAM (/tmp) so flash storage on embedded routers is not exhausted.
	dlDir, err := os.MkdirTemp("", "daestudio-core-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dlDir)

	dir, err := os.MkdirTemp(filepath.Dir(targetBin), ".daestudio-core-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	candidate := filepath.Join(dir, "dae")
	if err := m.stageCoreWithFallback(ctx, release, filepath.Join(dlDir, "release.zip"), candidate); err != nil {
		m.appendLog("error", "下载 dae 内核失败: "+err.Error())
		return err
	}

	return m.publishCore(ctx, release, targetBin, hadPrevious, dir, candidate, true)
}
func (m *Manager) publishCore(ctx context.Context, release CoreRelease, targetBin string, hadPrevious bool, dir, candidate string, online bool) error {
	out, err := runCommand(8*time.Second, candidate, "--version")
	var installedVersion string
	fmt.Sscanf(string(out), "dae version %s", &installedVersion)
	if err != nil || !validCoreInstall(installedVersion, release.Latest, online) {
		return fmt.Errorf("下载的内核无法运行或版本不符 (%s)", installedVersion)
	}

	// Ensure geoip.dat and geosite.dat exist before running `dae validate -c config.dae` on fresh installs!
	geoSt := m.InspectGeoData(model.DefaultGeoDataConfig())
	if online && (!geoSt.GeoIP.Exists || !geoSt.GeoSite.Exists) {
		m.setCoreInstallState(true, "正在从加速 CDN 自动下载并校验 geoip.dat / geosite.dat 分流库…")
		m.appendLog("info", "检测到缺失 GeoIP / GeoSite 分流数据库，正在自动下载补齐…")
		if _, geoErr := m.UpdateGeoData(ctx, model.DefaultGeoDataConfig(), "all"); geoErr != nil {
			m.appendLog("error", "自动补齐分流数据库失败: "+geoErr.Error())
			return fmt.Errorf("自动补齐 geoip.dat / geosite.dat 失败: %w", geoErr)
		}
	}

	m.setCoreInstallState(true, "正在执行内核配置兼容预检与服务注册…")
	if _, cfgErr := os.Stat(m.configPath); cfgErr == nil {
		if valOut, valErr := runCommand(30*time.Second, candidate, "validate", "-c", m.configPath); valErr != nil {
			return fmt.Errorf("新版内核未通过现有配置校验: %w %s", valErr, strings.TrimSpace(string(valOut)))
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()

	backup := targetBin + ".daestudio-previous"
	if hadPrevious {
		previous, openErr := os.Open(targetBin)
		if openErr != nil {
			return openErr
		}
		backupStage := filepath.Join(dir, "previous")
		writeErr := writeCoreFile(backupStage, previous, 0o755)
		previous.Close()
		if writeErr != nil {
			return writeErr
		}
		if err := os.Rename(backupStage, backup); err != nil {
			return err
		}
	}

	wasRunning := detectDaePID() > 0
	if err := os.Rename(candidate, targetBin); err != nil {
		return err
	}
	m.mu.Lock()
	m.daeBin = targetBin
	m.mu.Unlock()

	if svcErr := m.EnsureServiceScripts(targetBin); svcErr != nil {
		m.appendLog("warn", svcErr.Error())
	}

	if !wasRunning {
		if hadPrevious {
			_ = os.Remove(backup)
		}
		m.appendLog("info", fmt.Sprintf("已成功安装 dae %s 至 %s（含自启服务与分流数据库）", installedVersion, targetBin))
		return nil
	}
	if err := m.restartUpdatedCore(targetBin); err != nil {
		if hadPrevious {
			if rollbackErr := os.Rename(backup, targetBin); rollbackErr != nil {
				return fmt.Errorf("新版启动失败，恢复旧文件失败: %w", rollbackErr)
			}
			if rollbackErr := m.restartUpdatedCore(targetBin); rollbackErr != nil {
				return fmt.Errorf("已恢复旧文件，服务启动失败: %w", rollbackErr)
			}
			return fmt.Errorf("新版启动失败，已恢复旧内核: %w", err)
		}
		return fmt.Errorf("内核启动失败: %w", err)
	}
	if hadPrevious {
		_ = os.Remove(backup)
	}
	m.appendLog("info", fmt.Sprintf("已升级并重启 dae %s", installedVersion))
	return nil
}

// BootstrapEnvironment ensures service scripts, dae core binary, and geoip.dat/geosite.dat are all ready.
// Invoked by `daed-next -bootstrap-env` during package installation or background startup check.
func (m *Manager) BootstrapEnvironment(ctx context.Context) error {
	if m.mockMode || runtime.GOOS != "linux" {
		return nil
	}
	m.mu.Lock()
	m.consoleProgress = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.consoleProgress = false
		m.mu.Unlock()
	}()
	targetBin, found := m.targetInstallDaeBin()
	if err := m.EnsureServiceScripts(targetBin); err != nil {
		fmt.Printf("[自检] 提示: %v\n", err)
	}
	if !found {
		fmt.Printf("[自检] 未检测到 %s 内核，正在依次尝试下载源并校验安装 dae 内核与分流库...\n", targetBin)
		if err := m.InstallCore(ctx, "latest"); err != nil {
			return err
		}
		fmt.Printf("[自检] 已成功安装 dae 内核 -> %s\n", targetBin)
	} else {
		fmt.Printf("[自检] 已检测到 dae 内核 (%s)\n", targetBin)
	}

	geoSt := m.InspectGeoData(model.DefaultGeoDataConfig())
	if !geoSt.GeoIP.Exists || !geoSt.GeoSite.Exists {
		fmt.Printf("[自检] 正在自动下载并校验 geoip.dat / geosite.dat 分流数据库...\n")
		if _, err := m.UpdateGeoData(ctx, model.DefaultGeoDataConfig(), "all"); err != nil {
			return fmt.Errorf("下载分流数据库失败: %w", err)
		}
		fmt.Printf("[自检] geoip.dat / geosite.dat 分流数据库已就绪\n")
	} else {
		fmt.Printf("[自检] 分流数据库已就绪 (%s)\n", geoSt.Dir)
	}
	return nil
}

func (m *Manager) restartUpdatedCore(targetBin string) error {
	m.mu.Lock()
	ownsChild := m.cmd != nil
	m.mu.Unlock()

	if ownsChild {
		if err := m.Stop(); err != nil {
			return err
		}
		if err := m.startCurrentConfig(); err != nil {
			return err
		}
	} else if _, err := os.Stat(daemonInit); err == nil {
		if _, err := runCommand(25*time.Second, daemonInit, "restart"); err != nil {
			return err
		}
	} else if !isOpenWrtHost() && hasSystemdDaeUnit() {
		if _, err := runCommand(25*time.Second, "systemctl", "restart", "dae"); err != nil {
			return err
		}
	} else {
		return fmt.Errorf("未检测到系统服务管理脚本")
	}

	target, err := os.Stat(targetBin)
	if err != nil {
		return err
	}
	var lastPID int
	for i := 0; i < 15; i++ {
		time.Sleep(time.Second)
		pid := detectDaePID()
		if pid <= 0 {
			lastPID = 0
			continue
		}
		proc, err := os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
		if err == nil && os.SameFile(target, proc) {
			if lastPID == pid {
				return nil
			}
			lastPID = pid
		} else {
			lastPID = 0
		}
	}
	return fmt.Errorf("未检测到更新后的 dae 进程")
}

func (m *Manager) stageCoreWithFallback(ctx context.Context, release CoreRelease, archive, candidate string) error {
	candidates := coreURLs(ctx, release)
	var lastErr error
	for idx, u := range candidates {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = os.Remove(archive)
		_ = os.Remove(candidate)
		host := hostOfURL(u)
		m.setCoreInstallState(true, fmt.Sprintf("正在下载 dae %s 内核 (线路 %d/%d: %s)…", release.Latest, idx+1, len(candidates), host))
		if err := stageCoreFromURL(ctx, u, release.digest, archive, candidate); err == nil {
			m.appendLog("info", fmt.Sprintf("已通过 %s 完成 dae %s 下载与 SHA-256 校验", host, release.Latest))
			return nil
		} else {
			lastErr = err
			m.appendLog("warn", fmt.Sprintf("内核下载线路 %s 未成功，自动切换下一备用源: %v", host, err))
		}
	}
	return fmt.Errorf("全部 %d 条下载线路均未成功，最后错误: %w", len(candidates), lastErr)
}

func stageCoreFromURL(ctx context.Context, assetURL, expectedDigest, archive, candidate string) error {
	if opts, _ := ctx.Value(coreRouteKey{}).(routeOptions); opts.proxy != nil {
		cmd := exec.CommandContext(ctx, "curl", "-q", "-fsSL", "--proto", "=https", "--proto-redir", "=https", "--max-redirs", "5", "--connect-timeout", "8", "--max-time", "90", "--speed-limit", "24576", "--speed-time", "12", "--max-filesize", "100663296", "-x", opts.proxy.String(), "--output", archive, "--", assetURL)
		if out, e := cmd.CombinedOutput(); e != nil {
			return fmt.Errorf("代理下载失败：%w %s", e, strings.TrimSpace(string(out)))
		}
		f, e := os.Open(archive)
		if e != nil {
			return e
		}
		defer f.Close()
		h := sha256.New()
		n, e := io.Copy(h, io.LimitReader(f, coreMaxSize+1))
		if e != nil {
			return e
		}
		if n > coreMaxSize || hex.EncodeToString(h.Sum(nil)) != expectedDigest {
			return fmt.Errorf("发行包大小或 SHA-256 校验失败")
		}
		return extractCore(archive, candidate)
	}
	body, _, err := fetchGitHubSingleURL(ctx, assetURL, 90*time.Second)
	if err != nil {
		return err
	}
	defer body.Close()
	digest := sha256.New()
	if err := writeCoreFile(archive, io.TeeReader(body, digest), 0o600); err != nil {
		return err
	}
	if hex.EncodeToString(digest.Sum(nil)) != expectedDigest {
		return fmt.Errorf("发行包 SHA-256 校验未通过")
	}
	return extractCore(archive, candidate)
}

func writeCoreFile(path string, r io.Reader, mode os.FileMode) error {
	return writeSyncedFile(path, r, mode, coreMaxSize)
}

func coreAssetName() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	switch runtime.GOARCH {
	case "arm64":
		return "dae-linux-arm64.zip"
	case "amd64":
		return "dae-linux-x86_64.zip"
	case "386":
		return "dae-linux-x86_32.zip"
	}
	return ""
}
