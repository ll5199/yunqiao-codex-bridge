package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func TestBridgeCatalogReplacesModelList(t *testing.T) {
	home := t.TempDir()
	path, err := writeBridgeModelCatalog(home, []string{"removed-model"}, smartRouterModel)
	if err != nil {
		t.Fatal(err)
	}
	next, err := writeBridgeModelCatalog(home, []string{"new-model", " new-model ", "retained-model", smartRouterModel}, "new-model")
	if err != nil || next != path {
		t.Fatalf("catalog was not replaced: %q %v", next, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct{ Models []bridgeCatalogModel }
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	var slugs []string
	for _, model := range payload.Models {
		slugs = append(slugs, model.Slug)
		if model.Visibility != "list" || !model.SupportedInAPI {
			t.Fatalf("model hidden: %s", model.Slug)
		}
		if model.Slug == "new-model" && model.Priority != 0 {
			t.Fatal("selected model not first")
		}
	}
	want := []string{"new-model", "retained-model", smartRouterModel}
	if !reflect.DeepEqual(slugs, want) {
		t.Fatalf("got %v, want %v", slugs, want)
	}
	for _, models := range [][]string{nil, {smartRouterModel}, {"other"}} {
		if _, err := buildBridgeModelCatalog(models, "new-model"); err == nil {
			t.Fatal("accepted stale selected model")
		}
	}
}

func TestBridgeCatalogConfigRoundTrip(t *testing.T) {
	original := "[model_providers.other]\nname = \"Other\"\n"
	path := filepath.Join(t.TempDir(), "云桥 catalog.json")
	if err := checkBridgeCatalogConflict(original); err != nil {
		t.Fatal(err)
	}
	relay := updateCodexConfigWithAuth(original, "http://127.0.0.1:9230/v1", "new-model", false, path)
	if err := checkBridgeCatalogConflict(relay); err != nil {
		t.Fatal(err)
	}
	relay = updateCodexConfigWithAuth(relay, "http://127.0.0.1:9230/v1", "new-model", false, path)
	var decoded map[string]any
	if err := toml.Unmarshal([]byte(relay), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["model_catalog_json"] != path || decoded["model"] != "new-model" || decoded["model_provider"] != providerID {
		t.Fatalf("missing managed settings: %v", decoded)
	}
	if restored := removeYunqiaoCodexConfig(relay); restored != original {
		t.Fatalf("official config changed: %q", restored)
	}
	if err := checkBridgeCatalogConflict("'model_catalog_json' = 'custom.json'\n" + original); err == nil {
		t.Fatal("allowed overwrite of a custom catalog")
	}
}

// Verify the same JSON and TOML the launcher generates against Codex's actual
// app-server model/list, twice with different catalogs and a clean config home.
func TestBridgeCatalogCodexAppServer(t *testing.T) {
	binary := os.Getenv("YUNQIAO_CODEX_TEST_BINARY")
	if binary == "" {
		t.Skip("set YUNQIAO_CODEX_TEST_BINARY to run Codex app-server integration")
	}
	home := t.TempDir()
	configPath := filepath.Join(home, "config.toml")
	for _, model := range []string{"yunqiao-test-previous", "yunqiao-test-latest"} {
		path, err := writeBridgeModelCatalog(home, []string{model}, model)
		if err != nil {
			t.Fatal(err)
		}
		config := updateCodexConfigWithAuth("", "http://127.0.0.1:1/v1", model, false, path)
		if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		t.Run(model, func(t *testing.T) {
			got := listAppServerModels(t, binary, home)
			want := []string{smartRouterModel, model}
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("model/list: got %v, want %v", got, want)
			}
		})
	}
}

func listAppServerModels(t *testing.T, binary, home string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "app-server")
	cmd.Dir = home
	cmd.Env = []string{"CODEX_HOME=" + home, "HOME=" + home, "USERPROFILE=" + home, "PATH=" + os.Getenv("PATH"), "SystemRoot=" + os.Getenv("SystemRoot")}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); cancel(); _ = cmd.Wait() }()
	send := func(payload string) {
		t.Helper()
		if _, err := fmt.Fprintln(in, payload); err != nil {
			t.Fatal(err)
		}
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 4<<10), 4<<20)
	read := func(id int) json.RawMessage {
		t.Helper()
		for scanner.Scan() {
			var response struct {
				ID            int
				Result, Error json.RawMessage
			}
			if json.Unmarshal(scanner.Bytes(), &response) != nil || response.ID != id {
				continue
			}
			if len(response.Error) > 0 {
				t.Fatalf("app-server RPC %d: %s", id, response.Error)
			}
			return response.Result
		}
		t.Fatal(errors.Join(io.EOF, scanner.Err(), ctx.Err()))
		return nil
	}
	send(`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"yunqiao-catalog-test","version":"1"}}}`)
	_ = read(1)
	send(`{"method":"initialized"}`)
	send(`{"id":2,"method":"model/list","params":{"includeHidden":false}}`)
	var result struct {
		Data []struct {
			Model  string
			Hidden bool
		}
	}
	if err := json.Unmarshal(read(2), &result); err != nil {
		t.Fatal(err)
	}
	var models []string
	for _, m := range result.Data {
		if m.Hidden || strings.TrimSpace(m.Model) == "" {
			t.Fatalf("invalid model/list entry: %+v", m)
		}
		models = append(models, m.Model)
	}
	sort.Strings(models)
	return models
}

