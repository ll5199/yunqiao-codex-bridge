package main

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

const (
	bridgeModelCatalogName = "yunqiao-model-catalog.json"
	codexModelsCacheName   = "models_cache.json"
	smartRouterDisplayName = "智能模型"
	flagshipBuiltinSlug    = "gpt-6.3-astra"
)

//go:embed codex_builtin_models.json.gz
var embeddedCodexModelsGZ []byte

var (
	embeddedCatalogOnce   sync.Once
	embeddedCatalogModels []map[string]any
)

type catalogReasoningLevel struct {
	Effort      string `json:"effort"`
	Description string `json:"description"`
}

type bridgeCatalogModel struct {
	Slug                       string                  `json:"slug"`
	DisplayName                string                  `json:"display_name"`
	Description                string                  `json:"description"`
	BaseInstructions           string                  `json:"base_instructions"`
	DefaultReasoningLevel      string                  `json:"default_reasoning_level"`
	SupportedReasoningLevels   []catalogReasoningLevel `json:"supported_reasoning_levels"`
	ShellType                  string                  `json:"shell_type"`
	Visibility                 string                  `json:"visibility"`
	SupportedInAPI             bool                    `json:"supported_in_api"`
	Priority                   int                     `json:"priority"`
	SupportVerbosity           bool                    `json:"support_verbosity"`
	TruncationPolicy           map[string]any          `json:"truncation_policy"`
	ExperimentalSupportedTools []string                `json:"experimental_supported_tools"`
}

func loadEmbeddedCodexCatalog() []map[string]any {
	embeddedCatalogOnce.Do(func() {
		reader, err := gzip.NewReader(bytes.NewReader(embeddedCodexModelsGZ))
		if err != nil {
			return
		}
		defer reader.Close()
		raw, err := io.ReadAll(reader)
		if err != nil {
			return
		}
		embeddedCatalogModels = parseRawCodexCatalog(raw)
	})
	return embeddedCatalogModels
}

func parseRawCodexCatalog(raw []byte) []map[string]any {
	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	valid := make([]map[string]any, 0, len(payload.Models))
	for _, entry := range payload.Models {
		if entry == nil {
			continue
		}
		slug := strings.TrimSpace(stringValue(entry["slug"]))
		if slug == "" || !hasCatalogInstructions(entry) {
			continue
		}
		valid = append(valid, entry)
	}
	return valid
}

func hasCatalogInstructions(entry map[string]any) bool {
	if messages, ok := entry["model_messages"].(map[string]any); ok {
		if strings.TrimSpace(stringValue(messages["instructions_template"])) != "" {
			return true
		}
	}
	return len(strings.TrimSpace(stringValue(entry["base_instructions"]))) >= 500
}

func loadRuntimeCodexCatalog(codexHome string) []map[string]any {
	if strings.TrimSpace(codexHome) == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, codexModelsCacheName))
	if err != nil {
		return nil
	}
	return parseRawCodexCatalog(raw)
}

func mergeCodexCatalogs(embedded, runtime []map[string]any) []map[string]any {
	merged := make([]map[string]any, 0, len(embedded)+len(runtime))
	indexBySlug := make(map[string]int, len(embedded)+len(runtime))
	for _, entry := range embedded {
		key := strings.ToLower(strings.TrimSpace(stringValue(entry["slug"])))
		if key == "" {
			continue
		}
		indexBySlug[key] = len(merged)
		merged = append(merged, entry)
	}
	for _, entry := range runtime {
		key := strings.ToLower(strings.TrimSpace(stringValue(entry["slug"])))
		if key == "" {
			continue
		}
		if idx, exists := indexBySlug[key]; exists {
			merged[idx] = entry
		} else {
			indexBySlug[key] = len(merged)
			merged = append(merged, entry)
		}
	}
	return merged
}

