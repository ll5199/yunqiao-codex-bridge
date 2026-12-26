package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	videoRuntimeManifestFile = "manifest.json"
	videoRuntimeStateMissing = "not_installed"
	videoRuntimeStateWorking = "installing"
	videoRuntimeStateReady   = "ready"
	videoRuntimeStateError   = "error"
)

var (
	videoPythonDownloadURLs = []string{
		"https://registry.npmmirror.com/-/binary/python/3.11.9/python-3.11.9-embed-amd64.zip",
		"https://www.python.org/ftp/python/3.11.9/python-3.11.9-embed-amd64.zip",
	}
	videoGetPipDownloadURLs = []string{
		"https://index.velyn65.com/download/get-pip.py",
		"https://bootstrap.pypa.io/get-pip.py",
	}
	videoPyPIMirrorURLs = []string{
		"https://mirrors.aliyun.com/pypi/simple/",
		"https://mirrors.cloud.tencent.com/pypi/simple/",
		"https://pypi.tuna.tsinghua.edu.cn/simple/",
		"https://pypi.org/simple/",
	}
	videoFFmpegDownloadURLs = []string{
		"https://index.velyn65.com/download/ffmpeg-win64-essentials.zip",
		"https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip",
		"https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-win64-gpl.zip",
	}
	videoPythonPackages = []string{
		"opencv-python-headless",
		"numpy",
		"scipy",
		"pillow",
	}
)

type videoRuntimeManifest struct {
	SchemaVersion int               `json:"schema_version"`
	InstalledAt   string            `json:"installed_at"`
	PythonVersion string            `json:"python_version"`
	FFmpegVersion string            `json:"ffmpeg_version"`
	Packages      map[string]string `json:"packages"`
}

type videoRuntimeStatus struct {
	Installed     bool              `json:"installed"`
	Installing    bool              `json:"installing"`
	State         string            `json:"state"`
	Progress      int               `json:"progress"`
	Stage         string            `json:"stage"`
	Message       string            `json:"message"`
	PythonVersion string            `json:"pythonVersion"`
	FFmpegVersion string            `json:"ffmpegVersion"`
	Packages      map[string]string `json:"packages"`
	InstallDir    string            `json:"installDir"`
	DiskUsageMB   float64           `json:"diskUsageMB"`
	PathSynced    bool              `json:"pathSynced"`
	Error         string            `json:"error"`
}

type videoRuntimeManager struct {
	mu          sync.Mutex
	installDir  string
	status      videoRuntimeStatus
	cancel      context.CancelFunc
	onChange    func(videoRuntimeStatus)
	httpClient  *http.Client
	pythonURLs  []string
	getPipURLs  []string
	pypiMirrors []string
	ffmpegURLs  []string
	syncPathFn  func(installDir string, enable bool) error
}

func newVideoRuntimeManager(installDir string, onChange func(videoRuntimeStatus)) *videoRuntimeManager {
	if strings.TrimSpace(installDir) == "" {
		installDir = videoRuntimeBaseDir()
	}
	m := &videoRuntimeManager{
		installDir: installDir,
		onChange:   onChange,
		httpClient: &http.Client{
			Timeout: 0, // per-request context controls timeout/cancellation
		},
		pythonURLs:  append([]string(nil), videoPythonDownloadURLs...),
		getPipURLs:  append([]string(nil), videoGetPipDownloadURLs...),
		pypiMirrors: append([]string(nil), videoPyPIMirrorURLs...),
		ffmpegURLs:  append([]string(nil), videoFFmpegDownloadURLs...),
		syncPathFn:  syncVideoRuntimeUserPath,
	}
	m.status = m.detectLocked()
	return m
}

func (m *videoRuntimeManager) InstallDir() string {
	return m.installDir
}

func videoRuntimePaths(installDir string) (pythonDir, scriptsDir, ffmpegBinDir, pythonExe, ffmpegExe, ffprobeExe string) {
	pythonDir = filepath.Join(installDir, "python")
	scriptsDir = filepath.Join(pythonDir, "Scripts")
	ffmpegBinDir = filepath.Join(installDir, "ffmpeg", "bin")
	pythonExe = filepath.Join(pythonDir, "python.exe")
	ffmpegExe = filepath.Join(ffmpegBinDir, "ffmpeg.exe")
	ffprobeExe = filepath.Join(ffmpegBinDir, "ffprobe.exe")
	return
}

