//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

func videoRuntimeBaseDir() string {
	root, err := os.UserConfigDir()
	if err != nil || root == "" {
		root = os.TempDir()
	}
	return filepath.Join(root, "YunqiaoCodexBridge", "video-runtime")
}

func hideCommandWindow(_ *exec.Cmd) {}

func videoRuntimeLog(_, _ string) {}

func openVideoRuntimeDir(_ string) error {
	return errors.New("仅支持在 Windows 上打开安装目录")
}

func syncVideoRuntimeUserPath(installDir string, enable bool) error {
	entries := videoRuntimePathEntries(installDir)
	_, _, ffmpegBinDir, pythonExe, _, _ := videoRuntimePaths(installDir)
	sep := string(os.PathListSeparator)
	if enable {
		_ = os.Setenv("PATH", mergePathEntries(os.Getenv("PATH"), entries, sep))
		_ = os.Setenv("YUNQIAO_VIDEO_PYTHON", pythonExe)
		_ = os.Setenv("YUNQIAO_FFMPEG_DIR", ffmpegBinDir)
	} else {
		_ = os.Setenv("PATH", removePathEntries(os.Getenv("PATH"), entries, sep))
		_ = os.Unsetenv("YUNQIAO_VIDEO_PYTHON")
		_ = os.Unsetenv("YUNQIAO_FFMPEG_DIR")
	}
	return nil
}