func selectBuiltinTemplate(slug string, catalog []map[string]any) (map[string]any, bool) {
	if len(catalog) == 0 {
		return nil, false
	}
	if slug == smartRouterModel {
		if flagship := findCatalogEntryBySlug(catalog, flagshipBuiltinSlug); flagship != nil {
			return flagship, false
		}
		if bestAstra := findNewestFamilyEntry(catalog, "astra"); bestAstra != nil {
			return bestAstra, false
		}
		return findFlagshipFallback(catalog), false
	}
	if exact := findCatalogEntryBySlug(catalog, slug); exact != nil {
		return exact, true
	}
	lower := strings.ToLower(slug)
	for _, family := range []string{"astra", "sol", "luna", "terra"} {
		if strings.Contains(lower, family) {
			if match := findNewestFamilyEntry(catalog, family); match != nil {
				return match, false
			}
		}
	}
	if flagship := findCatalogEntryBySlug(catalog, flagshipBuiltinSlug); flagship != nil {
		return flagship, false
	}
	return findFlagshipFallback(catalog), false
}

func findCatalogEntryBySlug(catalog []map[string]any, slug string) map[string]any {
	target := strings.ToLower(strings.TrimSpace(slug))
	for _, entry := range catalog {
		if strings.ToLower(strings.TrimSpace(stringValue(entry["slug"]))) == target {
			return entry
		}
	}
	return nil
}

func findNewestFamilyEntry(catalog []map[string]any, family string) map[string]any {
	var best map[string]any
	var bestVer []int
	for _, entry := range catalog {
		entrySlug := strings.ToLower(strings.TrimSpace(stringValue(entry["slug"])))
		if !strings.Contains(entrySlug, family) {
			continue
		}
		ver := parseModelVersion(entrySlug)
		if best == nil || compareVersionSlices(ver, bestVer) > 0 {
			best = entry
			bestVer = ver
		}
	}
	return best
}

func findFlagshipFallback(catalog []map[string]any) map[string]any {
	var best map[string]any
	bestPriority := int(^uint(0) >> 1)
	for _, entry := range catalog {
		if strings.ToLower(stringValue(entry["visibility"])) != "list" {
			continue
		}
		p := catalogIntFromAny(entry["priority"], bestPriority)
		if best == nil || p < bestPriority {
			best = entry
			bestPriority = p
		}
	}
	if best != nil {
		return best
	}
	return catalog[0]
}

func parseModelVersion(slug string) []int {
	var nums []int
	start := -1
	for i := 0; i <= len(slug); i++ {
		isDigit := i < len(slug) && slug[i] >= '0' && slug[i] <= '9'
		if isDigit && start == -1 {
			start = i
		} else if !isDigit && start != -1 {
			if n, err := strconv.Atoi(slug[start:i]); err == nil {
				nums = append(nums, n)
			}
			start = -1
		}
	}
	return nums
}

func compareVersionSlices(a, b []int) int {
	maxLen := len(a)
	if len(b) > maxLen {
		maxLen = len(b)
	}
	for i := 0; i < maxLen; i++ {
		av, bv := 0, 0
		if i < len(a) {
			av = a[i]
		}
		if i < len(b) {
			bv = b[i]
		}
		if av != bv {
			if av > bv {
				return 1
			}
			return -1
		}
	}
	return 0
}

func catalogIntFromAny(value any, fallback int) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	default:
		return fallback
	}
}

func deepCloneJSONValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = deepCloneJSONValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = deepCloneJSONValue(item)
		}
		return out
	default:
		return v
	}
}

