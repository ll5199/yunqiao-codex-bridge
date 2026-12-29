package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

const maxBridgeUpdateBytes int64 = 100 << 20

// updateConfigURL is the one address compiled into the client. The file lists
// the update manifests to check, so the update server can be changed by
// editing it, like routing-policy.json.
const updateConfigURL = "https://index.velyn65.com/download/update-config.json"

// builtinUpdateManifestURLs are used when update-config.json is unreachable.
var builtinUpdateManifestURLs = []string{
	"https://index.velyn65.com/download/latest.json",
}

type updateConfig struct {
	ManifestURLs []string `json:"manifest_urls"`
}

// parseUpdateConfig returns the https manifest URLs listed in update-config.json.
func parseUpdateConfig(body []byte) ([]string, error) {
	var config updateConfig
	if err := json.Unmarshal(body, &config); err != nil {
		return nil, errors.New("更新配置格式无效")
	}
	urls := make([]string, 0, len(config.ManifestURLs))
	for _, raw := range config.ManifestURLs {
		if raw = strings.TrimSpace(raw); isHTTPSURL(raw) {
			urls = append(urls, raw)
		}
	}
	if len(urls) == 0 {
		return nil, errors.New("更新配置没有可用的清单地址")
	}
	return urls, nil
}

type bridgeUpdateManifest struct {
	Version     string `json:"version"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256"`
	Notes       string `json:"notes"`
	// ManifestURL optionally moves the update source: clients remember it and
	// check it first from then on.
	ManifestURL string `json:"manifest_url,omitempty"`
	// Optional server-controlled forced update fields (backward compatible).
	MinVersion   string `json:"min_version,omitempty"`
	Force        bool   `json:"force,omitempty"`
	ForceMessage string `json:"force_message,omitempty"`
}

func parseBridgeUpdateManifest(body []byte) (bridgeUpdateManifest, error) {
	var manifest bridgeUpdateManifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return manifest, errors.New("更新清单格式无效")
	}
	manifest.Version = trimVersionPrefix(manifest.Version)
	manifest.MinVersion = trimVersionPrefix(manifest.MinVersion)
	manifest.DownloadURL = strings.TrimSpace(manifest.DownloadURL)
	manifest.SHA256 = strings.ToLower(strings.TrimSpace(manifest.SHA256))
	manifest.Notes = strings.TrimSpace(manifest.Notes)
	manifest.ForceMessage = strings.TrimSpace(manifest.ForceMessage)
	manifest.ManifestURL = strings.TrimSpace(manifest.ManifestURL)
	if manifest.ManifestURL != "" && !isHTTPSURL(manifest.ManifestURL) {
		manifest.ManifestURL = ""
	}
	if manifest.Version == "" || manifest.DownloadURL == "" {
		return manifest, errors.New("更新清单缺少版本号或下载地址")
	}
	if !isHTTPSURL(manifest.DownloadURL) {
		return manifest, errors.New("更新清单中的下载地址必须是 https")
	}
	if len(manifest.SHA256) != 64 {
		return manifest, errors.New("更新清单 SHA-256 格式无效")
	}
	if _, err := hex.DecodeString(manifest.SHA256); err != nil {
		return manifest, errors.New("更新清单 SHA-256 不是有效十六进制")
	}
	return manifest, nil
}

type updateDecisionKind string

const (
	updateNone     updateDecisionKind = "none"
	updateOptional updateDecisionKind = "optional"
	updateForced   updateDecisionKind = "forced"
)

type updateDecision struct {
	Kind         updateDecisionKind
	Available    bool
	Forced       bool
	Current      string
	Latest       string
	MinVersion   string
	Notes        string
	ForceMessage string
	DownloadURL  string
}