func videoRuntimePathEntries(installDir string) []string {
	pythonDir, scriptsDir, ffmpegBinDir, _, _, _ := videoRuntimePaths(installDir)
	return []string{pythonDir, scriptsDir, ffmpegBinDir}
}

func (m *videoRuntimeManager) Status() videoRuntimeStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneVideoRuntimeStatus(m.status)
}

func (m *videoRuntimeManager) RefreshStatus() videoRuntimeStatus {
	m.mu.Lock()
	if m.status.Installing {
		st := cloneVideoRuntimeStatus(m.status)
		m.mu.Unlock()
		return st
	}
	m.status = m.detectLocked()
	st := cloneVideoRuntimeStatus(m.status)
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(st)
	}
	return st
}

func (m *videoRuntimeManager) EnsurePathSyncedIfInstalled() bool {
	m.mu.Lock()
	installed := m.status.Installed && !m.status.Installing
	syncFn := m.syncPathFn
	dir := m.installDir
	m.mu.Unlock()
	if !installed || syncFn == nil {
		return false
	}
	if err := syncFn(dir, true); err != nil {
		videoRuntimeLog("video_runtime.path_sync_failed", err.Error())
		return false
	}
	m.mu.Lock()
	m.status.PathSynced = true
	m.mu.Unlock()
	return true
}

func (m *videoRuntimeManager) detectLocked() videoRuntimeStatus {
	base := videoRuntimeStatus{
		State:      videoRuntimeStateMissing,
		Stage:      "idle",
		Message:    "尚未安装本地视频渲染组件（按需下载，不占启动器本体体积）。",
		Packages:   map[string]string{},
		InstallDir: m.installDir,
	}
	manifestPath := filepath.Join(m.installDir, videoRuntimeManifestFile)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return base
	}
	var manifest videoRuntimeManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		base.Message = "组件清单损坏，请重新安装。"
		return base
	}
	_, _, _, pythonExe, ffmpegExe, _ := videoRuntimePaths(m.installDir)
	if !fileExists(pythonExe) || !fileExists(ffmpegExe) {
		base.Message = "组件文件不完整，请重新安装。"
		return base
	}
	pkgs := make(map[string]string, len(manifest.Packages))
	for k, v := range manifest.Packages {
		pkgs[k] = v
	}
	return videoRuntimeStatus{
		Installed:     true,
		Installing:    false,
		State:         videoRuntimeStateReady,
		Progress:      100,
		Stage:         "ready",
		Message:       "本地视频渲染组件已就绪，Codex 终端可直接调用 Python、OpenCV 与 FFmpeg。",
		PythonVersion: manifest.PythonVersion,
		FFmpegVersion: manifest.FFmpegVersion,
		Packages:      pkgs,
		InstallDir:    m.installDir,
		DiskUsageMB:   calculateDirSizeMB(m.installDir),
		PathSynced:    true,
	}
}

func (m *videoRuntimeManager) StartInstall(force bool) (videoRuntimeStatus, error) {
	m.mu.Lock()
	if m.status.Installing {
		st := cloneVideoRuntimeStatus(m.status)
		m.mu.Unlock()
		return st, nil
	}
	if m.status.Installed && !force {
		st := cloneVideoRuntimeStatus(m.status)
		m.mu.Unlock()
		return st, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.status = videoRuntimeStatus{
		Installed:  false,
		Installing: true,
		State:      videoRuntimeStateWorking,
		Progress:   2,
		Stage:      "preparing",
		Message:    "正在准备下载环境…",
		Packages:   map[string]string{},
		InstallDir: m.installDir,
	}
	st := cloneVideoRuntimeStatus(m.status)
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(st)
	}
	go m.runInstall(ctx)
	return st, nil
}

func (m *videoRuntimeManager) CancelInstall() videoRuntimeStatus {
	m.mu.Lock()
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return m.Status()
}

