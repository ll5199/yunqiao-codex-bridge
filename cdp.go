package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed inject.js
var rendererInjection string

//go:embed native_menu.js
var nativeMenuInjection string

type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

const rendererBridgeVersion = "1.5.15"

type chineseLocaleState struct {
	Installed         bool   `json:"installed"`
	Active            bool   `json:"active"`
	OfficialSetting   bool   `json:"officialSetting"`
	FallbackInstalled bool   `json:"fallbackInstalled"`
	RestartRequired   bool   `json:"restartRequired"`
	Translated        int    `json:"translated"`
	VisibleChinese    int    `json:"visibleChinese"`
	VisibleEnglish    int    `json:"visibleEnglish"`
	LayerPatched      bool   `json:"layerPatched"`
	HTMLLang          string `json:"htmlLang"`
	Mode              string `json:"mode"`
	Error             string `json:"error"`
	Heartbeat         int64  `json:"heartbeat"`
}

type nativeMenuState struct {
	Status    string   `json:"status"`
	Reason    string   `json:"reason"`
	Changed   int      `json:"changed"`
	TopLabels []string `json:"topLabels"`
}

func rendererExpression(models []string, defaultModel string) string {
	modelJSON, _ := json.Marshal(models)
	defaultJSON, _ := json.Marshal(defaultModel)
	return "window.__YUNQIAO_NATIVE_CATALOG__=false;window.__YUNQIAO_LOCALIZATION_ONLY__=false;window.__YUNQIAO_INJECT_MODELS__=" + string(modelJSON) +
		";window.__YUNQIAO_INJECT_DEFAULT__=" + string(defaultJSON) + ";\n" + rendererInjection
}

func localizationExpression() string {
	return "window.__YUNQIAO_NATIVE_CATALOG__=false;window.__YUNQIAO_LOCALIZATION_ONLY__=true;window.__YUNQIAO_INJECT_MODELS__=[];window.__YUNQIAO_INJECT_DEFAULT__='';\n" + rendererInjection
}

func relayToolsExpression() string {
	return "window.__YUNQIAO_NATIVE_CATALOG__=true;window.__YUNQIAO_LOCALIZATION_ONLY__=false;window.__YUNQIAO_INJECT_MODELS__=[];window.__YUNQIAO_INJECT_DEFAULT__='';\n" + rendererInjection
}

func injectRelayToolsIntoCodex(port int, progress func(string)) error {
	return injectExpressionIntoCodex(port, relayToolsExpression(), "正在加载 Codex 汉化与辅助功能…", progress)
}

func injectIntoCodex(port int, models []string, defaultModel string, progress func(string)) error {
	if len(models) == 0 {
		return errors.New("没有可注入的模型")
	}
	return injectExpressionIntoCodex(port, rendererExpression(models, defaultModel), "正在向官方 Codex 注入模型列表…", progress)
}

func injectLocalizationIntoCodex(port int, progress func(string)) error {
	return injectExpressionIntoCodex(port, localizationExpression(), "正在向官方 Codex 注入中文界面…", progress)
}

