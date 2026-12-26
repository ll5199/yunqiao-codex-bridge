//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	regCurrentUser  = uintptr(0x80000001) // HKEY_CURRENT_USER
	regKeyRead      = uintptr(0x20019)    // KEY_READ
	regKeySetValue  = uintptr(0x0002)     // KEY_SET_VALUE
	regSZ           = uint32(1)
	regExpandSZ     = uint32(2)
	errFileNotFound = syscall.Errno(2)
	hwndBroadcast   = uintptr(0xFFFF)
	wmSettingChange = uintptr(0x001A)
	smtoAbortIfHung = uintptr(0x0002)
)

var (
	vrAdvapi32           = syscall.NewLazyDLL("advapi32.dll")
	vrRegOpenKeyExW      = vrAdvapi32.NewProc("RegOpenKeyExW")
	vrRegQueryValueExW   = vrAdvapi32.NewProc("RegQueryValueExW")
	vrRegSetValueExW     = vrAdvapi32.NewProc("RegSetValueExW")
	vrRegDeleteValueW    = vrAdvapi32.NewProc("RegDeleteValueW")
	vrRegCloseKey        = vrAdvapi32.NewProc("RegCloseKey")
	vrUser32             = syscall.NewLazyDLL("user32.dll")
	vrSendMessageTimeout = vrUser32.NewProc("SendMessageTimeoutW")
)

func videoRuntimeBaseDir() string {
	return filepath.Join(applicationDirectory(), "video-runtime")
}

func hideCommandWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func videoRuntimeLog(event, detail string) {
	diagnosticLog(event, detail)
}

func openVideoRuntimeDir(dir string) error {
	target := dir
	if _, err := os.Stat(target); err != nil {
		target = filepath.Dir(dir)
		_ = os.MkdirAll(target, 0o755)
	}
	cmd := exec.Command("explorer.exe", target)
	return cmd.Start()
}

func syncVideoRuntimeUserPath(installDir string, enable bool) error {
	entries := videoRuntimePathEntries(installDir)
	_, _, ffmpegBinDir, pythonExe, _, _ := videoRuntimePaths(installDir)

	// Always update current process environment as well.
	if enable {
		_ = os.Setenv("PATH", mergePathEntries(os.Getenv("PATH"), entries, ";"))
		_ = os.Setenv("YUNQIAO_VIDEO_PYTHON", pythonExe)
		_ = os.Setenv("YUNQIAO_FFMPEG_DIR", ffmpegBinDir)
	} else {
		_ = os.Setenv("PATH", removePathEntries(os.Getenv("PATH"), entries, ";"))
		_ = os.Unsetenv("YUNQIAO_VIDEO_PYTHON")
		_ = os.Unsetenv("YUNQIAO_FFMPEG_DIR")
	}

	subkey, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return err
	}
	var hKey uintptr
	r0, _, _ := vrRegOpenKeyExW.Call(regCurrentUser, uintptr(unsafe.Pointer(subkey)), 0, regKeyRead|regKeySetValue, uintptr(unsafe.Pointer(&hKey)))
	if r0 != 0 {
		return fmt.Errorf("打开用户环境变量注册表失败: %v", syscall.Errno(r0))
	}
	defer vrRegCloseKey.Call(hKey)

	existing, valueType, err := queryRegString(hKey, "Path")
	if err != nil && err != errFileNotFound {
		return err
	}
	if valueType != regSZ && valueType != regExpandSZ {
		valueType = regExpandSZ
	}

	var updated string
	if enable {
		updated = mergePathEntries(existing, entries, ";")
	} else {
		updated = removePathEntries(existing, entries, ";")
	}
	if updated != existing {
		if err := setRegString(hKey, "Path", updated, valueType); err != nil {
			return err
		}
	}

	if enable {
		_ = setRegString(hKey, "YUNQIAO_VIDEO_PYTHON", pythonExe, regSZ)
		_ = setRegString(hKey, "YUNQIAO_FFMPEG_DIR", ffmpegBinDir, regSZ)
	} else {
		_ = deleteRegValue(hKey, "YUNQIAO_VIDEO_PYTHON")
		_ = deleteRegValue(hKey, "YUNQIAO_FFMPEG_DIR")
	}

	broadcastEnvironmentChange()
	return nil
}

func queryRegString(hKey uintptr, name string) (string, uint32, error) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", 0, err
	}
	var valType uint32
	var byteLen uint32
	r0, _, _ := vrRegQueryValueExW.Call(hKey, uintptr(unsafe.Pointer(namePtr)), 0, uintptr(unsafe.Pointer(&valType)), 0, uintptr(unsafe.Pointer(&byteLen)))
	if r0 != 0 {
		return "", 0, syscall.Errno(r0)
	}
	if byteLen == 0 {
		return "", valType, nil
	}
	buf := make([]uint16, (byteLen+1)/2)
	r0, _, _ = vrRegQueryValueExW.Call(hKey, uintptr(unsafe.Pointer(namePtr)), 0, uintptr(unsafe.Pointer(&valType)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&byteLen)))
	if r0 != 0 {
		return "", 0, syscall.Errno(r0)
	}
	return syscall.UTF16ToString(buf), valType, nil
}

func setRegString(hKey uintptr, name, value string, valType uint32) error {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	utf16Val, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	byteLen := uint32(len(utf16Val) * 2)
	r0, _, _ := vrRegSetValueExW.Call(hKey, uintptr(unsafe.Pointer(namePtr)), 0, uintptr(valType), uintptr(unsafe.Pointer(&utf16Val[0])), uintptr(byteLen))
	if r0 != 0 {
		return fmt.Errorf("写入注册表 %s 失败: %v", name, syscall.Errno(r0))
	}
	return nil
}

func deleteRegValue(hKey uintptr, name string) error {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	r0, _, _ := vrRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(namePtr)))
	if r0 != 0 && syscall.Errno(r0) != errFileNotFound {
		return syscall.Errno(r0)
	}
	return nil
}

func broadcastEnvironmentChange() {
	envPtr, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = vrSendMessageTimeout.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envPtr)),
		smtoAbortIfHung,
		2000,
		uintptr(unsafe.Pointer(&result)),
	)
}