func buildRelayCatalogEntry(slug string, priority int, catalog []map[string]any) map[string]any {
	template, exact := selectBuiltinTemplate(slug, catalog)
	if template == nil {
		return fallbackRelayCatalogEntry(slug, priority)
	}
	entry, ok := deepCloneJSONValue(template).(map[string]any)
	if !ok {
		return fallbackRelayCatalogEntry(slug, priority)
	}

	// Mirror model_messages.instructions_template into base_instructions when absent,
	// matching Codex's legacy wire compatibility so both newer and older Codex clients
	// receive the full built-in system instructions.
	if strings.TrimSpace(stringValue(entry["base_instructions"])) == "" {
		if messages, ok := entry["model_messages"].(map[string]any); ok {
			if tmpl := stringValue(messages["instructions_template"]); strings.TrimSpace(tmpl) != "" {
				entry["base_instructions"] = tmpl
			}
		}
	}

	entry["slug"] = slug
	entry["visibility"] = "list"
	entry["supported_in_api"] = true
	entry["priority"] = priority
	entry["prefer_websockets"] = false
	delete(entry, "upgrade")
	delete(entry, "availability_nux")
	delete(entry, "minimal_client_version")
	delete(entry, "available_in_plans")

	if slug == smartRouterModel {
		entry["display_name"] = smartRouterDisplayName
		entry["description"] = "根据任务自动选择可用模型"
	} else if !exact {
		entry["display_name"] = slug
		entry["description"] = "云桥 API"
	} else {
		if strings.TrimSpace(stringValue(entry["display_name"])) == "" {
			entry["display_name"] = slug
		}
		if strings.TrimSpace(stringValue(entry["description"])) == "" {
			entry["description"] = "云桥 API"
		}
	}
	return entry
}

func fallbackRelayCatalogEntry(slug string, priority int) map[string]any {
	name, description := slug, "云桥 API"
	if slug == smartRouterModel {
		name, description = smartRouterDisplayName, "根据任务自动选择可用模型"
	}
	return map[string]any{
		"slug":                  slug,
		"display_name":          name,
		"description":           description,
		"base_instructions":     "You are Codex, a coding assistant. Help the user complete their tasks. Follow project instructions, inspect relevant context, and verify your work when possible.",
		"default_reasoning_level": "medium",
		"supported_reasoning_levels": []catalogReasoningLevel{
			{Effort: "low", Description: "Low"},
			{Effort: "medium", Description: "Medium"},
			{Effort: "high", Description: "High"},
		},
		"shell_type":                   "shell_command",
		"visibility":                   "list",
		"supported_in_api":             true,
		"priority":                     priority,
		"support_verbosity":            false,
		"truncation_policy":            map[string]any{"mode": "tokens", "limit": 10000},
		"experimental_supported_tools": []string{},
	}
}

func buildBridgeModelCatalog(models []string, selected string) ([]byte, error) {
	return buildBridgeModelCatalogWithTemplates(models, selected, loadEmbeddedCodexCatalog())
}

func buildBridgeModelCatalogWithTemplates(models []string, selected string, templates []map[string]any) ([]byte, error) {
	models = withSmartRouterModel(models)
	if !containsString(models, selected) {
		return nil, errors.New("当前模型不在已同步的列表中，请重新同步模型")
	}
	entries := make([]map[string]any, 0, len(models))
	for _, slug := range models {
		priority := len(entries) + 2
		if slug == selected {
			priority = 0
		} else if slug == smartRouterModel {
			priority = 1
		}
		entries = append(entries, buildRelayCatalogEntry(slug, priority, templates))
	}
	return json.MarshalIndent(struct {
		Models []map[string]any `json:"models"`
	}{Models: entries}, "", "  ")
}

func checkBridgeCatalogConflict(existing string) error {
	var config map[string]any
	if err := toml.Unmarshal([]byte(removeYunqiaoCodexConfig(existing)), &config); err != nil {
		return fmt.Errorf("读取现有 Codex 配置失败，未覆盖原文件：%w", err)
	}
	if _, exists := config["model_catalog_json"]; exists {
		return errors.New("Codex 已配置自定义 model_catalog_json。请先备份并移除此设置，再使用云桥同步模型")
	}
	return nil
}

func writeBridgeModelCatalog(codexHome string, models []string, selected string) (string, error) {
	templates := mergeCodexCatalogs(loadEmbeddedCodexCatalog(), loadRuntimeCodexCatalog(codexHome))
	body, err := buildBridgeModelCatalogWithTemplates(models, selected, templates)
	if err != nil {
		return "", err
	}
	path := filepath.Join(codexHome, bridgeModelCatalogName)
	f, err := os.CreateTemp(codexHome, ".yunqiao-models-*.json")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(append(body, '\n'))
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return "", err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return "", fmt.Errorf("替换 Codex 模型目录失败：%w", err)
	}
	return path, nil
}