func (m *videoRuntimeManager) Uninstall() (videoRuntimeStatus, error) {
	m.mu.Lock()
	if m.status.Installing {
		st := cloneVideoRuntimeStatus(m.status)
		m.mu.Unlock()
		return st, errors.New("正在下载安装中，请先取消安装")
	}
	syncFn := m.syncPathFn
	dir := m.installDir
	m.mu.Unlock()

	if syncFn != nil {
		if err := syncFn(dir, false); err != nil {
			videoRuntimeLog("video_runtime.path_remove_failed", err.Error())
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return m.Status(), fmt.Errorf("卸载组件失败：%w", err)
	}
	videoRuntimeLog("video_runtime.uninstalled", dir)
	return m.RefreshStatus(), nil
}

func (m *videoRuntimeManager) updateProgress(progress int, stage, message string) {
	if progress < 0 {
		progress = 0
	}
	if progress > 100 {
		progress = 100
	}
	m.mu.Lock()
	m.status.Installing = true
	m.status.State = videoRuntimeStateWorking
	m.status.Progress = progress
	m.status.Stage = stage
	m.status.Message = message
	m.status.Error = ""
	st := cloneVideoRuntimeStatus(m.status)
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(st)
	}
}

func (m *videoRuntimeManager) finishInstall(st videoRuntimeStatus) {
	m.mu.Lock()
	m.cancel = nil
	m.status = st
	out := cloneVideoRuntimeStatus(st)
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(out)
	}
}

func (m *videoRuntimeManager) runInstall(ctx context.Context) {
	videoRuntimeLog("video_runtime.install_started", m.installDir)
	err := m.doInstall(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			videoRuntimeLog("video_runtime.install_canceled", m.installDir)
			m.mu.Lock()
			m.cancel = nil
			st := m.detectLocked()
			if !st.Installed {
				st.Message = "已取消本地视频渲染组件安装。"
			}
			m.status = st
			out := cloneVideoRuntimeStatus(st)
			cb := m.onChange
			m.mu.Unlock()
			if cb != nil {
				cb(out)
			}
			return
		}
		videoRuntimeLog("video_runtime.install_failed", err.Error())
		m.finishInstall(videoRuntimeStatus{
			Installed:  false,
			Installing: false,
			State:      videoRuntimeStateError,
			Progress:   0,
			Stage:      "error",
			Message:    "安装失败：" + err.Error(),
			Packages:   map[string]string{},
			InstallDir: m.installDir,
			Error:      err.Error(),
		})
		return
	}
}