func TestBridgeCatalogPreservesBuiltinFidelity(t *testing.T) {
	allowlist := []string{
		"gpt-6-astra",
		"gpt-6-luna",
		"gpt-6-sol",
		"gpt-6.1-sol",
		"gpt-6.2-sol",
		"gpt-6.2-astra",
		"gpt-6.3-astra",
	}
	raw, err := buildBridgeModelCatalog(allowlist, "gpt-6.3-astra")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	bySlug := make(map[string]map[string]any, len(payload.Models))
	for _, m := range payload.Models {
		bySlug[stringValue(m["slug"])] = m
	}

	astra := bySlug["gpt-6.3-astra"]
	if astra == nil {
		t.Fatal("missing gpt-6.3-astra entry")
	}
	messages, ok := astra["model_messages"].(map[string]any)
	if !ok {
		t.Fatal("missing model_messages on gpt-6.3-astra")
	}
	if len(stringValue(messages["instructions_template"])) < 15000 {
		t.Fatalf("instructions_template too short: %d", len(stringValue(messages["instructions_template"])))
	}
	if len(stringValue(messages["persistent_instructions"])) < 3000 {
		t.Fatalf("persistent_instructions too short: %d", len(stringValue(messages["persistent_instructions"])))
	}
	if len(stringValue(astra["base_instructions"])) < 15000 {
		t.Fatalf("base_instructions not mirrored: %d", len(stringValue(astra["base_instructions"])))
	}
	if astra["supports_search_tool"] != true {
		t.Fatalf("supports_search_tool = %v, want true", astra["supports_search_tool"])
	}
	if astra["tool_mode"] != "code_mode_only" {
		t.Fatalf("tool_mode = %v, want code_mode_only", astra["tool_mode"])
	}
	if astra["apply_patch_tool_type"] != "freeform" {
		t.Fatalf("apply_patch_tool_type = %v, want freeform", astra["apply_patch_tool_type"])
	}
	if astra["supports_parallel_tool_calls"] != true {
		t.Fatalf("supports_parallel_tool_calls = %v, want true", astra["supports_parallel_tool_calls"])
	}
	if astra["support_verbosity"] != true {
		t.Fatalf("support_verbosity = %v, want true", astra["support_verbosity"])
	}
	if catalogIntFromAny(astra["context_window"], 0) != 272000 {
		t.Fatalf("context_window = %v, want 272000", astra["context_window"])
	}
	if astra["default_reasoning_level"] != "low" {
		t.Fatalf("default_reasoning_level = %v, want low", astra["default_reasoning_level"])
	}
	if astra["prefer_websockets"] != false {
		t.Fatalf("prefer_websockets = %v, want false", astra["prefer_websockets"])
	}
	for _, stripped := range []string{"upgrade", "availability_nux", "minimal_client_version", "available_in_plans"} {
		if _, exists := astra[stripped]; exists {
			t.Fatalf("field %s should be omitted in relay catalog", stripped)
		}
	}
	efforts := extractEffortNames(astra["supported_reasoning_levels"])
	wantEfforts := []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	if !reflect.DeepEqual(efforts, wantEfforts) {
		t.Fatalf("gpt-6.3-astra efforts = %v, want %v", efforts, wantEfforts)
	}

	if catalogIntFromAny(bySlug["gpt-6.2-sol"]["context_window"], 0) != 500000 {
		t.Fatalf("gpt-6.2-sol context_window = %v, want 500000", bySlug["gpt-6.2-sol"]["context_window"])
	}
	if bySlug["gpt-6-luna"]["default_reasoning_level"] != "medium" {
		t.Fatalf("gpt-6-luna default_reasoning_level = %v, want medium", bySlug["gpt-6-luna"]["default_reasoning_level"])
	}
	for _, slug := range allowlist {
		entry := bySlug[slug]
		if entry == nil {
			t.Fatalf("missing allowlist model %s", slug)
		}
		if len(stringValue(entry["base_instructions"])) < 10000 {
			t.Fatalf("%s base_instructions too short: %d", slug, len(stringValue(entry["base_instructions"])))
		}
		if entry["supports_search_tool"] != true || entry["supports_parallel_tool_calls"] != true {
			t.Fatalf("%s missing tool capabilities", slug)
		}
		if !containsString(extractEffortNames(entry["supported_reasoning_levels"]), "xhigh") {
			t.Fatalf("%s missing xhigh reasoning level", slug)
		}
	}
}