func injectExpressionIntoCodex(port int, expression, progressText string, progress func(string)) error {

	client := &http.Client{Timeout: 1500 * time.Millisecond}
	deadline := time.Now().Add(28 * time.Second)
	injected := make(map[string]bool)
	var firstSuccess time.Time
	var lastError error

	for time.Now().Before(deadline) {
		targets, err := listCDPTargets(client, port)
		if err != nil {
			lastError = err
			time.Sleep(300 * time.Millisecond)
			continue
		}
		for _, target := range targets {
			if target.WebSocketDebuggerURL == "" || injected[target.ID] ||
				(target.Type != "page" && target.Type != "webview") ||
				strings.HasPrefix(target.URL, "devtools://") {
				continue
			}
			if progress != nil {
				progress(progressText)
			}
			if err := injectTarget(target.WebSocketDebuggerURL, expression); err != nil {
				lastError = err
				continue
			}
			injected[target.ID] = true
			if firstSuccess.IsZero() {
				firstSuccess = time.Now()
			}
		}
		if !firstSuccess.IsZero() && time.Since(firstSuccess) > 3*time.Second {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	if len(injected) > 0 {
		return nil
	}
	if lastError != nil {
		return fmt.Errorf("没有连接到 Codex 调试页面：%w", lastError)
	}
	return errors.New("没有发现 Codex 调试页面；请确认官方 Codex 已完全退出后再启动")
}

func maintainCodexInjection(port int, models []string, defaultModel string, done <-chan struct{}, logger func(string, string)) {
	if len(models) == 0 {
		return
	}
	maintainRendererInjection(port, rendererExpression(models, defaultModel), rendererHealthExpression(len(models), defaultModel), done, logger)
}

func maintainRendererInjection(port int, expression, healthExpression string, done <-chan struct{}, logger func(string, string)) {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	failures := make(map[string]int)
	lastReinjected := make(map[string]time.Time)
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		}
		targets, err := listCDPTargets(client, port)
		if err != nil {
			continue
		}
		for _, target := range targets {
			if target.WebSocketDebuggerURL == "" ||
				(target.Type != "page" && target.Type != "webview") ||
				strings.HasPrefix(target.URL, "devtools://") {
				continue
			}
			healthy, healthErr := targetBridgeHealthy(target.WebSocketDebuggerURL, healthExpression)
			if healthErr == nil && healthy {
				delete(failures, target.ID)
				delete(lastReinjected, target.ID)
				continue
			}
			// Peripheral Codex windows may not run the renderer heartbeat. Do not
			// repeatedly execute the full injection in them every five seconds.
			if last := lastReinjected[target.ID]; !last.IsZero() && time.Since(last) < 2*time.Minute {
				continue
			}
			if err := injectTarget(target.WebSocketDebuggerURL, expression); err != nil {
				failures[target.ID]++
				count := failures[target.ID]
				if logger != nil && (count == 1 || count%10 == 0) {
					logger("bridge.reinject_failed", fmt.Sprintf("target=%s error=%s", safeLogID(target.ID), err.Error()))
				}
				continue
			}
			delete(failures, target.ID)
			lastReinjected[target.ID] = time.Now()
			if logger != nil {
				logger("bridge.reinjected", fmt.Sprintf("target=%s", safeLogID(target.ID)))
			}
		}
	}
}

func rendererHealthExpression(modelCount int, defaultModel string) string {
	defaultJSON, _ := json.Marshal(defaultModel)
	return fmt.Sprintf("(() => { const s=window.__yunqiaoCodexBridgeStatus; return window.__yunqiaoCodexBridgeInstalled===%q && s?.installed===true && s.models===%d && window.__yunqiaoCodexDefaultModel===%s && Date.now()-Number(s.heartbeat||0)<90000; })()", rendererBridgeVersion, modelCount, defaultJSON)
}

func targetBridgeHealthy(webSocketURL, expression string) (bool, error) {
	socket, err := dialWebSocket(webSocketURL)
	if err != nil {
		return false, err
	}
	defer socket.Close()
	result, err := socket.command("Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
	})
	if err != nil {
		return false, err
	}
	if exception, ok := result["exceptionDetails"]; ok && exception != nil {
		return false, nil
	}
	remote, _ := result["result"].(map[string]any)
	value, _ := remote["value"].(bool)
	return value, nil
}

func listCDPTargets(client *http.Client, port int) ([]cdpTarget, error) {
	response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json/list", port))
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("DevTools HTTP %d", response.StatusCode)
	}
	var targets []cdpTarget
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&targets); err != nil {
		return nil, err
	}
	return targets, nil
}