func (m *videoRuntimeManager) doInstall(ctx context.Context) error {
	m.updateProgress(3, "preparing", "正在准备组件安装目录…")
	if err := os.MkdirAll(m.installDir, 0o755); err != nil {
		return fmt.Errorf("创建安装目录失败：%w", err)
	}
	tmpDir, err := os.MkdirTemp(m.installDir, ".install-*")
	if err != nil {
		return fmt.Errorf("创建临时目录失败：%w", err)
	}
	defer os.RemoveAll(tmpDir)

	pythonDir, _, ffmpegBinDir, pythonExe, ffmpegExe, _ := videoRuntimePaths(m.installDir)

	// 1. Download portable Python 3.11.9
	pythonZip := filepath.Join(tmpDir, "python-embed.zip")
	if err := m.downloadWithFallback(ctx, m.pythonURLs, pythonZip, 5, 20, "downloading_python", "正在下载便携版 Python 3.11.9"); err != nil {
		return fmt.Errorf("下载便携版 Python 失败：%w", err)
	}

	// 2. Extract Python and patch ._pth
	m.updateProgress(21, "extracting_python", "正在解压并配置便携版 Python 3.11.9…")
	_ = os.RemoveAll(pythonDir)
	if err := extractZip(pythonZip, pythonDir); err != nil {
		return fmt.Errorf("解压 Python 失败：%w", err)
	}
	if err := patchPythonEmbedPth(pythonDir); err != nil {
		return fmt.Errorf("配置 Python 模块路径失败：%w", err)
	}
	if err := os.MkdirAll(filepath.Join(pythonDir, "Lib", "site-packages"), 0o755); err != nil {
		return fmt.Errorf("创建 site-packages 目录失败：%w", err)
	}

	// 3. Download get-pip.py
	getPipPath := filepath.Join(tmpDir, "get-pip.py")
	if err := m.downloadWithFallback(ctx, m.getPipURLs, getPipPath, 25, 30, "downloading_pip", "正在下载 pip 引导脚本"); err != nil {
		return fmt.Errorf("下载 get-pip.py 失败：%w", err)
	}

	// 4. Bootstrap pip
	m.updateProgress(32, "installing_pip", "正在初始化 pip（优先使用国内镜像）…")
	if err := m.runPipWithMirrors(ctx, pythonExe, []string{getPipPath, "--no-warn-script-location", "--disable-pip-version-check"}); err != nil {
		return fmt.Errorf("初始化 pip 失败：%w", err)
	}

	// 5. Install Python video/image libraries
	m.updateProgress(45, "installing_packages", "正在安装 OpenCV、NumPy、SciPy、Pillow（首次安装约需 1-3 分钟）…")
	pipArgs := append([]string{
		"-m", "pip", "install",
		"--no-warn-script-location",
		"--disable-pip-version-check",
		"--prefer-binary",
		"--retries", "3",
		"--timeout", "60",
	}, videoPythonPackages...)
	if err := m.runPipWithMirrors(ctx, pythonExe, pipArgs); err != nil {
		return fmt.Errorf("安装 Python 视频渲染依赖失败：%w", err)
	}

	// 6. Download portable FFmpeg
	ffmpegZip := filepath.Join(tmpDir, "ffmpeg.zip")
	if err := m.downloadWithFallback(ctx, m.ffmpegURLs, ffmpegZip, 72, 88, "downloading_ffmpeg", "正在下载便携版 FFmpeg"); err != nil {
		return fmt.Errorf("下载便携版 FFmpeg 失败：%w", err)
	}

	// 7. Extract ffmpeg.exe and ffprobe.exe
	m.updateProgress(89, "extracting_ffmpeg", "正在解压 FFmpeg 与 FFprobe…")
	_ = os.RemoveAll(filepath.Join(m.installDir, "ffmpeg"))
	if err := extractFFmpegBinaries(ffmpegZip, ffmpegBinDir); err != nil {
		return fmt.Errorf("解压 FFmpeg 失败：%w", err)
	}

	// 8. Verify runtime
	m.updateProgress(94, "verifying", "正在校验 Python、OpenCV、NumPy、SciPy、Pillow 与 FFmpeg…")
	manifest, err := verifyVideoRuntime(ctx, pythonExe, ffmpegExe)
	if err != nil {
		return fmt.Errorf("校验组件失败：%w", err)
	}
	if err := writeVideoRuntimeManifest(filepath.Join(m.installDir, videoRuntimeManifestFile), manifest); err != nil {
		return fmt.Errorf("写入组件清单失败：%w", err)
	}

	// 9. Register PATH
	m.updateProgress(98, "configuring_path", "正在配置本机用户环境变量 PATH…")
	pathSynced := true
	if m.syncPathFn != nil {
		if err := m.syncPathFn(m.installDir, true); err != nil {
			pathSynced = false
			videoRuntimeLog("video_runtime.path_sync_failed", err.Error())
		}
	}

	diskMB := calculateDirSizeMB(m.installDir)
	videoRuntimeLog("video_runtime.install_completed", fmt.Sprintf("python=%s ffmpeg=%s disk=%.1fMB pathSynced=%v", manifest.PythonVersion, manifest.FFmpegVersion, diskMB, pathSynced))
	m.finishInstall(videoRuntimeStatus{
		Installed:     true,
		Installing:    false,
		State:         videoRuntimeStateReady,
		Progress:      100,
		Stage:         "ready",
		Message:       "本地视频渲染组件安装完成，重启或新开 Codex 终端即可直接调用。",
		PythonVersion: manifest.PythonVersion,
		FFmpegVersion: manifest.FFmpegVersion,
		Packages:      manifest.Packages,
		InstallDir:    m.installDir,
		DiskUsageMB:   diskMB,
		PathSynced:    pathSynced,
	})
	return nil
}

