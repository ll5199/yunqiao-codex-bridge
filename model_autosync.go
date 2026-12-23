package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Startup model sync (v1.6.15): once per launcher start, re-fetch the relay
// model list in the background so models added or removed on the relay show up
// without the user clicking 获取模型 again.

// syncedModelCount counts real relay models, excluding the virtual
// yunqiao-auto entry, matching the "已同步 N 个" label on the main screen.
func syncedModelCount(models []string) int {
	count := 0
	for _, model := range models {
		if model = strings.TrimSpace(model); model != "" && model != smartRouterModel {
			count++
		}
	}
	return count
}

// sameModelSet reports whether two model lists contain the same names,
// ignoring order and surrounding spaces.
func sameModelSet(a, b []string) bool {
	set := func(list []string) map[string]bool {
		out := make(map[string]bool, len(list))
		for _, item := range list {
			if item = strings.TrimSpace(item); item != "" {
				out[item] = true
			}
		}
		return out
	}
	left, right := set(a), set(b)
	if len(left) != len(right) {
		return false
	}
	for item := range left {
		if !right[item] {
			return false
		}
	}
	return true
}

// modelListDiff describes which models were added or removed.
func modelListDiff(before, after []string) string {
	in := func(list []string, name string) bool {
		for _, item := range list {
			if strings.TrimSpace(item) == name {
				return true
			}
		}
		return false
	}
	var added, removed []string
	for _, item := range after {
		item = strings.TrimSpace(item)
		if item != "" && !in(before, item) {
			added = append(added, item)
		}
	}
	for _, item := range before {
		item = strings.TrimSpace(item)
		if item != "" && !in(after, item) {
			removed = append(removed, item)
		}
	}
	return fmt.Sprintf("added=[%s] removed=[%s]", strings.Join(added, ","), strings.Join(removed, ","))
}

// codexUsesBridgeCatalog reports whether the Codex config.toml currently points
// at the launcher's model catalog (i.e. Codex was last configured for relay
// mode by the launcher). Official-account launches remove that setting.
func codexUsesBridgeCatalog(configToml string) bool {
	for _, line := range strings.Split(configToml, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "model_catalog_json") {
			continue
		}
		if _, value, ok := strings.Cut(line, "="); ok && strings.Contains(value, bridgeModelCatalogName) {
			return true
		}
	}
	return false
}

// refreshBridgeModelCatalog rewrites ~/.codex/yunqiao-model-catalog.json when
// Codex is configured to use it. It never creates the catalog for users who do
// not use relay mode and never touches config.toml. Returns whether it wrote.
func refreshBridgeModelCatalog(codexHome string, models []string, selected string) (bool, error) {
	existing, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("读取 Codex 配置失败：%w", err)
	}
	if !codexUsesBridgeCatalog(string(existing)) {
		return false, nil
	}
	if !containsString(withSmartRouterModel(models), selected) {
		selected = chooseDefaultModel(withSmartRouterModel(models), selected)
	}
	if _, err := writeBridgeModelCatalog(codexHome, models, selected); err != nil {
		return false, err
	}
	return true, nil
}

// modelSyncSnapshot is the launcher state the startup sync compares against.
type modelSyncSnapshot struct {
	baseURL    string
	apiKey     string
	models     []string
	model      string
	generation uint64
}

// startupSyncDeps are the platform operations used by the startup sync.
// lockOps/unlockOps must guard the same mutex as manual fetch, save and launch.
type startupSyncDeps struct {
	snapshot  func() modelSyncSnapshot
	commit    func(baseURL string, models []string, selected string)
	lockOps   func()
	unlockOps func()
	fetch     func(baseURL, apiKey string) (string, []string, error)
	persist   func(baseURL, apiKey string, models []string, selected string) error
	catalog   func(models []string, selected string) (bool, error)
	log       func(event, detail string)
	status    func(message string)
	notify    func()
	codexRun  func() bool
}

