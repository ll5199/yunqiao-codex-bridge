package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPatchPythonPthContent(t *testing.T) {
	raw := "python311.zip\r\n.\r\n\r\n# Uncomment to run site.main() automatically\r\n#import site\r\n"
	patched := patchPythonPthContent(raw)
	if !strings.Contains(patched, "python311.zip\n") {
		t.Fatalf("missing python311.zip: %q", patched)
	}
	if !strings.Contains(patched, "\nimport site\n") {
		t.Fatalf("import site not uncommented: %q", patched)
	}
	if strings.Contains(patched, "#import site") {
		t.Fatalf("commented import site still present: %q", patched)
	}
	if !strings.Contains(patched, "Lib\\site-packages\n") {
		t.Fatalf("Lib\\site-packages missing: %q", patched)
	}

	// Idempotency check
	patchedAgain := patchPythonPthContent(patched)
	if strings.Count(patchedAgain, "import site") != 1 {
		t.Fatalf("import site duplicated: %q", patchedAgain)
	}
	if strings.Count(patchedAgain, "Lib\\site-packages") != 1 {
		t.Fatalf("site-packages duplicated: %q", patchedAgain)
	}
}

func TestPatchPythonEmbedPth(t *testing.T) {
	dir := t.TempDir()
	pth := filepath.Join(dir, "python311._pth")
	if err := os.WriteFile(pth, []byte("python311.zip\n.\n#import site\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := patchPythonEmbedPth(dir); err != nil {
		t.Fatalf("patchPythonEmbedPth failed: %v", err)
	}
	got, err := os.ReadFile(pth)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "\nimport site\n") {
		t.Fatalf("unexpected patched file: %q", string(got))
	}
}

func TestMergeAndRemovePathEntries(t *testing.T) {
	existing := `C:\Windows\System32;C:\Users\demo\AppData\Local\YunqiaoCodexBridge\video-runtime\python\;C:\Tools`
	runtimeDirs := []string{
		`C:\Users\demo\AppData\Local\YunqiaoCodexBridge\video-runtime\python`,
		`C:\Users\demo\AppData\Local\YunqiaoCodexBridge\video-runtime\python\Scripts`,
		`C:\Users\demo\AppData\Local\YunqiaoCodexBridge\video-runtime\ffmpeg\bin`,
	}

	merged := mergePathEntries(existing, runtimeDirs, ";")
	parts := strings.Split(merged, ";")
	if len(parts) != 5 {
		t.Fatalf("expected 5 deduplicated entries, got %d: %v", len(parts), parts)
	}
	if parts[0] != runtimeDirs[0] || parts[1] != runtimeDirs[1] || parts[2] != runtimeDirs[2] {
		t.Fatalf("runtime dirs not prepended in order: %v", parts)
	}

	cleaned := removePathEntries(merged, runtimeDirs, ";")
	if cleaned != `C:\Windows\System32;C:\Tools` {
		t.Fatalf("unexpected cleaned PATH: %q", cleaned)
	}
}

func TestVideoRuntimeEnv(t *testing.T) {
	installDir := filepath.Join(t.TempDir(), "video-runtime")
	sep := string(os.PathListSeparator)
	base := []string{
		"FOO=bar",
		"PATH=/usr/bin" + sep + "/bin",
	}
	env := videoRuntimeEnv(base, installDir)
	envMap := map[string]string{}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			envMap[k] = v
		}
	}
	entries := videoRuntimePathEntries(installDir)
	if !strings.HasPrefix(envMap["PATH"], strings.Join(entries, sep)+sep) {
		t.Fatalf("PATH did not prepend runtime entries: %q", envMap["PATH"])
	}
	if envMap["YUNQIAO_VIDEO_PYTHON"] != filepath.Join(installDir, "python", "python.exe") {
		t.Fatalf("unexpected YUNQIAO_VIDEO_PYTHON: %q", envMap["YUNQIAO_VIDEO_PYTHON"])
	}
	if envMap["YUNQIAO_FFMPEG_DIR"] != filepath.Join(installDir, "ffmpeg", "bin") {
		t.Fatalf("unexpected YUNQIAO_FFMPEG_DIR: %q", envMap["YUNQIAO_FFMPEG_DIR"])
	}
}