func (m *videoRuntimeManager) downloadWithFallback(ctx context.Context, urls []string, dest string, startPct, endPct int, stage, label string) error {
	var lastErr error
	for idx, rawURL := range urls {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		sourceHint := ""
		if idx > 0 {
			sourceHint = "（切换备用源）"
		}
		m.updateProgress(startPct, stage, fmt.Sprintf("%s%s…", label, sourceHint))
		err := m.downloadFile(ctx, rawURL, dest, func(downloaded, total int64) {
			pct := startPct
			if total > 0 {
				pct = startPct + int(float64(endPct-startPct)*float64(downloaded)/float64(total))
				if pct > endPct {
					pct = endPct
				}
				m.updateProgress(pct, stage, fmt.Sprintf("%s%s（%.1f / %.1f MB）", label, sourceHint, float64(downloaded)/(1024*1024), float64(total)/(1024*1024)))
			} else if downloaded > 0 {
				m.updateProgress(startPct, stage, fmt.Sprintf("%s%s（已下载 %.1f MB）", label, sourceHint, float64(downloaded)/(1024*1024)))
			}
		})
		if err == nil {
			return nil
		}
		if errors.Is(err, context.Canceled) {
			return err
		}
		lastErr = err
		videoRuntimeLog("video_runtime.download_mirror_failed", fmt.Sprintf("url=%s err=%v", rawURL, err))
	}
	if lastErr == nil {
		return errors.New("未配置可用下载地址")
	}
	return lastErr
}

func (m *videoRuntimeManager) downloadFile(ctx context.Context, rawURL, dest string, onProgress func(downloaded, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "YunqiaoCodexBridge/"+appVersion)
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	partPath := dest + ".part"
	out, err := os.Create(partPath)
	if err != nil {
		return err
	}
	defer func() {
		_ = out.Close()
		_ = os.Remove(partPath)
	}()

	buf := make([]byte, 64*1024)
	var downloaded int64
	lastEmit := time.Time{}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
			downloaded += int64(n)
			if onProgress != nil && (time.Since(lastEmit) >= 250*time.Millisecond || (resp.ContentLength > 0 && downloaded >= resp.ContentLength)) {
				onProgress(downloaded, resp.ContentLength)
				lastEmit = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(partPath, dest)
}

func (m *videoRuntimeManager) runPipWithMirrors(ctx context.Context, pythonExe string, baseArgs []string) error {
	var lastErr error
	for _, mirror := range m.pypiMirrors {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		args := append([]string(nil), baseArgs...)
		args = append(args, "-i", mirror)
		if parsed, err := url.Parse(mirror); err == nil && parsed.Hostname() != "" {
			args = append(args, "--trusted-host", parsed.Hostname())
		}
		cmd := exec.CommandContext(ctx, pythonExe, args...)
		hideCommandWindow(cmd)
		cmd.Env = videoRuntimeEnv(os.Environ(), m.installDir)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		snippet := summarizeCommandOutput(out.String(), 280)
		lastErr = fmt.Errorf("%w (%s)", err, snippet)
		videoRuntimeLog("video_runtime.pip_mirror_failed", fmt.Sprintf("mirror=%s err=%v", mirror, lastErr))
	}
	if lastErr == nil {
		return errors.New("未配置可用 PyPI 镜像")
	}
	return lastErr
}

func patchPythonEmbedPth(pythonDir string) error {
	entries, err := os.ReadDir(pythonDir)
	if err != nil {
		return err
	}
	var pthPath string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), "._pth") {
			pthPath = filepath.Join(pythonDir, entry.Name())
			break
		}
	}
	if pthPath == "" {
		return errors.New("未找到 Python ._pth 配置文件")
	}
	raw, err := os.ReadFile(pthPath)
	if err != nil {
		return err
	}
	patched := patchPythonPthContent(string(raw))
	return os.WriteFile(pthPath, []byte(patched), 0o644)
}

func patchPythonPthContent(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines)+3)
	hasDot := false
	hasSitePackages := false
	hasImportSite := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if trimmed == "#import site" || trimmed == "# import site" || trimmed == "import site" {
			if !hasImportSite {
				out = append(out, "import site")
				hasImportSite = true
			}
			continue
		}
		if trimmed == "." {
			hasDot = true
		}
		if strings.EqualFold(strings.ReplaceAll(trimmed, "/", "\\"), "Lib\\site-packages") {
			hasSitePackages = true
		}
		out = append(out, line)
	}
	if !hasDot {
		out = append(out, ".")
	}
	if !hasSitePackages {
		out = append(out, "Lib\\site-packages")
	}
	if !hasImportSite {
		out = append(out, "import site")
	}
	return strings.Join(out, "\n") + "\n"
}