type startupSyncOutcome struct {
	Skipped  bool
	Failed   bool
	Stale    bool
	Changed  bool
	Models   []string
	Selected string
}

// runStartupModelSync fetches the relay models and, if nothing else changed
// the saved connection meanwhile, stores them like a manual sync would.
//
// The network request runs without locks so launching Codex or a manual fetch
// is never blocked by it. Applying the result takes deps.lockOps (the same mutex
// manual fetch / save / launch use). If the user launched Codex while the
// request was in flight, the launch already fetched fresh models itself and
// bumped the generation, so the startup result is dropped as stale.
func runStartupModelSync(deps startupSyncDeps) startupSyncOutcome {
	start := deps.snapshot()
	baseURL, apiKey := strings.TrimSpace(start.baseURL), strings.TrimSpace(start.apiKey)
	generation := start.generation
	if apiKey == "" || baseURL == "" {
		deps.log("models.startup_sync_skipped", "no saved base URL or API key")
		return startupSyncOutcome{Skipped: true}
	}

	resolved, models, err := deps.fetch(baseURL, apiKey)
	if err != nil {
		deps.log("models.startup_sync_failed", "keeping cached model list: "+err.Error())
		deps.status("启动时自动同步模型失败，继续使用上次保存的模型列表。")
		return startupSyncOutcome{Failed: true}
	}
	models = withSmartRouterModel(models)
	if syncedModelCount(models) == 0 {
		deps.log("models.startup_sync_failed", "keeping cached model list: relay returned no models")
		deps.status("启动时自动同步模型失败，继续使用上次保存的模型列表。")
		return startupSyncOutcome{Failed: true}
	}

	deps.lockOps()
	defer deps.unlockOps()

	current := deps.snapshot()
	stale := current.generation != generation || strings.TrimSpace(current.apiKey) != apiKey || strings.TrimSpace(current.baseURL) != baseURL
	before := append([]string(nil), current.models...)
	previousSelected := current.model
	if stale {
		deps.log("models.startup_sync_stale", "connection or models changed during startup sync; keeping newer list")
		return startupSyncOutcome{Stale: true}
	}

	selected := previousSelected
	if !containsString(models, selected) {
		selected = chooseDefaultModel(models, previousSelected)
	}
	if strings.TrimSpace(resolved) == "" {
		resolved = baseURL
	}
	if err := deps.persist(resolved, apiKey, models, selected); err != nil {
		deps.log("models.startup_sync_persist_failed", "keeping cached model list: "+err.Error())
		deps.status("启动时自动同步模型失败，继续使用上次保存的模型列表。")
		return startupSyncOutcome{Failed: true}
	}

	deps.commit(resolved, models, selected)

	changed := !sameModelSet(before, models)
	catalogNote := "catalog=unchanged"
	if deps.catalog != nil {
		wrote, catalogErr := deps.catalog(models, selected)
		switch {
		case catalogErr != nil:
			catalogNote = "catalog=error: " + catalogErr.Error()
		case wrote:
			catalogNote = "catalog=rewritten"
		default:
			catalogNote = "catalog=not_in_relay_mode"
		}
	}
	running := deps.codexRun != nil && deps.codexRun()
	deps.log("models.startup_sync_ok", fmt.Sprintf("models=%d changed=%t %s selected=%s codex_running=%t %s",
		syncedModelCount(models), changed, modelListDiff(before, models), selected, running, catalogNote))

	count := syncedModelCount(models)
	message := fmt.Sprintf("启动时已自动同步模型，共 %d 个。", count)
	if changed {
		message = fmt.Sprintf("启动时已自动同步模型，共 %d 个（列表有变化）。", count)
		if running {
			message += "Codex 正在运行，重新启动 Codex 后生效。"
		}
	}
	deps.status(message)
	if deps.notify != nil {
		deps.notify()
	}
	return startupSyncOutcome{Changed: changed, Models: models, Selected: selected}
}
