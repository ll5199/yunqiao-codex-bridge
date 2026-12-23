package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Codex desktop reads its UI language from [desktop] localeOverride in
// config.toml. Newer Codex builds (26.10xx+) removed the renderer
// vscode://codex get-setting/set-setting route the injected script used, so the
// launcher writes the preference itself before Codex starts.
const desktopLocaleOverride = "zh-CN"

func isTomlTableHeader(trimmed string) bool {
	return strings.HasPrefix(trimmed, "[")
}

func tomlHeaderName(trimmed string) string {
	name := strings.TrimSpace(trimmed)
	name = strings.TrimPrefix(name, "[")
	name = strings.TrimPrefix(name, "[")
	if idx := strings.Index(name, "]"); idx >= 0 {
		name = name[:idx]
	}
	return strings.TrimSpace(name)
}

func splitTomlKeyValue(line string) (string, string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || isTomlTableHeader(trimmed) {
		return "", "", false
	}
	key, value, ok := strings.Cut(trimmed, "=")
	if !ok {
		return "", "", false
	}
	key = strings.TrimSpace(key)
	key = strings.Trim(key, "\"'")
	return key, strings.TrimSpace(value), true
}

func localeValueMatches(value, locale string) bool {
	value = strings.TrimSpace(value)
	if len(value) > 0 && (value[0] == '"' || value[0] == '\'') {
		if end := strings.IndexByte(value[1:], value[0]); end >= 0 {
			return value[1:1+end] == locale
		}
	}
	if idx := strings.Index(value, "#"); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	return value == locale
}

// setDesktopLocaleOverride returns the updated config and whether it changed.
func setDesktopLocaleOverride(existing, locale string) (string, bool) {
	newline := "\n"
	if strings.Contains(existing, "\r\n") {
		newline = "\r\n"
	}
	normalized := strings.ReplaceAll(existing, "\r\n", "\n")
	hadTrailingNewline := normalized == "" || strings.HasSuffix(normalized, "\n")
	lines := strings.Split(strings.TrimSuffix(normalized, "\n"), "\n")
	if normalized == "" {
		lines = nil
	}
	entry := "localeOverride = \"" + locale + "\""

	// Inline table form: desktop = { ... }
	for i, line := range lines {
		key, value, ok := splitTomlKeyValue(line)
		if ok && key == "desktop" && strings.HasPrefix(value, "{") && strings.Contains(value, "localeOverride") {
			re := regexp.MustCompile(`localeOverride(\s*=\s*)("[^"]*"|'[^']*'|[^,}\s]+)`)
			m := re.FindStringSubmatch(line)
			if m == nil || localeValueMatches(m[2], locale) {
				return existing, false
			}
			lines[i] = re.ReplaceAllStringFunc(line, func(string) string { return "localeOverride" + m[1] + "\"" + locale + "\"" })
			return joinTomlLines(lines, newline, hadTrailingNewline), true
		}
		if ok && key == "desktop" && strings.HasPrefix(value, "{") && !strings.Contains(value, "localeOverride") {
			inner := strings.TrimSpace(strings.TrimPrefix(value, "{"))
			if strings.HasPrefix(inner, "}") {
				lines[i] = "desktop = { " + entry + " }"
			} else {
				lines[i] = "desktop = { " + entry + ", " + inner
			}
			return joinTomlLines(lines, newline, hadTrailingNewline), true
		}
		if isTomlTableHeader(strings.TrimSpace(line)) {
			break
		}
	}

	desktopStart := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if isTomlTableHeader(trimmed) && tomlHeaderName(trimmed) == "desktop" && !strings.HasPrefix(trimmed, "[[") {
			desktopStart = i
			break
		}
	}
	if desktopStart >= 0 {
		end := len(lines)
		for j := desktopStart + 1; j < len(lines); j++ {
			if isTomlTableHeader(strings.TrimSpace(lines[j])) {
				end = j
				break
			}
		}
		for j := desktopStart + 1; j < end; j++ {
			key, value, ok := splitTomlKeyValue(lines[j])
			if !ok || key != "localeOverride" {
				continue
			}
			if localeValueMatches(value, locale) {
				return existing, false
			}
			indent := lines[j][:len(lines[j])-len(strings.TrimLeft(lines[j], " \t"))]
			comment := ""
			if idx := strings.Index(value, "#"); idx >= 0 {
				comment = " " + value[idx:]
			}
			lines[j] = indent + entry + comment
			return joinTomlLines(lines, newline, hadTrailingNewline), true
		}
		updated := append([]string{}, lines[:desktopStart+1]...)
		updated = append(updated, entry)
		updated = append(updated, lines[desktopStart+1:]...)
		return joinTomlLines(updated, newline, true), true
	}

	// Dotted key form at top level: desktop.localeOverride = ...
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if isTomlTableHeader(trimmed) {
			break
		}
		key, value, ok := splitTomlKeyValue(line)
		if ok && strings.ReplaceAll(key, " ", "") == "desktop.localeOverride" {
			if localeValueMatches(value, locale) {
				return existing, false
			}
			lines[i] = "desktop.localeOverride = \"" + locale + "\""
			return joinTomlLines(lines, newline, hadTrailingNewline), true
		}
	}

	updated := append([]string{}, lines...)
	if len(updated) > 0 && strings.TrimSpace(updated[len(updated)-1]) != "" {
		updated = append(updated, "")
	}
	updated = append(updated, "[desktop]", entry)
	return joinTomlLines(updated, newline, true), true
}

func joinTomlLines(lines []string, newline string, trailing bool) string {
	out := strings.Join(lines, newline)
	if trailing || out == "" {
		out += newline
	}
	return out
}

func backupCodexConfigBeforeLocale(existing []byte) error {
	root := os.Getenv("LOCALAPPDATA")
	if root == "" {
		var err error
		root, err = os.UserConfigDir()
		if err != nil {
			root = os.TempDir()
		}
	}
	dir := filepath.Join(root, "YunqiaoCodexBridge", "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	backup := filepath.Join(dir, "config-before-locale-"+time.Now().Format("20060102-150405.000")+".toml")
	return os.WriteFile(backup, existing, 0600)
}

// ensureDesktopLocaleOverride makes Codex start with the Chinese UI. It runs
// before Codex is launched, so no extra restart is needed. It returns whether
// the file was changed.
func ensureDesktopLocaleOverride() (bool, error) {
	codexHome, err := effectiveCodexHome()
	if err != nil {
		return false, err
	}
	configPath := filepath.Join(codexHome, "config.toml")
	existing, err := os.ReadFile(configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("读取 Codex 配置失败：%w", err)
	}
	updated, changed := setDesktopLocaleOverride(string(existing), desktopLocaleOverride)
	if !changed {
		return false, nil
	}
	if len(existing) > 0 {
		if err := backupCodexConfigBeforeLocale(existing); err != nil {
			return false, fmt.Errorf("备份 config.toml 失败：%w", err)
		}
	}
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		return false, err
	}
	tmp := configPath + ".yunqiao-tmp"
	if err := os.WriteFile(tmp, []byte(updated), 0600); err != nil {
		return false, fmt.Errorf("写入 %s 失败：%w", configPath, err)
	}
	if err := os.Rename(tmp, configPath); err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("写入 %s 失败：%w", configPath, err)
	}
	return true, nil
}