func TestBridgeCatalogRuntimeCacheOverridesEmbedded(t *testing.T) {
	home := t.TempDir()
	customInstructions := strings.Repeat("Custom runtime Codex instructions. ", 30)
	cachePayload := map[string]any{
		"fetched_at": "2026-12-28T00:00:00Z",
		"models": []map[string]any{
			{
				"slug":                    "gpt-6.3-astra",
				"display_name":            "GPT-6.3-Astra Runtime",
				"description":             "Runtime cached entry",
				"context_window":          384000,
				"default_reasoning_level": "medium",
				"supported_reasoning_levels": []map[string]any{
					{"effort": "low", "description": "Low"},
					{"effort": "medium", "description": "Medium"},
					{"effort": "xhigh", "description": "Extra High"},
				},
				"supports_search_tool":         true,
				"supports_parallel_tool_calls": true,
				"support_verbosity":            true,
				"prefer_websockets":            true,
				"minimal_client_version":       "9.9.9",
				"model_messages": map[string]any{
					"instructions_template": customInstructions,
				},
			},
		},
	}
	encoded, err := json.Marshal(cachePayload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, codexModelsCacheName), encoded, 0600); err != nil {
		t.Fatal(err)
	}

	path, err := writeBridgeModelCatalog(home, []string{"gpt-6.3-astra"}, "gpt-6.3-astra")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	var astra map[string]any
	for _, m := range payload.Models {
		if m["slug"] == "gpt-6.3-astra" {
			astra = m
		}
	}
	if astra == nil {
		t.Fatal("missing gpt-6.3-astra")
	}
	if catalogIntFromAny(astra["context_window"], 0) != 384000 {
		t.Fatalf("runtime cache did not override context_window: got %v", astra["context_window"])
	}
	if stringValue(astra["base_instructions"]) != customInstructions {
		t.Fatal("runtime cache instructions_template was not mirrored into base_instructions")
	}
	if astra["prefer_websockets"] != false {
		t.Fatal("prefer_websockets was not forced false")
	}
	if _, exists := astra["minimal_client_version"]; exists {
		t.Fatal("minimal_client_version was not stripped")
	}
}

func TestBridgeCatalogClonesFamilyAndSmartRouter(t *testing.T) {
	raw, err := buildBridgeModelCatalog([]string{"gpt-6.4-astra", "gpt-6.3-sol", "gpt-6.1-luna", "custom-unknown-model"}, smartRouterModel)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	bySlug := make(map[string]map[string]any, len(payload.Models))
	for _, m := range payload.Models {
		bySlug[stringValue(m["slug"])] = m
	}

	auto := bySlug[smartRouterModel]
	if auto == nil {
		t.Fatal("missing yunqiao-auto entry")
	}
	if auto["display_name"] != smartRouterDisplayName {
		t.Fatalf("yunqiao-auto display_name = %v, want %s", auto["display_name"], smartRouterDisplayName)
	}
	if catalogIntFromAny(auto["priority"], -1) != 0 {
		t.Fatalf("yunqiao-auto priority = %v, want 0", auto["priority"])
	}
	if !containsString(extractEffortNames(auto["supported_reasoning_levels"]), "persistent") {
		t.Fatal("yunqiao-auto did not clone gpt-6.3-astra reasoning levels")
	}
	if len(stringValue(auto["base_instructions"])) < 15000 || auto["supports_search_tool"] != true {
		t.Fatal("yunqiao-auto missing gpt-6.3-astra instructions or search tool")
	}

	astraNew := bySlug["gpt-6.4-astra"]
	if astraNew["display_name"] != "gpt-6.4-astra" || !containsString(extractEffortNames(astraNew["supported_reasoning_levels"]), "persistent") {
		t.Fatalf("gpt-6.4-astra did not clone gpt-6.3-astra: display=%v", astraNew["display_name"])
	}

	solNew := bySlug["gpt-6.3-sol"]
	if solNew["display_name"] != "gpt-6.3-sol" || catalogIntFromAny(solNew["context_window"], 0) != 500000 {
		t.Fatalf("gpt-6.3-sol did not clone gpt-6.2-sol: ctx=%v", solNew["context_window"])
	}

	lunaNew := bySlug["gpt-6.1-luna"]
	if lunaNew["display_name"] != "gpt-6.1-luna" || lunaNew["default_reasoning_level"] != "medium" {
		t.Fatalf("gpt-6.1-luna did not clone gpt-6-luna: default=%v", lunaNew["default_reasoning_level"])
	}

	unknown := bySlug["custom-unknown-model"]
	if unknown["display_name"] != "custom-unknown-model" || unknown["supports_search_tool"] != true || len(stringValue(unknown["base_instructions"])) < 15000 {
		t.Fatal("unknown model did not clone flagship template")
	}
}

func extractEffortNames(raw any) []string {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, stringValue(m["effort"]))
		}
	}
	return out
}
