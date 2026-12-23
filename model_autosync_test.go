package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type fakeSyncEnv struct {
	mu        sync.Mutex
	ops       sync.Mutex
	state     modelSyncSnapshot
	persisted []string
	logs      []string
	statuses  []string
	notified  int
	catalog   []string
}

func (f *fakeSyncEnv) deps(fetch func(string, string) (string, []string, error)) startupSyncDeps {
	return startupSyncDeps{
		snapshot: func() modelSyncSnapshot {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.state
		},
		commit: func(baseURL string, models []string, selected string) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.state.baseURL, f.state.models, f.state.model = baseURL, append([]string(nil), models...), selected
			f.state.generation++
		},
		lockOps:   f.ops.Lock,
		unlockOps: f.ops.Unlock,
		fetch:     fetch,
		persist: func(_, _ string, models []string, selected string) error {
			f.persisted = append(append([]string(nil), models...), "selected="+selected)
			return nil
		},
		catalog: func(models []string, _ string) (bool, error) {
			f.catalog = append([]string(nil), models...)
			return true, nil
		},
		log:    func(event, detail string) { f.logs = append(f.logs, event+" "+detail) },
		status: func(message string) { f.statuses = append(f.statuses, message) },
		notify: func() { f.notified++ },
	}
}

func staticFetch(models ...string) func(string, string) (string, []string, error) {
	return func(base string, _ string) (string, []string, error) { return base, models, nil }
}

func TestStartupSyncUpdatesAndPersistsModels(t *testing.T) {
	env := &fakeSyncEnv{state: modelSyncSnapshot{
		baseURL: "https://relay.example/v1", apiKey: "k",
		models: []string{"gpt-5.6-luna", "gpt-6-sol", "old-model", smartRouterModel},
		model:  smartRouterModel,
	}}
	out := runStartupModelSync(env.deps(staticFetch("gpt-6.3-astra", "gpt-6-sol", "gpt-6-luna")))
	if out.Skipped || out.Failed || out.Stale || !out.Changed {
		t.Fatalf("unexpected outcome %+v", out)
	}
	want := []string{"gpt-6-luna", "gpt-6-sol", "gpt-6.3-astra", smartRouterModel}
	if !reflect.DeepEqual(env.state.models, want) {
		t.Fatalf("models = %v, want %v", env.state.models, want)
	}
	if !reflect.DeepEqual(env.persisted, append(append([]string(nil), want...), "selected="+smartRouterModel)) {
		t.Fatalf("persisted = %v", env.persisted)
	}
	if !reflect.DeepEqual(env.catalog, want) {
		t.Fatalf("catalog models = %v", env.catalog)
	}
	if env.notified != 1 {
		t.Fatalf("frontend notified %d times, want 1", env.notified)
	}
	if len(env.statuses) != 1 || !strings.Contains(env.statuses[0], "共 3 个") {
		t.Fatalf("status = %v", env.statuses)
	}
}

func TestStartupSyncSkippedWithoutKey(t *testing.T) {
	env := &fakeSyncEnv{state: modelSyncSnapshot{baseURL: "https://relay.example/v1", models: []string{"a"}}}
	called := false
	out := runStartupModelSync(env.deps(func(string, string) (string, []string, error) {
		called = true
		return "", nil, nil
	}))
	if !out.Skipped || called || env.notified != 0 || len(env.persisted) != 0 {
		t.Fatalf("expected skip without API key, got %+v called=%t", out, called)
	}
}

func TestStartupSyncFailureKeepsCachedList(t *testing.T) {
	cached := []string{"gpt-6-sol", smartRouterModel}
	for name, fetch := range map[string]func(string, string) (string, []string, error){
		"network error": func(string, string) (string, []string, error) { return "", nil, errors.New("连接模型接口失败") },
		"empty list":    staticFetch(),
	} {
		env := &fakeSyncEnv{state: modelSyncSnapshot{baseURL: "https://relay.example/v1", apiKey: "k", models: cached, model: smartRouterModel}}
		out := runStartupModelSync(env.deps(fetch))
		if !out.Failed || !reflect.DeepEqual(env.state.models, cached) || len(env.persisted) != 0 || env.catalog != nil || env.notified != 0 {
			t.Fatalf("%s: cached list not kept: %+v state=%v", name, out, env.state.models)
		}
		if len(env.logs) == 0 || !strings.HasPrefix(env.logs[0], "models.startup_sync_failed") {
			t.Fatalf("%s: failure not logged: %v", name, env.logs)
		}
	}
}