// evaluateUpdateDecision decides whether an update is none, optional, or forced.
// Rule: forced if (manifest.Force && current < manifest.Version) or
// (manifest.MinVersion != "" && current < manifest.MinVersion).
func evaluateUpdateDecision(currentVersion string, manifest bridgeUpdateManifest) updateDecision {
	current := trimVersionPrefix(currentVersion)
	latest := trimVersionPrefix(manifest.Version)
	minVer := trimVersionPrefix(manifest.MinVersion)
	hasNewer := latest != "" && compareVersions(current, latest) < 0
	belowMin := minVer != "" && compareVersions(current, minVer) < 0
	forced := (manifest.Force && hasNewer) || belowMin

	decision := updateDecision{
		Kind:         updateNone,
		Available:    false,
		Forced:       false,
		Current:      current,
		Latest:       latest,
		MinVersion:   minVer,
		Notes:        truncateUpdateNotes(strings.TrimSpace(manifest.Notes), 700),
		ForceMessage: strings.TrimSpace(manifest.ForceMessage),
		DownloadURL:  strings.TrimSpace(manifest.DownloadURL),
	}
	if forced {
		decision.Kind = updateForced
		decision.Available = true
		decision.Forced = true
	} else if hasNewer {
		decision.Kind = updateOptional
		decision.Available = true
	}
	return decision
}

func truncateUpdateNotes(value string, maxRunes int) string {
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes]) + "…"
}

func formatForcedUpdateLaunchError(current, latest string) string {
	if latest != "" {
		return fmt.Sprintf("当前版本 v%s 已停止支持，请先更新到 v%s 后再启动 Codex。", current, latest)
	}
	return fmt.Sprintf("当前版本 v%s 已停止支持，请先完成更新后再启动 Codex。", current)
}

func verifyFileSHA256(path, expected string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actual, strings.TrimSpace(expected)) {
		return fmt.Errorf("Bridge 更新校验失败：期望 %s，实际 %s", expected, actual)
	}
	return nil
}

func hostAllowed(host string, allowedHosts []string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	for _, pattern := range allowedHosts {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if strings.HasPrefix(pattern, "*.") {
			suffix := strings.TrimPrefix(pattern, "*")
			if strings.HasSuffix(host, suffix) && host != strings.TrimPrefix(suffix, ".") {
				return true
			}
			continue
		}
		if host == pattern {
			return true
		}
	}
	return false
}

func isHTTPSURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && parsed.Scheme == "https" && parsed.Host != ""
}

// updateManifestSources lists where to look: the manifests named by
// update-config.json, then the remembered source, then the built-in fallback,
// without duplicates.
func updateManifestSources(configured []string, remembered string) []string {
	candidates := append(append(append([]string{}, configured...), strings.TrimSpace(remembered)), builtinUpdateManifestURLs...)
	sources := make([]string, 0, len(candidates))
	seen := make(map[string]bool)
	for _, source := range candidates {
		if source != "" && isHTTPSURL(source) && !seen[source] {
			seen[source] = true
			sources = append(sources, source)
		}
	}
	return sources
}

// resolveUpdateManifest reads every source (following one manifest_url hop
// each) and returns the newest valid manifest with the URL it came from, so
// a server left on an old version can never hide a newer release.
func resolveUpdateManifest(sources []string, fetch func(string) ([]byte, error)) (bridgeUpdateManifest, string, error) {
	var best bridgeUpdateManifest
	bestSource := ""
	var failures []string
	visited := make(map[string]bool)
	succeeded := make(map[string]bool)
	consider := func(source string) (bridgeUpdateManifest, bool) {
		if visited[source] {
			return bridgeUpdateManifest{}, false
		}
		visited[source] = true
		body, err := fetch(source)
		if err == nil {
			var manifest bridgeUpdateManifest
			if manifest, err = parseBridgeUpdateManifest(body); err == nil {
				succeeded[source] = true
				if bestSource == "" || compareVersions(manifest.Version, best.Version) > 0 {
					best, bestSource = manifest, source
				}
				return manifest, true
			}
		}
		failures = append(failures, fmt.Sprintf("%s：%v", source, err))
		return bridgeUpdateManifest{}, false
	}
	for _, source := range sources {
		if manifest, ok := consider(source); ok && manifest.ManifestURL != "" {
			consider(manifest.ManifestURL)
		}
	}
	if bestSource == "" {
		return best, "", fmt.Errorf("所有更新源都不可用：%s", strings.Join(failures, "；"))
	}
	// Prefer the location the newest manifest points at for future checks.
	if best.ManifestURL != "" && succeeded[best.ManifestURL] {
		bestSource = best.ManifestURL
	}
	return best, bestSource, nil
}