func extractZip(zipPath, destDir string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer reader.Close()

	cleanDest := filepath.Clean(destDir)
	if err := os.MkdirAll(cleanDest, 0o755); err != nil {
		return err
	}

	for _, f := range reader.File {
		targetPath, err := safeZipJoin(cleanDest, f.Name)
		if err != nil {
			return err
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
		if err := copyZipFile(f, targetPath); err != nil {
			return err
		}
	}
	return nil
}

func extractFFmpegBinaries(zipPath, binDir string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer reader.Close()

	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}

	foundFFmpeg := false
	foundFFprobe := false
	for _, f := range reader.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := strings.ToLower(filepath.Base(f.Name))
		if base != "ffmpeg.exe" && base != "ffprobe.exe" {
			continue
		}
		target := filepath.Join(binDir, base)
		if err := copyZipFile(f, target); err != nil {
			return err
		}
		if base == "ffmpeg.exe" {
			foundFFmpeg = true
		}
		if base == "ffprobe.exe" {
			foundFFprobe = true
		}
	}
	if !foundFFmpeg {
		return errors.New("压缩包中未找到 ffmpeg.exe")
	}
	if !foundFFprobe {
		videoRuntimeLog("video_runtime.ffprobe_missing", zipPath)
	}
	return nil
}

func safeZipJoin(destDir, entryName string) (string, error) {
	cleaned := filepath.Clean(strings.ReplaceAll(entryName, "\\", "/"))
	target := filepath.Join(destDir, cleaned)
	rel, err := filepath.Rel(destDir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("压缩包包含非法路径：%s", entryName)
	}
	return target, nil
}

func copyZipFile(f *zip.File, targetPath string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, rc)
	return err
}

func verifyVideoRuntime(ctx context.Context, pythonExe, ffmpegExe string) (videoRuntimeManifest, error) {
	verifyScript := "import json, platform, cv2, numpy, scipy, PIL; print(json.dumps({'python': platform.python_version(), 'opencv': cv2.__version__, 'numpy': numpy.__version__, 'scipy': scipy.__version__, 'pillow': PIL.__version__}))"
	cmd := exec.CommandContext(ctx, pythonExe, "-c", verifyScript)
	hideCommandWindow(cmd)
	var pyOut bytes.Buffer
	cmd.Stdout = &pyOut
	cmd.Stderr = &pyOut
	if err := cmd.Run(); err != nil {
		return videoRuntimeManifest{}, fmt.Errorf("Python 组件校验失败：%w (%s)", err, summarizeCommandOutput(pyOut.String(), 220))
	}

	var parsed map[string]string
	if err := json.Unmarshal(bytes.TrimSpace(pyOut.Bytes()), &parsed); err != nil {
		return videoRuntimeManifest{}, fmt.Errorf("解析 Python 校验结果失败：%w", err)
	}

	ffCmd := exec.CommandContext(ctx, ffmpegExe, "-version")
	hideCommandWindow(ffCmd)
	var ffOut bytes.Buffer
	ffCmd.Stdout = &ffOut
	ffCmd.Stderr = &ffOut
	if err := ffCmd.Run(); err != nil {
		return videoRuntimeManifest{}, fmt.Errorf("FFmpeg 校验失败：%w (%s)", err, summarizeCommandOutput(ffOut.String(), 220))
	}

	ffmpegVer := parseFFmpegVersionLine(ffOut.String())
	pythonVer := parsed["python"]
	delete(parsed, "python")

	return videoRuntimeManifest{
		SchemaVersion: 1,
		InstalledAt:   time.Now().UTC().Format(time.RFC3339),
		PythonVersion: pythonVer,
		FFmpegVersion: ffmpegVer,
		Packages:      parsed,
	}, nil
}