func createTestZip(t *testing.T, files map[string]string) string {
	t.Helper()
	zipPath := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return zipPath
}

func TestExtractZipAndZipSlipRejection(t *testing.T) {
	goodZip := createTestZip(t, map[string]string{
		"python.exe":     "fake-python",
		"python311._pth": "python311.zip\n#import site\n",
	})
	dest := filepath.Join(t.TempDir(), "out")
	if err := extractZip(goodZip, dest); err != nil {
		t.Fatalf("extractZip failed: %v", err)
	}
	if !fileExists(filepath.Join(dest, "python.exe")) {
		t.Fatalf("python.exe not extracted")
	}

	evilZip := createTestZip(t, map[string]string{
		"../escape.txt": "bad",
	})
	if err := extractZip(evilZip, filepath.Join(t.TempDir(), "out2")); err == nil {
		t.Fatalf("expected zip-slip error, got nil")
	}
}

func TestExtractFFmpegBinaries(t *testing.T) {
	ffZip := createTestZip(t, map[string]string{
		"ffmpeg-9.1-essentials_build/bin/ffmpeg.exe":  "fake-ffmpeg",
		"ffmpeg-9.1-essentials_build/bin/ffprobe.exe": "fake-ffprobe",
		"ffmpeg-9.1-essentials_build/README.txt":      "readme",
	})
	binDir := filepath.Join(t.TempDir(), "ffmpeg", "bin")
	if err := extractFFmpegBinaries(ffZip, binDir); err != nil {
		t.Fatalf("extractFFmpegBinaries failed: %v", err)
	}
	if !fileExists(filepath.Join(binDir, "ffmpeg.exe")) || !fileExists(filepath.Join(binDir, "ffprobe.exe")) {
		t.Fatalf("expected ffmpeg.exe and ffprobe.exe in %s", binDir)
	}
	if fileExists(filepath.Join(binDir, "README.txt")) {
		t.Fatalf("README.txt should not be extracted into binDir")
	}
}

func TestExtractFFmpegBinariesRepackagedLayout(t *testing.T) {
	// Self-hosted China mirror layout: bin/ffmpeg.exe, bin/ffprobe.exe, LICENSE.
	ffZip := createTestZip(t, map[string]string{
		"bin/ffmpeg.exe":  "fake-ffmpeg",
		"bin/ffprobe.exe": "fake-ffprobe",
		"LICENSE":         "license",
	})
	binDir := filepath.Join(t.TempDir(), "ffmpeg", "bin")
	if err := extractFFmpegBinaries(ffZip, binDir); err != nil {
		t.Fatalf("extractFFmpegBinaries failed for repackaged layout: %v", err)
	}
	gotFFmpeg, err := os.ReadFile(filepath.Join(binDir, "ffmpeg.exe"))
	if err != nil || string(gotFFmpeg) != "fake-ffmpeg" {
		t.Fatalf("ffmpeg.exe not extracted from bin/ layout: %q err=%v", gotFFmpeg, err)
	}
	gotProbe, err := os.ReadFile(filepath.Join(binDir, "ffprobe.exe"))
	if err != nil || string(gotProbe) != "fake-ffprobe" {
		t.Fatalf("ffprobe.exe not extracted from bin/ layout: %q err=%v", gotProbe, err)
	}
	if fileExists(filepath.Join(binDir, "LICENSE")) {
		t.Fatalf("LICENSE should not be extracted into binDir")
	}
}

func TestVideoRuntimeChinaDownloadSources(t *testing.T) {
	if len(videoFFmpegDownloadURLs) < 3 || videoFFmpegDownloadURLs[0] != "https://index.velyn65.com/download/ffmpeg-win64-essentials.zip" {
		t.Fatalf("expected self-hosted FFmpeg source first, got %v", videoFFmpegDownloadURLs)
	}
	if videoFFmpegDownloadURLs[1] != "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip" {
		t.Fatalf("expected gyan.dev fallback second, got %v", videoFFmpegDownloadURLs)
	}
	if videoFFmpegDownloadURLs[2] != "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-win64-gpl.zip" {
		t.Fatalf("expected BtbN fallback third, got %v", videoFFmpegDownloadURLs)
	}
	if len(videoGetPipDownloadURLs) < 2 || videoGetPipDownloadURLs[0] != "https://index.velyn65.com/download/get-pip.py" {
		t.Fatalf("expected self-hosted get-pip.py first, got %v", videoGetPipDownloadURLs)
	}
	if videoGetPipDownloadURLs[1] != "https://bootstrap.pypa.io/get-pip.py" {
		t.Fatalf("expected bootstrap.pypa.io get-pip fallback, got %v", videoGetPipDownloadURLs)
	}
}

