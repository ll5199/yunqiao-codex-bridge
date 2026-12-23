package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInjectionPatchesStatsigLayerGet(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	source, err := os.ReadFile("inject.js")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inject.js"), source, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `const fs = require("fs");
const vm = require("vm");
const source = fs.readFileSync("inject.js", "utf8");
function makeLayer(name, value) {
  return { name, __value: value, get(key, fallback) { return Object.prototype.hasOwnProperty.call(this.__value, key) ? this.__value[key] : fallback; } };
}
class StatsigClient {
  constructor() { this.layers = { "72216192": { enable_i18n: false }, "123": { enable_i18n: false } }; }
  getLayer(name) { return makeLayer(name, this.layers[name] || {}); }
  getDynamicConfig(name) { return { value: {}, get(key, fb) { return fb; } }; }
}
const client = new StatsigClient();
const documentStub = {
  documentElement: { lang: "en-US" }, body: null, readyState: "complete", addEventListener() {},
  createTreeWalker() { return { nextNode() { return null; } }; },
};
const windowStub = { __STATSIG__: { firstInstance: client, instances: { k: client } }, addEventListener() {}, removeEventListener() {} };
const context = {
  window: windowStub, document: documentStub, navigator: {},
  Node: { TEXT_NODE: 3, ELEMENT_NODE: 1 }, NodeFilter: { SHOW_TEXT: 4, SHOW_ELEMENT: 1 }, Element: class {},
  MutationObserver: class { observe() {} },
  localStorage: { getItem() { return null; }, setItem() {}, removeItem() {} },
  sessionStorage: { removeItem() {} }, crypto: {}, console,
  setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {},
};
context.globalThis = context;
vm.createContext(context);
vm.runInContext("window.__YUNQIAO_LOCALIZATION_ONLY__=true;" + source, context);
process.stdout.write(JSON.stringify({
  instance: client.getLayer("72216192").get("enable_i18n", false),
  prototype: StatsigClient.prototype.getLayer.call(client, "72216192").get("enable_i18n", false),
  otherLayer: client.getLayer("123").get("enable_i18n", false),
}));
`
	path := filepath.Join(dir, "layer_test.js")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, path)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, out)
	}
	var result struct {
		Instance   bool `json:"instance"`
		Prototype  bool `json:"prototype"`
		OtherLayer bool `json:"otherLayer"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("bad node output: %v\n%s", err, out)
	}
	if !result.Instance || !result.Prototype {
		t.Fatalf("getLayer(72216192) enable_i18n not forced: %s", out)
	}
	if result.OtherLayer {
		t.Fatalf("unrelated layer was changed: %s", out)
	}
}