func parseFFmpegVersionLine(output string) string {
	firstLine := strings.TrimSpace(strings.SplitN(strings.ReplaceAll(output, "\r\n", "\n"), "\n", 2)[0])
	fields := strings.Fields(firstLine)
	if len(fields) >= 3 && strings.EqualFold(fields[0], "ffmpeg") && strings.EqualFold(fields[1], "version") {
		return fields[2]
	}
	if len(firstLine) > 60 {
		return firstLine[:60]
	}
	return firstLine
}

func writeVideoRuntimeManifest(path string, manifest videoRuntimeManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func videoRuntimeEnv(baseEnv []string, installDir string) []string {
	entries := videoRuntimePathEntries(installDir)
	_, _, ffmpegBinDir, pythonExe, _, _ := videoRuntimePaths(installDir)
	sep := string(os.PathListSeparator)

	out := make([]string, 0, len(baseEnv)+4)
	pathFound := false
	hasPyVar := false
	hasFFVar := false

	for _, kv := range baseEnv {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			out = append(out, kv)
			continue
		}
		key := kv[:eq]
		val := kv[eq+1:]
		switch {
		case strings.EqualFold(key, "PATH"):
			merged := mergePathEntries(val, entries, sep)
			out = append(out, key+"="+merged)
			pathFound = true
		case strings.EqualFold(key, "YUNQIAO_VIDEO_PYTHON"):
			out = append(out, "YUNQIAO_VIDEO_PYTHON="+pythonExe)
			hasPyVar = true
		case strings.EqualFold(key, "YUNQIAO_FFMPEG_DIR"):
			out = append(out, "YUNQIAO_FFMPEG_DIR="+ffmpegBinDir)
			hasFFVar = true
		default:
			out = append(out, kv)
		}
	}
	if !pathFound {
		out = append(out, "PATH="+strings.Join(entries, sep))
	}
	if !hasPyVar {
		out = append(out, "YUNQIAO_VIDEO_PYTHON="+pythonExe)
	}
	if !hasFFVar {
		out = append(out, "YUNQIAO_FFMPEG_DIR="+ffmpegBinDir)
	}
	return out
}

func normalizePathEntry(p string) string {
	cleaned := strings.TrimSpace(p)
	cleaned = strings.Trim(cleaned, "\"")
	cleaned = strings.ReplaceAll(cleaned, "/", "\\")
	cleaned = strings.TrimRight(cleaned, "\\")
	return strings.ToLower(cleaned)
}

func mergePathEntries(existing string, prepend []string, sep string) string {
	seen := make(map[string]bool)
	result := make([]string, 0, len(prepend)+16)
	for _, entry := range prepend {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		norm := normalizePathEntry(entry)
		if !seen[norm] {
			seen[norm] = true
			result = append(result, entry)
		}
	}
	for _, raw := range strings.Split(existing, sep) {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		norm := normalizePathEntry(entry)
		if !seen[norm] {
			seen[norm] = true
			result = append(result, entry)
		}
	}
	return strings.Join(result, sep)
}

func removePathEntries(existing string, targets []string, sep string) string {
	drop := make(map[string]bool, len(targets))
	for _, t := range targets {
		if norm := normalizePathEntry(t); norm != "" {
			drop[norm] = true
		}
	}
	result := make([]string, 0, 16)
	for _, raw := range strings.Split(existing, sep) {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if drop[normalizePathEntry(entry)] {
			continue
		}
		result = append(result, entry)
	}
	return strings.Join(result, sep)
}

func calculateDirSizeMB(root string) float64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return float64(int64(float64(total)/(1024*1024)*10+0.5)) / 10
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func cloneVideoRuntimeStatus(s videoRuntimeStatus) videoRuntimeStatus {
	out := s
	if s.Packages != nil {
		out.Packages = make(map[string]string, len(s.Packages))
		for k, v := range s.Packages {
			out.Packages[k] = v
		}
	} else {
		out.Packages = map[string]string{}
	}
	return out
}

func summarizeCommandOutput(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "无输出"
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var lastNonEmpty string
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			lastNonEmpty = t
			break
		}
	}
	if lastNonEmpty == "" {
		lastNonEmpty = s
	}
	if len(lastNonEmpty) > maxLen {
		return lastNonEmpty[:maxLen] + "…"
	}
	return lastNonEmpty
}