func TestParseFFmpegVersionLine(t *testing.T) {
	out := "ffmpeg version 9.1-essentials_build-www.gyan.dev Copyright (c) 2000-2026\nbuilt with gcc\n"
	got := parseFFmpegVersionLine(out)
	if got != "9.1-essentials_build-www.gyan.dev" {
		t.Fatalf("unexpected ffmpeg version: %q", got)
	}
}

func TestVideoRuntimeDetectAndUninstall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "video-runtime")
	var syncCalls []bool
	mgr := newVideoRuntimeManager(dir, nil)
	mgr.syncPathFn = func(_ string, enable bool) error {
		syncCalls = append(syncCalls, enable)
		return nil
	}

	st := mgr.Status()
	if st.Installed || st.State != videoRuntimeStateMissing {
		t.Fatalf("expected not_installed initially, got %+v", st)
	}

	// Simulate installed runtime
	_, _, _, pythonExe, ffmpegExe, _ := videoRuntimePaths(dir)
	if err := os.MkdirAll(filepath.Dir(pythonExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ffmpegExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pythonExe, []byte("py"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ffmpegExe, []byte("ff"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := videoRuntimeManifest{
		SchemaVersion: 1,
		InstalledAt:   time.Now().UTC().Format(time.RFC3339),
		PythonVersion: "3.11.9",
		FFmpegVersion: "9.1",
		Packages: map[string]string{
			"opencv": "4.11.0",
			"numpy":  "2.2.3",
			"scipy":  "1.15.2",
			"pillow": "11.1.0",
		},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, videoRuntimeManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	st = mgr.RefreshStatus()
	if !st.Installed || st.State != videoRuntimeStateReady || st.PythonVersion != "3.11.9" || st.Packages["opencv"] != "4.11.0" {
		t.Fatalf("expected ready runtime, got %+v", st)
	}
	if !mgr.EnsurePathSyncedIfInstalled() {
		t.Fatalf("expected EnsurePathSyncedIfInstalled to return true")
	}

	st, err := mgr.Uninstall()
	if err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	if st.Installed || st.State != videoRuntimeStateMissing {
		t.Fatalf("expected not_installed after uninstall, got %+v", st)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected install dir removed, stat err=%v", err)
	}
	if len(syncCalls) != 2 || !syncCalls[0] || syncCalls[1] {
		t.Fatalf("expected syncCalls [true, false], got %v", syncCalls)
	}
}

func TestVideoRuntimeDownloadFallbackAndCancel(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
		case "/ok":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("hello-mirror"))
		case "/slow":
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				_, _ = w.Write([]byte("part1"))
				flusher.Flush()
			}
			<-r.Context().Done()
		}
	}))
	defer srv.Close()

	mgr := newVideoRuntimeManager(filepath.Join(t.TempDir(), "vr"), nil)
	dest := filepath.Join(t.TempDir(), "downloaded.bin")
	err := mgr.downloadWithFallback(context.Background(), []string{srv.URL + "/fail", srv.URL + "/ok"}, dest, 10, 20, "test", "测试下载")
	if err != nil {
		t.Fatalf("expected fallback to succeed, got %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != "hello-mirror" {
		t.Fatalf("unexpected downloaded content: %q err=%v", string(got), err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 mirror hits, got %d", hits.Load())
	}

	// Cancel test
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()
	slowDest := filepath.Join(t.TempDir(), "slow.bin")
	err = mgr.downloadWithFallback(ctx, []string{srv.URL + "/slow"}, slowDest, 10, 20, "test", "慢速下载")
	if err == nil {
		t.Fatalf("expected cancel error, got nil")
	}
	if fileExists(slowDest) || fileExists(slowDest+".part") {
		t.Fatalf("canceled download left temp files behind")
	}
}
