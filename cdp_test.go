package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInjectionContainsIndependentSentinelAndModelPatch(t *testing.T) {
	for _, expected := range []string{
		"__yunqiaoCodexBridgeInstalled",
		"list-models-for-host",
		"model/list",
		"Response.prototype.json",
		`text === "yunqiao"`,
		`localeOverride`,
		`installStatsigSetter`,
		`wrapGetLayer`,
		`patchStatsigPrototype`,
		`layerPatched`,
		`__yunqiaoChineseLocaleStatus`,
		`fallbackInstalled`,
		`uiTranslations`,
		`[data-testid='conversation-turn']`,
		`__YUNQIAO_LOCALIZATION_ONLY__`,
		`生成的图片`,
		`__yunqiaoAcceptProxyImages`,
		`127.0.0.1:9230/yunqiao/images`,
		`data-testid='conversation-turn'`,
		`.composer-footer`,
		`mountImageCard`,
		`继续对话`,
		`renderedImageKeys`,
	} {
		if !strings.Contains(rendererInjection, expected) {
			t.Fatalf("injection is missing %q", expected)
		}
	}
	if strings.Contains(rendererInjection, "window.location.reload()") {
		t.Fatal("locale injection still uses a renderer reload")
	}
	for _, removed := range []string{"vscode://codex/", "localeSyncStarted", "process-restart.v1", "restartRequired: true"} {
		if strings.Contains(rendererInjection, removed) {
			t.Fatalf("locale injection still uses the removed renderer setting route: %q", removed)
		}
	}
	for _, unsafe := range []string{"captureImages(payload)", "captureImages(event?.data)", "captureImages(result)", "proxyImageRecoveryChecked"} {
		if strings.Contains(rendererInjection, unsafe) {
			t.Fatalf("renderer may mislabel an uploaded or historical image as generated: %q", unsafe)
		}
	}
	if !strings.Contains(rendererInjection, `__yunqiaoCodexBridgeInstalled = "`+rendererBridgeVersion+`"`) {
		t.Fatal("renderer bridge version does not match the CDP watchdog")
	}
	if strings.Contains(rendererInjection, "patchModelArray(value, true)") {
		t.Fatal("injection still patches arbitrary arrays")
	}
	for _, forbidden := range []string{"patchGraph", "patchReactState", "window.dispatchEvent =", "__reactFiber", "__reactProps"} {
		if strings.Contains(rendererInjection, forbidden) {
			t.Fatalf("injection still contains unsafe global patch %q", forbidden)
		}
	}
	for _, expected := range []string{"modelResponseLooksPatchable", `String(name) === "107580212"`, "requestIds.size === 0", "appServerPatchDisabled", "use-host-config-"} {
		if !strings.Contains(rendererInjection, expected) {
			t.Fatalf("injection is missing guarded model patch %q", expected)
		}
	}
	if strings.Contains(rendererInjection, `|| document.querySelector("main")`) {
		t.Fatal("image renderer still falls back to the whole main page")
	}
}

func TestRendererHealthExpressionChecksVersionAndHeartbeat(t *testing.T) {
	expression := rendererHealthExpression(3, `model-"quoted"`)
	for _, expected := range []string{rendererBridgeVersion, "s.models===3", "s.heartbeat", `model-\"quoted\"`} {
		if !strings.Contains(expression, expected) {
			t.Fatalf("health expression is missing %q: %s", expected, expression)
		}
	}
	if strings.Contains(expression, "__yunqiaoChineseLocaleStatus") {
		t.Fatal("model bridge must not be reinjected when localization is pending")
	}
}

func TestNativeMenuInjectionUsesElectronMainProcess(t *testing.T) {
	for _, expected := range []string{"process.mainModule", "globalThis.require", "process.getBuiltinModule", "Menu.setApplicationMenu", `status: "pending"`, `["File", "文件"]`} {
		if !strings.Contains(nativeMenuInjection, expected) {
			t.Fatalf("native menu injection is missing %q", expected)
		}
	}
}

func TestLocalizationOnlyExpressionDoesNotInjectModels(t *testing.T) {
	expression := localizationExpression()
	for _, expected := range []string{"__YUNQIAO_LOCALIZATION_ONLY__=true", "__YUNQIAO_INJECT_MODELS__=[]", rendererBridgeVersion} {
		if !strings.Contains(expression, expected) {
			t.Fatalf("localization-only expression is missing %q", expected)
		}
	}
}

func TestImagesWithInlineDataEmbedsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, []byte("png-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	delivered := imagesWithInlineData([]proxyImage{{ID: "a", MimeType: "image/png", FilePath: path}, {ID: "missing"}})
	if delivered[0].DataURL != "data:image/png;base64,cG5nLWJ5dGVz" {
		t.Fatalf("unexpected data url %q", delivered[0].DataURL)
	}
	if delivered[1].DataURL != "" {
		t.Fatalf("missing file should not inline data")
	}
}

func TestSaveImageToDownloadsKeepsExistingFiles(t *testing.T) {
	store := newPersistentImageStore(t.TempDir(), nil)
	png := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	if !store.add(png) {
		t.Fatal("image not stored")
	}
	id := store.list()[0].ID
	directory := t.TempDir()
	first, err := saveImageToDownloads(store, id, directory)
	if err != nil {
		t.Fatal(err)
	}
	second, err := saveImageToDownloads(store, id, directory)
	if err != nil {
		t.Fatal(err)
	}
	if first == second || !strings.Contains(filepath.Base(second), "(1)") {
		t.Fatalf("second save should get a new name: %s %s", first, second)
	}
	if _, err := saveImageToDownloads(store, "missing", directory); err == nil {
		t.Fatal("missing image should fail")
	}
}

func TestPendingImagesForRenderer(t *testing.T) {
	images := []proxyImage{
		{ID: "a", ConversationKey: "thread:a", CreatedAt: 1},
		{ID: "b", ConversationKey: "thread:b", CreatedAt: 1},
		{ID: "new", CreatedAt: 5000},
		{ID: "old", CreatedAt: 1},
	}
	ids := func(list []proxyImage) string {
		var names []string
		for _, image := range list {
			names = append(names, image.ID)
		}
		return strings.Join(names, ",")
	}
	if got := ids(pendingImagesForRenderer(images, &rendererImageState{Key: "thread:a", Visible: true}, 6000)); got != "a,new" {
		t.Fatalf("visible thread a: %s", got)
	}
	if got := ids(pendingImagesForRenderer(images, &rendererImageState{Key: "thread:a", Visible: true, Have: []string{"a", "new"}}, 6000)); got != "" {
		t.Fatalf("nothing missing: %s", got)
	}
	if got := ids(pendingImagesForRenderer(images, &rendererImageState{Key: "thread:b"}, 6000)); got != "b" {
		t.Fatalf("hidden page must not claim new images: %s", got)
	}
}