func TestStartupSyncDropsResultWhenLaunchOrManualSyncHappened(t *testing.T) {
	cached := []string{"manual-model", smartRouterModel}
	env := &fakeSyncEnv{state: modelSyncSnapshot{baseURL: "https://relay.example/v1", apiKey: "k", models: []string{"old", smartRouterModel}, model: smartRouterModel}}
	out := runStartupModelSync(env.deps(func(base, _ string) (string, []string, error) {
		// Simulate the user launching Codex (or saving) while the request is in flight.
		env.ops.Lock()
		env.mu.Lock()
		env.state.models = cached
		env.state.generation++
		env.mu.Unlock()
		env.ops.Unlock()
		return base, []string{"gpt-6-sol"}, nil
	}))
	if !out.Stale || !reflect.DeepEqual(env.state.models, cached) || len(env.persisted) != 0 || env.notified != 0 {
		t.Fatalf("stale startup result applied: %+v state=%v", out, env.state.models)
	}
}

func TestStartupSyncFallsBackWhenSelectedModelRemoved(t *testing.T) {
	env := &fakeSyncEnv{state: modelSyncSnapshot{baseURL: "https://relay.example/v1", apiKey: "k", models: []string{"gone-model", smartRouterModel}, model: "gone-model"}}
	out := runStartupModelSync(env.deps(staticFetch("gpt-6-sol", "gpt-6-luna")))
	if out.Failed || out.Selected != smartRouterModel || env.state.model != smartRouterModel {
		t.Fatalf("expected fallback to %s, got %+v model=%s", smartRouterModel, out, env.state.model)
	}
	if got := chooseDefaultModel([]string{"gpt-6-sol", "gpt-6-luna"}, "gone-model"); got != "gpt-6-sol" {
		t.Fatalf("without auto entry fallback should be first model, got %s", got)
	}
}

func TestStartupSyncPersistFailureKeepsCachedList(t *testing.T) {
	cached := []string{"gpt-6-sol", smartRouterModel}
	env := &fakeSyncEnv{state: modelSyncSnapshot{baseURL: "https://relay.example/v1", apiKey: "k", models: cached, model: smartRouterModel}}
	deps := env.deps(staticFetch("gpt-6-luna"))
	deps.persist = func(string, string, []string, string) error { return errors.New("disk full") }
	out := runStartupModelSync(deps)
	if !out.Failed || !reflect.DeepEqual(env.state.models, cached) || env.notified != 0 {
		t.Fatalf("persist failure changed state: %+v %v", out, env.state.models)
	}
}

func TestRefreshBridgeModelCatalogOnlyInRelayMode(t *testing.T) {
	home := t.TempDir()
	catalogPath := filepath.Join(home, bridgeModelCatalogName)

	// Official mode: no yunqiao catalog setting -> nothing written.
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(`model = "gpt-6-sol"`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	wrote, err := refreshBridgeModelCatalog(home, []string{"gpt-6-sol"}, smartRouterModel)
	if err != nil || wrote {
		t.Fatalf("official mode: wrote=%t err=%v", wrote, err)
	}
	if _, err := os.Stat(catalogPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("catalog should not be created in official mode")
	}

	// Relay mode: config points at the bridge catalog -> rewritten.
	relay := `model = "yunqiao-auto"` + "\n" + "model_catalog_json = " + quoteToml(catalogPath) + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(relay), 0600); err != nil {
		t.Fatal(err)
	}
	wrote, err = refreshBridgeModelCatalog(home, []string{"gpt-6.3-astra", "gpt-6-sol"}, smartRouterModel)
	if err != nil || !wrote {
		t.Fatalf("relay mode: wrote=%t err=%v", wrote, err)
	}
	body, err := os.ReadFile(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"gpt-6.3-astra", "gpt-6-sol", smartRouterModel} {
		if !strings.Contains(string(body), `"`+slug+`"`) {
			t.Fatalf("catalog missing %s: %s", slug, body)
		}
	}
	if strings.Contains(string(body), "gpt-5.6") {
		t.Fatalf("catalog contains unexpected model: %s", body)
	}
	after, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	if string(after) != relay {
		t.Fatalf("config.toml must not be modified by startup sync")
	}
}

func quoteToml(value string) string {
	return strconv.Quote(value)
}

func TestModelListDiffAndSameSet(t *testing.T) {
	if !sameModelSet([]string{"a", "b"}, []string{" b", "a"}) || sameModelSet([]string{"a"}, []string{"a", "b"}) {
		t.Fatal("sameModelSet wrong")
	}
	if got := modelListDiff([]string{"a", "b"}, []string{"b", "c"}); got != "added=[c] removed=[a]" {
		t.Fatalf("diff = %s", got)
	}
	if syncedModelCount([]string{"a", smartRouterModel, ""}) != 1 {
		t.Fatal("syncedModelCount should exclude yunqiao-auto")
	}
}