func injectTarget(webSocketURL, expression string) error {
	socket, err := dialWebSocket(webSocketURL)
	if err != nil {
		return err
	}
	defer socket.Close()

	_, pageError := socket.command("Page.addScriptToEvaluateOnNewDocument", map[string]any{
		"source": expression,
	})
	result, err := socket.command("Runtime.evaluate", map[string]any{
		"expression":    expression,
		"awaitPromise":  false,
		"returnByValue": true,
	})
	if err != nil {
		return fmt.Errorf("执行页面注入失败：%w", err)
	}
	if exception, ok := result["exceptionDetails"]; ok && exception != nil {
		encoded, _ := json.Marshal(exception)
		return fmt.Errorf("页面脚本异常：%s", encoded)
	}
	if pageError != nil {
		// Current page was injected successfully. A future reload may require
		// launching through the bridge again when this target lacks Page domain.
		return nil
	}
	return nil
}

// chineseUIReady reports whether the visible Codex UI is predominantly Chinese.
// A few fallback translations on an otherwise English page are not enough.
func chineseUIReady(state chineseLocaleState) bool {
	if !state.Installed || !state.Active {
		return false
	}
	if state.VisibleChinese < 3 || state.VisibleChinese < state.VisibleEnglish {
		return false
	}
	return true
}

func describeChineseLocaleState(state chineseLocaleState) string {
	return fmt.Sprintf("mode=%s active=%t official_catalog=%t layer_patched=%t fallback=%t translated=%d visible_zh=%d visible_en=%d html_lang=%s error=%q",
		state.Mode, state.Active, state.OfficialSetting, state.LayerPatched, state.FallbackInstalled, state.Translated, state.VisibleChinese, state.VisibleEnglish, state.HTMLLang, state.Error)
}

