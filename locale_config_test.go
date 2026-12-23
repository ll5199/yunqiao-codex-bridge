package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"
)

func desktopLocale(t *testing.T, config string) any {
	t.Helper()
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(config), &parsed); err != nil {
		t.Fatalf("result is not valid TOML: %v\n%s", err, config)
	}
	desktop, _ := parsed["desktop"].(map[string]any)
	if desktop == nil {
		return nil
	}
	return desktop["localeOverride"]
}

func TestSetDesktopLocaleOverride(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		changed  bool
		contains []string
	}{
		{"empty", "", true, nil},
		{"no desktop section", "model = \"gpt\"\n\n[features]\nfoo = true\n", true, []string{"model = \"gpt\"", "[features]", "foo = true"}},
		{"desktop without locale", "[desktop]\nappearanceTheme = \"dark\"\n", true, []string{"appearanceTheme = \"dark\""}},
		{"desktop english", "[desktop]\nlocaleOverride = \"en-US\"\nappearanceTheme = \"dark\"\n\n[features]\nx = 1\n", true, []string{"appearanceTheme = \"dark\"", "[features]", "x = 1"}},
		{"already zh", "[desktop]\nlocaleOverride = \"zh-CN\"\n", false, nil},
		{"already zh single quotes", "[desktop]\nlocaleOverride = 'zh-CN'\n", false, nil},
		{"nested table after desktop", "[desktop]\nfoo = 1\n\n[desktop.sub]\nlocaleOverride = \"en\"\n", true, []string{"localeOverride = \"en\""}},
		{"dotted key", "desktop.localeOverride = \"en-US\"\nmodel = \"a\"\n", true, []string{"model = \"a\""}},
		{"crlf", "model = \"a\"\r\n\r\n[desktop]\r\nlocaleOverride = \"en-US\"\r\n", true, nil},
		{"inline table", "desktop = { appearanceTheme = \"dark\" }\n", true, []string{"appearanceTheme = \"dark\""}},
		{"comment kept", "[desktop]\nlocaleOverride = \"en-US\" # lang\n", true, []string{"# lang"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, changed := setDesktopLocaleOverride(tc.input, "zh-CN")
			if changed != tc.changed {
				t.Fatalf("changed=%t want %t\n%s", changed, tc.changed, out)
			}
			if got := desktopLocale(t, out); got != "zh-CN" {
				t.Fatalf("localeOverride=%v\n%s", got, out)
			}
			for _, want := range tc.contains {
				if !strings.Contains(out, want) {
					t.Fatalf("missing %q in\n%s", want, out)
				}
			}
			if strings.Contains(tc.input, "\r\n") && !strings.Contains(out, "\r\n") {
				t.Fatalf("CRLF line endings lost: %q", out)
			}
			if again, changedAgain := setDesktopLocaleOverride(out, "zh-CN"); changedAgain || again != out {
				t.Fatalf("second pass not idempotent:\n%s", again)
			}
		})
	}
}

func TestBridgeConfigRewriteKeepsDesktopLocale(t *testing.T) {
	base, _ := setDesktopLocaleOverride("model = \"old\"\n", "zh-CN")
	rewritten := updateCodexConfigWithAuth(base, "http://127.0.0.1:9230/v1", "gpt-test", false)
	if got := desktopLocale(t, rewritten); got != "zh-CN" {
		t.Fatalf("provider rewrite dropped localeOverride: %v\n%s", got, rewritten)
	}
	restored := removeYunqiaoCodexConfig(rewritten)
	if got := desktopLocale(t, restored); got != "zh-CN" {
		t.Fatalf("native restore dropped localeOverride: %v\n%s", got, restored)
	}
}

func TestEnsureDesktopLocaleOverrideWritesAndBacksUp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("LOCALAPPDATA", t.TempDir())
	path := filepath.Join(home, "config.toml")
	original := "model = \"gpt\"\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := ensureDesktopLocaleOverride()
	if err != nil || !changed {
		t.Fatalf("changed=%t err=%v", changed, err)
	}
	data, _ := os.ReadFile(path)
	if got := desktopLocale(t, string(data)); got != "zh-CN" {
		t.Fatalf("localeOverride=%v\n%s", got, data)
	}
	changed, err = ensureDesktopLocaleOverride()
	if err != nil || changed {
		t.Fatalf("second call changed=%t err=%v", changed, err)
	}
}

func TestChineseUIReadyRequiresChineseMajority(t *testing.T) {
	cases := []struct {
		state chineseLocaleState
		want  bool
	}{
		{chineseLocaleState{Installed: true, Active: true, VisibleChinese: 20, VisibleEnglish: 2}, true},
		{chineseLocaleState{Installed: true, Active: true, VisibleChinese: 2, VisibleEnglish: 0}, false},
		{chineseLocaleState{Installed: true, Active: true, VisibleChinese: 4, VisibleEnglish: 30}, false},
		{chineseLocaleState{Installed: true, Active: false, VisibleChinese: 20, VisibleEnglish: 0}, false},
		{chineseLocaleState{Installed: false, Active: true, VisibleChinese: 20}, false},
	}
	for _, tc := range cases {
		if got := chineseUIReady(tc.state); got != tc.want {
			t.Fatalf("chineseUIReady(%+v)=%t want %t", tc.state, got, tc.want)
		}
	}
}