func waitForChineseLocalization(port int, timeout time.Duration) (chineseLocaleState, error) {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	deadline := time.Now().Add(timeout)
	var lastState chineseLocaleState
	var lastError error
	for time.Now().Before(deadline) {
		targets, err := listCDPTargets(client, port)
		if err != nil {
			lastError = err
			time.Sleep(250 * time.Millisecond)
			continue
		}
		for _, target := range targets {
			if target.WebSocketDebuggerURL == "" ||
				(target.Type != "page" && target.Type != "webview") ||
				strings.HasPrefix(target.URL, "devtools://") {
				continue
			}
			state, err := targetChineseLocaleState(target.WebSocketDebuggerURL)
			if err != nil {
				lastError = err
				continue
			}
			if state.Installed {
				lastState = state
			}
			if chineseUIReady(state) {
				return state, nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if lastState.Installed {
		return lastState, fmt.Errorf("中文界面未生效（可见中文 %d 处，英文 %d 处，官方中文包=%t，多语言开关补丁=%t）：%s",
			lastState.VisibleChinese, lastState.VisibleEnglish, lastState.OfficialSetting, lastState.LayerPatched, describeChineseLocaleState(lastState))
	}
	if lastError != nil {
		return lastState, fmt.Errorf("无法确认中文界面：%w", lastError)
	}
	return lastState, errors.New("无法确认中文界面注入状态")
}

func targetChineseLocaleState(webSocketURL string) (chineseLocaleState, error) {
	var state chineseLocaleState
	socket, err := dialWebSocket(webSocketURL)
	if err != nil {
		return state, err
	}
	defer socket.Close()
	result, err := socket.command("Runtime.evaluate", map[string]any{
		"expression":    "JSON.stringify(window.__yunqiaoChineseLocaleStatus || null)",
		"returnByValue": true,
	})
	if err != nil {
		return state, err
	}
	if exception, ok := result["exceptionDetails"]; ok && exception != nil {
		return state, errors.New("读取中文界面状态时页面脚本异常")
	}
	value, ok := runtimeStringValue(result)
	if !ok || value == "" || value == "null" {
		return state, nil
	}
	if err := json.Unmarshal([]byte(value), &state); err != nil {
		return state, fmt.Errorf("解析中文界面状态失败：%w", err)
	}
	return state, nil
}

func runtimeStringValue(result map[string]any) (string, bool) {
	remote, _ := result["result"].(map[string]any)
	value, ok := remote["value"].(string)
	return value, ok
}

func localizeNativeMenu(port int) error {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	deadline := time.Now().Add(30 * time.Second)
	var lastError error
	for time.Now().Before(deadline) {
		targets, err := listCDPTargets(client, port)
		if err != nil {
			lastError = err
			time.Sleep(400 * time.Millisecond)
			continue
		}
		var selected *cdpTarget
		for index := range targets {
			if targets[index].Type == "node" && targets[index].WebSocketDebuggerURL != "" {
				selected = &targets[index]
				break
			}
		}
		if selected == nil {
			for index := range targets {
				if targets[index].WebSocketDebuggerURL != "" {
					selected = &targets[index]
					break
				}
			}
		}
		if selected == nil {
			lastError = errors.New("没有发现 Electron 主进程")
			time.Sleep(400 * time.Millisecond)
			continue
		}
		socket, err := dialWebSocket(selected.WebSocketDebuggerURL)
		if err != nil {
			lastError = err
			time.Sleep(400 * time.Millisecond)
			continue
		}
		result, commandErr := socket.command("Runtime.evaluate", map[string]any{
			"expression":    nativeMenuInjection,
			"awaitPromise":  true,
			"returnByValue": true,
		})
		socket.Close()
		if commandErr == nil {
			if exception, ok := result["exceptionDetails"]; ok && exception != nil {
				encoded, _ := json.Marshal(exception)
				lastError = fmt.Errorf("菜单脚本异常：%s", encoded)
			} else {
				value, ok := runtimeStringValue(result)
				if !ok {
					lastError = errors.New("菜单脚本没有返回状态")
				} else {
					var state nativeMenuState
					if err := json.Unmarshal([]byte(value), &state); err != nil {
						lastError = fmt.Errorf("菜单脚本状态无效：%w", err)
					} else if state.Status == "ok" {
						return nil
					} else if state.Reason != "" {
						lastError = errors.New(state.Reason)
					} else {
						lastError = fmt.Errorf("菜单汉化状态：%s", state.Status)
					}
				}
			}
		} else {
			lastError = commandErr
		}
		time.Sleep(400 * time.Millisecond)
	}
	if lastError == nil {
		lastError = errors.New("Electron 主进程调试接口不可用")
	}
	return lastError
}

// rendererImageState is what the injected page reports on every sync tick.
type rendererImageState struct {
	Key          string   `json:"key"`
	Visible      bool     `json:"visible"`
	Have         []string `json:"have"`
	Associations []struct {
		IDs []string `json:"ids"`
		Key string   `json:"key"`
	} `json:"associations"`
}

const rendererImageStateExpression = "(() => typeof window.__yunqiaoImageState === 'function' ? window.__yunqiaoImageState() : null)()"

// The page cannot reach the local proxy and loses its image list when Codex
// reloads it, so the bridge asks each page which conversation is open and
// which images it holds, and sends whatever that conversation is missing.
func syncProxyImagesToCodex(port int, proxy *apiProxy) {
	if proxy == nil {
		return
	}
	ticker := time.NewTicker(750 * time.Millisecond)
	defer ticker.Stop()
	deliveryErrors := make(map[string]int)
	lastKeys := make(map[string]string)
	for {
		select {
		case <-proxy.done:
			return
		case <-ticker.C:
		}

		if len(proxy.store.list()) == 0 {
			continue
		}
		client := &http.Client{Timeout: 1500 * time.Millisecond}
		targets, err := listCDPTargets(client, port)
		if err != nil {
			continue
		}
		for _, target := range targets {
			if target.WebSocketDebuggerURL == "" ||
				(target.Type != "page" && target.Type != "webview") ||
				strings.HasPrefix(target.URL, "devtools://") {
				continue
			}
			handleImageDownloadRequests(target.WebSocketDebuggerURL, proxy)
			state, err := readRendererImageState(target.WebSocketDebuggerURL)
			if err != nil || state == nil {
				continue
			}
			if state.Key != lastKeys[target.ID] {
				lastKeys[target.ID] = state.Key
				if proxy.logger != nil {
					proxy.logger("image.conversation", fmt.Sprintf("target=%s key=%s visible=%t have=%d", safeLogID(target.ID), safeLogID(state.Key), state.Visible, len(state.Have)))
				}
			}
			// Only the window the user is looking at may claim new images,
			// otherwise a background page could take them into its own thread.
			if state.Visible {
				for _, association := range state.Associations {
					proxy.store.associate(association.IDs, association.Key)
				}
			}
			pending := pendingImagesForRenderer(proxy.store.list(), state, proxy.startedAt)
			if len(pending) == 0 {
				continue
			}
			payload, err := json.Marshal(imagesWithInlineData(pending))
			if err != nil {
				continue
			}
			expression := "(() => { if (typeof window.__yunqiaoAcceptProxyImages !== 'function') " +
				"throw new Error('Yunqiao renderer bridge is not ready'); " +
				"return window.__yunqiaoAcceptProxyImages(" + string(payload) + "); })()"
			if err := evaluateTarget(target.WebSocketDebuggerURL, expression); err != nil {
				deliveryErrors[target.ID]++
				count := deliveryErrors[target.ID]
				if proxy.logger != nil && (count == 1 || count == 10 || count%100 == 0) {
					proxy.logger("image.delivery_error", fmt.Sprintf("target=%s error=%s", safeLogID(target.ID), err.Error()))
				}
				continue
			}
			delete(deliveryErrors, target.ID)
			if proxy.logger != nil {
				proxy.logger("image.delivered", fmt.Sprintf("target=%s count=%d key=%s", safeLogID(target.ID), len(pending), safeLogID(state.Key)))
			}
		}
	}
}

func readRendererImageState(webSocketURL string) (*rendererImageState, error) {
	value, err := evaluateTargetValue(webSocketURL, rendererImageStateExpression)
	if err != nil || value == nil {
		return nil, err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var state rendererImageState
	if err := json.Unmarshal(encoded, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// pendingImagesForRenderer picks the images the page should hold but lacks:
// those of its open conversation, plus new unclaimed ones for the visible page.
func pendingImagesForRenderer(images []proxyImage, state *rendererImageState, startedAt int64) []proxyImage {
	have := make(map[string]bool, len(state.Have))
	for _, id := range state.Have {
		have[id] = true
	}
	pending := make([]proxyImage, 0)
	for _, image := range images {
		if have[image.ID] {
			continue
		}
		belongsHere := image.ConversationKey != "" && image.ConversationKey == state.Key
		newUnclaimed := state.Visible && image.ConversationKey == "" && image.CreatedAt >= startedAt-5000
		if belongsHere || newUnclaimed {
			pending = append(pending, image)
		}
	}
	// The page keeps at most 20 images; sending more would evict and resend forever.
	if len(pending) > 20 {
		pending = pending[len(pending)-20:]
	}
	return pending
}

// maxInlineImageBytes bounds the data: URL sent over DevTools per image.
const maxInlineImageBytes = 16 << 20

type deliveredImage struct {
	proxyImage
	DataURL string `json:"data_url,omitempty"`
}

// The Codex page may be unable to load http://127.0.0.1 resources (CSP or
// private network rules), so the image bytes travel with the DevTools call.
func imagesWithInlineData(images []proxyImage) []deliveredImage {
	delivered := make([]deliveredImage, 0, len(images))
	for _, image := range images {
		item := deliveredImage{proxyImage: image}
		if info, err := os.Stat(image.FilePath); err == nil && info.Size() <= maxInlineImageBytes {
			if data, err := os.ReadFile(image.FilePath); err == nil {
				mimeType := image.MimeType
				if mimeType == "" {
					mimeType = "image/png"
				}
				item.DataURL = "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
			}
		}
		delivered = append(delivered, item)
	}
	return delivered
}

// revealSavedFile shows a saved download to the user (Explorer on Windows).
var revealSavedFile = func(string) {}

// Codex suppresses downloads started by the page, so the page queues image
// IDs and the bridge copies the stored originals into the Downloads folder.
func handleImageDownloadRequests(webSocketURL string, proxy *apiProxy) {
	value, err := evaluateTargetValue(webSocketURL,
		"(() => typeof window.__yunqiaoTakeDownloadRequests === 'function' ? window.__yunqiaoTakeDownloadRequests() : [])()")
	if err != nil {
		return
	}
	requests, _ := value.([]any)
	for _, raw := range requests {
		id, _ := raw.(string)
		if id == "" {
			continue
		}
		path, err := saveImageToDownloads(proxy.store, id, imageDownloadDirectory())
		result := map[string]any{"id": id, "ok": err == nil, "path": path}
		if err != nil {
			result["error"] = err.Error()
		} else {
			revealSavedFile(path)
		}
		if proxy.logger != nil {
			proxy.logger("image.download", fmt.Sprintf("id=%s ok=%t", safeLogID(id), err == nil))
		}
		encoded, _ := json.Marshal(result)
		_ = evaluateTarget(webSocketURL, "window.__yunqiaoDownloadResult?.("+string(encoded)+")")
	}
}

func imageDownloadDirectory() string {
	home := os.Getenv("USERPROFILE")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, "Downloads")
}

func saveImageToDownloads(store *imageStore, id, directory string) (string, error) {
	var found *proxyImage
	for _, image := range store.list() {
		if image.ID == id {
			image := image
			found = &image
			break
		}
	}
	if found == nil || found.FilePath == "" {
		return "", errors.New("找不到这张图片的原图")
	}
	data, err := os.ReadFile(found.FilePath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", err
	}
	name := filepath.Base(found.FileName)
	if name == "" || name == "." {
		name = "yunqiao-" + id + ".png"
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for index := 0; ; index++ {
		candidate := filepath.Join(directory, name)
		if index > 0 {
			candidate = filepath.Join(directory, fmt.Sprintf("%s (%d)%s", stem, index, ext))
		}
		file, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, writeErr := file.Write(data)
		closeErr := file.Close()
		if writeErr != nil {
			return "", writeErr
		}
		return candidate, closeErr
	}
}

func evaluateTargetValue(webSocketURL, expression string) (any, error) {
	socket, err := dialWebSocket(webSocketURL)
	if err != nil {
		return nil, err
	}
	defer socket.Close()
	result, err := socket.command("Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
	})
	if err != nil {
		return nil, err
	}
	if exception, ok := result["exceptionDetails"]; ok && exception != nil {
		return nil, errors.New("页面脚本异常")
	}
	remote, _ := result["result"].(map[string]any)
	return remote["value"], nil
}

func evaluateTarget(webSocketURL, expression string) error {
	socket, err := dialWebSocket(webSocketURL)
	if err != nil {
		return err
	}
	defer socket.Close()
	result, err := socket.command("Runtime.evaluate", map[string]any{
		"expression":    expression,
		"awaitPromise":  false,
		"returnByValue": true,
	})
	if err != nil {
		return err
	}
	if exception, ok := result["exceptionDetails"]; ok && exception != nil {
		encoded, _ := json.Marshal(exception)
		return fmt.Errorf("页面脚本异常：%s", encoded)
	}
	return nil
}

type websocketClient struct {
	connection net.Conn
	reader     *bufio.Reader
	nextID     int
}

func dialWebSocket(rawURL string) (*websocketClient, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme != "ws" {
		return nil, errors.New("只接受本机 ws:// DevTools 地址")
	}
	host := parsed.Host
	if !strings.Contains(host, ":") {
		host += ":80"
	}
	var dialer net.Dialer
	connection, err := dialer.DialContext(context.Background(), "tcp", host)
	if err != nil {
		return nil, err
	}
	client := &websocketClient{connection: connection, reader: bufio.NewReader(connection)}
	if err := client.handshake(parsed); err != nil {
		connection.Close()
		return nil, err
	}
	return client, nil
}

func (client *websocketClient) handshake(parsed *url.URL) error {
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		return err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	path := parsed.RequestURI()
	if path == "" {
		path = "/"
	}
	request := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + parsed.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n" +
		"Origin: http://127.0.0.1:" + parsed.Port() + "\r\n\r\n"
	if _, err := io.WriteString(client.connection, request); err != nil {
		return err
	}
	status, err := client.reader.ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.Contains(status, " 101 ") {
		return fmt.Errorf("WebSocket 握手失败：%s", strings.TrimSpace(status))
	}
	headers := make(map[string]string)
	for {
		line, err := client.reader.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		if name, value, ok := strings.Cut(line, ":"); ok {
			headers[strings.ToLower(strings.TrimSpace(name))] = strings.TrimSpace(value)
		}
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	expected := base64.StdEncoding.EncodeToString(sum[:])
	if headers["sec-websocket-accept"] != expected {
		return errors.New("WebSocket 服务端校验失败")
	}
	return nil
}

func (client *websocketClient) Close() error {
	_ = client.writeFrame(8, nil)
	return client.connection.Close()
}

func (client *websocketClient) command(method string, params any) (map[string]any, error) {
	client.nextID++
	id := client.nextID
	payload, err := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err != nil {
		return nil, err
	}
	_ = client.connection.SetDeadline(time.Now().Add(8 * time.Second))
	if err := client.writeFrame(1, payload); err != nil {
		return nil, err
	}
	for {
		message, err := client.readMessage()
		if err != nil {
			return nil, err
		}
		var response map[string]any
		if json.Unmarshal(message, &response) != nil {
			continue
		}
		responseID, _ := response["id"].(float64)
		if int(responseID) != id {
			continue
		}
		if cdpError, ok := response["error"]; ok {
			encoded, _ := json.Marshal(cdpError)
			return nil, errors.New(string(encoded))
		}
		if result, ok := response["result"].(map[string]any); ok {
			return result, nil
		}
		return map[string]any{}, nil
	}
}

func (client *websocketClient) writeFrame(opcode byte, payload []byte) error {
	header := []byte{0x80 | opcode}
	length := len(payload)
	switch {
	case length < 126:
		header = append(header, 0x80|byte(length))
	case length <= 65535:
		header = append(header, 0x80|126, byte(length>>8), byte(length))
	default:
		header = append(header, 0x80|127)
		size := make([]byte, 8)
		binary.BigEndian.PutUint64(size, uint64(length))
		header = append(header, size...)
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	header = append(header, mask...)
	masked := make([]byte, length)
	for index := range payload {
		masked[index] = payload[index] ^ mask[index%4]
	}
	if _, err := client.connection.Write(header); err != nil {
		return err
	}
	_, err := client.connection.Write(masked)
	return err
}

func (client *websocketClient) readMessage() ([]byte, error) {
	var combined []byte
	started := false
	for {
		first, err := client.reader.ReadByte()
		if err != nil {
			return nil, err
		}
		second, err := client.reader.ReadByte()
		if err != nil {
			return nil, err
		}
		final := first&0x80 != 0
		opcode := first & 0x0f
		masked := second&0x80 != 0
		length := uint64(second & 0x7f)
		switch length {
		case 126:
			var buffer [2]byte
			if _, err := io.ReadFull(client.reader, buffer[:]); err != nil {
				return nil, err
			}
			length = uint64(binary.BigEndian.Uint16(buffer[:]))
		case 127:
			var buffer [8]byte
			if _, err := io.ReadFull(client.reader, buffer[:]); err != nil {
				return nil, err
			}
			length = binary.BigEndian.Uint64(buffer[:])
		}
		if length > 16<<20 {
			return nil, errors.New("WebSocket 消息过大：" + strconv.FormatUint(length, 10))
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(client.reader, mask[:]); err != nil {
				return nil, err
			}
		}
		payload := make([]byte, int(length))
		if _, err := io.ReadFull(client.reader, payload); err != nil {
			return nil, err
		}
		if masked {
			for index := range payload {
				payload[index] ^= mask[index%4]
			}
		}
		switch opcode {
		case 8:
			return nil, errors.New("WebSocket 已关闭")
		case 9:
			if err := client.writeFrame(10, payload); err != nil {
				return nil, err
			}
			continue
		case 1:
			combined = append(combined[:0], payload...)
			started = true
		case 0:
			if started {
				combined = append(combined, payload...)
			}
		default:
			continue
		}
		if final && started {
			return combined, nil
		}
	}
}
