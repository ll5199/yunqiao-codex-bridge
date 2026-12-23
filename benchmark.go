package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultNativeResponsesURL = "https://chatgpt.com/backend-api/codex/responses"
	benchmarkRequestTimeout   = 90 * time.Second
	benchmarkMaxResponseBytes = 8 << 20
	benchmarkInstructions     = "You are a precise problem solver. Follow every output format constraint strictly without extra commentary."

	benchmarkModeRelay   = "relay"
	benchmarkModeNative  = "native"
	benchmarkModeCompare = "compare"

	benchmarkDepthQuick = "quick"
	benchmarkDepthFull  = "full"

	benchmarkRatingFull      = "满血"
	benchmarkRatingSuspected = "疑似降智"
	benchmarkRatingAnomaly   = "明显异常"
)

type BenchmarkOptions struct {
	Mode            string `json:"mode"`            // "relay" | "native" | "compare"
	Depth           string `json:"depth"`           // "quick" | "full"
	Model           string `json:"model"`           // model selected from the synced model list
	ReasoningEffort string `json:"reasoningEffort"` // "" | "low" | "medium" | "high" | "xhigh"
}

type BenchmarkStatusInfo struct {
	RelayReady     bool             `json:"relayReady"`
	RelayBaseURL   string           `json:"relayBaseURL"`
	RelayMessage   string           `json:"relayMessage"`
	Native         nativeAuthStatus `json:"native"`
	Models         []string         `json:"models"` // synced relay models (without yunqiao-auto)
	SelectedModel  string           `json:"selectedModel"`
	Running        bool             `json:"running"`
	QuickQuestions int              `json:"quickQuestions"`
	FullQuestions  int              `json:"fullQuestions"`
}

type BenchmarkQuestionResult struct {
	ID                 string `json:"id"`
	Title              string `json:"title"`
	Category           string `json:"category"`
	Passed             bool   `json:"passed"`
	Score              int    `json:"score"`
	Expected           string `json:"expected"`
	Actual             string `json:"actual"`
	Reason             string `json:"reason"`
	ReturnedModel      string `json:"returnedModel"`
	ModelMismatch      bool   `json:"modelMismatch"`
	ReasoningTokens    int    `json:"reasoningTokens"`
	HasReasoningTokens bool   `json:"hasReasoningTokens"`
	InputTokens        int    `json:"inputTokens"`
	OutputTokens       int    `json:"outputTokens"`
	TTFTMs             int64  `json:"ttftMs"`
	TotalMs            int64  `json:"totalMs"`
	Error              string `json:"error,omitempty"`
}

type BenchmarkChannelResult struct {
	Channel            string                    `json:"channel"` // "relay" | "native"
	Label              string                    `json:"label"`
	RequestedModel     string                    `json:"requestedModel"`
	ReasoningEffort    string                    `json:"reasoningEffort"`
	Rating             string                    `json:"rating"` // 满血 | 疑似降智 | 明显异常
	RatingReason       string                    `json:"ratingReason"`
	Score              int                       `json:"score"`
	PassedCount        int                       `json:"passedCount"`
	TotalCount         int                       `json:"totalCount"`
	ErrorCount         int                       `json:"errorCount"`
	ModelMismatch      bool                      `json:"modelMismatch"`
	ReturnedModels     []string                  `json:"returnedModels"`
	AvgTTFTMs          int64                     `json:"avgTtftMs"`
	AvgTotalMs         int64                     `json:"avgTotalMs"`
	AvgReasoningTokens int                       `json:"avgReasoningTokens"`
	TotalReasoning     int                       `json:"totalReasoningTokens"`
	HasReasoningTokens bool                      `json:"hasReasoningTokens"`
	Questions          []BenchmarkQuestionResult `json:"questions"`
	Error              string                    `json:"error,omitempty"`
}

type BenchmarkResult struct {
	Mode              string                  `json:"mode"`
	Depth             string                  `json:"depth"`
	Model             string                  `json:"model"`
	ReasoningEffort   string                  `json:"reasoningEffort"`
	StartedAt         string                  `json:"startedAt"`
	DurationMs        int64                   `json:"durationMs"`
	Cancelled         bool                    `json:"cancelled"`
	Relay             *BenchmarkChannelResult `json:"relay,omitempty"`
	Native            *BenchmarkChannelResult `json:"native,omitempty"`
	ComparisonSummary string                  `json:"comparisonSummary,omitempty"`
}

type BenchmarkProgress struct {
	Running    bool   `json:"running"`
	Completed  int    `json:"completed"`
	Total      int    `json:"total"`
	Channel    string `json:"channel"`
	QuestionID string `json:"questionId"`
	Message    string `json:"message"`
}

type benchmarkQuestion struct {
	ID       string
	Title    string
	Category string
	Prompt   string
	Expected string
	Quick    bool
	Grade    func(output string) (bool, string)
}

type benchmarkRunner struct {
	client             *http.Client
	relayBaseURL       string
	relayAPIKey        string
	nativeResponsesURL string
	nativeAuth         nativeAuthStatus
	onProgress         func(BenchmarkProgress)
}

type responsesCallMetrics struct {
	Text               string
	ReturnedModel      string
	ReasoningTokens    int
	HasReasoningTokens bool
	InputTokens        int
	OutputTokens       int
	TTFTMs             int64
	TotalMs            int64
}

func benchmarkQuestionBank() []benchmarkQuestion {
	return []benchmarkQuestion{
		{
			ID:       "logic_lily_pad",
			Title:    "指数翻倍反直觉题",
			Category: "反直觉逻辑与严格指令遵循",
			Quick:    true,
			Expected: "38",
			Prompt:   "一个水池里有一片睡莲，睡莲的面积每天翻倍。如果第 40 天正好铺满整个水池，那么铺满水池四分之一是第几天？严格要求：只输出一个纯阿拉伯数字，不要带「第」「天」字、标点、空格或任何解释。",
			Grade:    gradeExactTrimmed("38"),
		},
		{
			ID:       "code_python_closure",
			Title:    "Python 闭包延迟绑定",
			Category: "短代码排错与精确输出",
			Quick:    true,
			Expected: "12,12,12",
			Prompt:   "下面这段 Python 代码实际运行时会打印什么？\n```python\nfuncs = [lambda x: x + i for i in range(3)]\nprint(\",\".join(str(f(10)) for f in funcs))\n```\n严格要求：只输出最终打印的那一行字符，不要代码块、不要引号、不要任何解释。",
			Grade:    gradeExactTrimmed("12,12,12"),
		},
		{
			ID:       "multihop_three_boxes",
			Title:    "三箱球数多步状态追踪",
			Category: "多跳推理",
			Quick:    true,
			Expected: "10,25,25",
			Prompt:   "有 A、B、C 三个箱子，初始分别有 10、20、30 个球。依次执行以下 3 步操作：\n1）从 C 中取出当前 C 球数的 1/3 放入 A；\n2）从 A 中取出当前 A 球数的 1/2 放入 B；\n3）从 B 中取出 5 个球放入 C。\n请问全部操作结束后，A、B、C 三个箱子各有多少个球？严格要求：按 A,B,C 顺序只输出三个用英文逗号分隔的整数（例如：1,2,3），不要空格或任何其他文字。",
			Grade:    gradeExactTrimmed("10,25,25"),
		},
		{
			ID:       "logic_strict_json",
			Title:    "严格单行 JSON 与条件求和",
			Category: "反直觉逻辑与严格指令遵循",
			Quick:    false,
			Expected: `{"sum":867,"parity":"odd"}`,
			Prompt:   "请严格按以下 4 条规则输出一个单行 JSON 对象，不要使用 Markdown 代码块，不要输出任何额外文字：\n1）只包含两个键：\"sum\" 和 \"parity\"；\n2）计算 1 到 100（含）中所有能被 3 整除但不能被 6 整除的整数之和，填入 \"sum\"（整数类型）；\n3）如果 \"sum\" 是奇数，\"parity\" 为 \"odd\"，否则为 \"even\"；\n4）键顺序不限，必须是合法 JSON。",
			Grade:    gradeStrictSumParityJSON(867, "odd"),
		},
		{
			ID:       "code_list_mutation",
			Title:    "遍历时修改列表陷阱",
			Category: "短代码排错与精确输出",
			Quick:    false,
			Expected: "[4, 7]",
			Prompt:   "下面这段 Python 代码实际运行时会打印什么？\n```python\nnums = [2, 4, 6, 7]\nfor n in nums:\n    if n % 2 == 0:\n        nums.remove(n)\nprint(nums)\n```\n严格要求：只输出最终打印结果（例如：[1, 2]），不要代码块或任何解释。",
			Grade:    gradeExactAny([]string{"[4, 7]", "[4,7]"}),
		},
		{
			ID:       "multihop_rank_order",
			Title:    "五人名次约束推理",
			Category: "多跳推理",
			Quick:    false,
			Expected: "DAEBC",
			Prompt:   "五个人（A、B、C、D、E）参加比赛，名次各不相同（第 1 到第 5 名，数字越小名次越高）。已知：\n1）A 比 B 名次高，且 A 不是第 1 名；\n2）C 紧跟在 B 后面（C 的名次 = B 的名次 + 1）；\n3）D 比 A 名次高；\n4）E 不是第 1 名，也不是第 5 名，且 E 比 C 名次高、比 A 名次低。\n请问第 1 名到第 5 名依次是谁？严格要求：只输出 5 个大写英文字母（例如：ABCDE），不要空格、标点或解释。",
			Grade:    gradeExactTrimmed("DAEBC"),
		},
		{
			ID:       "code_recursion_trace",
			Title:    "递归函数精确求值",
			Category: "短代码排错与精确输出",
			Quick:    false,
			Expected: "21",
			Prompt:   "请计算下面这段 Python 函数的打印结果：\n```python\ndef f(n):\n    if n <= 1:\n        return n\n    return f(n - 1) + 2 * f(n - 2)\nprint(f(6))\n```\n严格要求：只输出一个整数，不要任何其他字符或解释。",
			Grade:    gradeExactTrimmed("21"),
		},
	}
}

func selectBenchmarkQuestions(depth string) []benchmarkQuestion {
	all := benchmarkQuestionBank()
	if strings.EqualFold(strings.TrimSpace(depth), benchmarkDepthFull) {
		return all
	}
	quick := make([]benchmarkQuestion, 0, 3)
	for _, q := range all {
		if q.Quick {
			quick = append(quick, q)
		}
	}
	return quick
}

func gradeExactTrimmed(expected string) func(string) (bool, string) {
	return func(output string) (bool, string) {
		trimmed := strings.TrimSpace(output)
		if trimmed == expected {
			return true, "完全匹配预期输出"
		}
		if trimmed == "" {
			return false, "模型返回为空"
		}
		if strings.Contains(trimmed, expected) {
			return false, fmt.Sprintf("包含答案 %q 但未严格遵守输出格式约束", expected)
		}
		return false, fmt.Sprintf("期望 %q，实际输出 %q", expected, truncateSnippet(trimmed, 80))
	}
}

func gradeExactAny(accepted []string) func(string) (bool, string) {
	return func(output string) (bool, string) {
		trimmed := strings.TrimSpace(output)
		for _, want := range accepted {
			if trimmed == want {
				return true, "完全匹配预期输出"
			}
		}
		if trimmed == "" {
			return false, "模型返回为空"
		}
		return false, fmt.Sprintf("期望 %q，实际输出 %q", accepted[0], truncateSnippet(trimmed, 80))
	}
}

func gradeStrictSumParityJSON(expectedSum int, expectedParity string) func(string) (bool, string) {
	return func(output string) (bool, string) {
		trimmed := strings.TrimSpace(output)
		if trimmed == "" {
			return false, "模型返回为空"
		}
		if strings.Contains(trimmed, "\n") || strings.Contains(trimmed, "```") {
			return false, "未遵守单行纯 JSON 要求（包含换行或代码块标记）"
		}
		var obj map[string]any
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&obj); err != nil {
			return false, "输出不是合法 JSON"
		}
		if dec.More() {
			return false, "JSON 后包含多余内容"
		}
		if len(obj) != 2 {
			return false, fmt.Sprintf("键数量应为 2，实际为 %d", len(obj))
		}
		sumNum, okSum := obj["sum"].(json.Number)
		parity, okParity := obj["parity"].(string)
		if !okSum || !okParity {
			return false, "缺少 sum(整数) 或 parity(字符串) 键"
		}
		sumVal, err := strconv.Atoi(sumNum.String())
		if err != nil {
			return false, "sum 不是有效整数"
		}
		if sumVal != expectedSum || parity != expectedParity {
			return false, fmt.Sprintf("计算结果不符：期望 sum=%d parity=%s，实际 sum=%d parity=%s", expectedSum, expectedParity, sumVal, parity)
		}
		return true, "JSON 结构与数值计算全部正确"
	}
}

// syncedBenchmarkModels returns the relay models the launcher has already
// fetched/synced (the same list written into the Codex model catalog), without
// the virtual smart-routing model yunqiao-auto, which the benchmark rejects
// because it is not a concrete model. No built-in fallback models are added, so
// the intelligence test only offers models the user's group actually returned.
func syncedBenchmarkModels(synced []string) []string {
	seen := make(map[string]bool, len(synced))
	result := make([]string, 0, len(synced))
	for _, item := range synced {
		name := strings.TrimSpace(item)
		if name == "" || name == smartRouterModel || seen[name] {
			continue
		}
		seen[name] = true
		result = append(result, name)
	}
	return result
}

func normalizeBenchmarkOptions(opts BenchmarkOptions) (BenchmarkOptions, error) {
	opts.Mode = strings.ToLower(strings.TrimSpace(opts.Mode))
	switch opts.Mode {
	case benchmarkModeRelay, benchmarkModeNative, benchmarkModeCompare:
	default:
		return opts, errors.New("请选择测试通道（中转 / 原生 / 同屏对比）")
	}

	opts.Depth = strings.ToLower(strings.TrimSpace(opts.Depth))
	if opts.Depth != benchmarkDepthFull {
		opts.Depth = benchmarkDepthQuick
	}

	opts.Model = strings.TrimSpace(opts.Model)
	if opts.Model == "" {
		return opts, errors.New("请先选择要测试的模型")
	}
	if opts.Model == smartRouterModel {
		return opts, errors.New("请选择具体模型名称（不能对智能路由虚拟模型执行智力测试）")
	}

	opts.ReasoningEffort = strings.ToLower(strings.TrimSpace(opts.ReasoningEffort))
	switch opts.ReasoningEffort {
	case "", "low", "medium", "high", "xhigh":
	default:
		return opts, fmt.Errorf("不支持的推理强度：%s", opts.ReasoningEffort)
	}
	return opts, nil
}

func (runner *benchmarkRunner) run(ctx context.Context, opts BenchmarkOptions) (BenchmarkResult, error) {
	opts, err := normalizeBenchmarkOptions(opts)
	if err != nil {
		return BenchmarkResult{}, err
	}
	questions := selectBenchmarkQuestions(opts.Depth)
	started := time.Now()
	result := BenchmarkResult{
		Mode:            opts.Mode,
		Depth:           opts.Depth,
		Model:           opts.Model,
		ReasoningEffort: opts.ReasoningEffort,
		StartedAt:       started.Format(time.RFC3339),
	}

	channels := make([]string, 0, 2)
	if opts.Mode == benchmarkModeRelay || opts.Mode == benchmarkModeCompare {
		channels = append(channels, benchmarkModeRelay)
	}
	if opts.Mode == benchmarkModeNative || opts.Mode == benchmarkModeCompare {
		channels = append(channels, benchmarkModeNative)
	}

	totalSteps := len(questions) * len(channels)
	var progressMu sync.Mutex
	completed := 0
	emit := func(ch, qid, msg string) {
		if runner.onProgress == nil {
			return
		}
		progressMu.Lock()
		c := completed
		progressMu.Unlock()
		runner.onProgress(BenchmarkProgress{
			Running:    true,
			Completed:  c,
			Total:      totalSteps,
			Channel:    ch,
			QuestionID: qid,
			Message:    msg,
		})
	}
	advance := func(ch, qid, msg string) {
		if runner.onProgress == nil {
			return
		}
		progressMu.Lock()
		completed++
		c := completed
		progressMu.Unlock()
		runner.onProgress(BenchmarkProgress{
			Running:    true,
			Completed:  c,
			Total:      totalSteps,
			Channel:    ch,
			QuestionID: qid,
			Message:    msg,
		})
	}

	emit("", "", fmt.Sprintf("开始测试 %s（%d 题）…", opts.Model, len(questions)))

	var wg sync.WaitGroup
	var relayRes, nativeRes *BenchmarkChannelResult
	for _, ch := range channels {
		ch := ch
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := runner.runChannel(ctx, ch, opts, questions, advance)
			if ch == benchmarkModeRelay {
				relayRes = &res
			} else {
				nativeRes = &res
			}
		}()
	}
	wg.Wait()

	result.Relay = relayRes
	result.Native = nativeRes
	result.DurationMs = time.Since(started).Milliseconds()
	result.Cancelled = ctx.Err() != nil
	if result.Relay != nil && result.Native != nil {
		result.ComparisonSummary = summarizeComparison(result.Native, result.Relay)
	}
	if runner.onProgress == nil {
		return result, nil
	}
	msg := "测试完成"
	if result.Cancelled {
		msg = "测试已取消"
	}
	runner.onProgress(BenchmarkProgress{
		Running:   false,
		Completed: completed,
		Total:     totalSteps,
		Message:   msg,
	})
	return result, nil
}

func (runner *benchmarkRunner) runChannel(
	ctx context.Context,
	channel string,
	opts BenchmarkOptions,
	questions []benchmarkQuestion,
	advance func(channel, qid, msg string),
) BenchmarkChannelResult {
	label := "中转通道"
	if channel == benchmarkModeNative {
		label = "原生登录通道"
	}
	out := BenchmarkChannelResult{
		Channel:         channel,
		Label:           label,
		RequestedModel:  opts.Model,
		ReasoningEffort: opts.ReasoningEffort,
		TotalCount:      len(questions),
		Questions:       make([]BenchmarkQuestionResult, 0, len(questions)),
	}

	if channel == benchmarkModeRelay {
		if strings.TrimSpace(runner.relayAPIKey) == "" {
			out.Error = "尚未配置中转 API Key，请先在主界面保存 API Key。"
			out.ErrorCount = len(questions)
			out.Rating = benchmarkRatingAnomaly
			out.RatingReason = out.Error
			for _, q := range questions {
				advance(channel, q.ID, label+"未配置 API Key")
			}
			return out
		}
		if _, err := normalizeBaseURL(runner.relayBaseURL); err != nil {
			out.Error = "中转 API 地址无效：" + err.Error()
			out.ErrorCount = len(questions)
			out.Rating = benchmarkRatingAnomaly
			out.RatingReason = out.Error
			for _, q := range questions {
				advance(channel, q.ID, label+"地址无效")
			}
			return out
		}
	} else if !runner.nativeAuth.Ready {
		out.Error = runner.nativeAuth.Message
		if out.Error == "" {
			out.Error = "未检测到有效的原生 ChatGPT 登录令牌。"
		}
		out.ErrorCount = len(questions)
		out.Rating = benchmarkRatingAnomaly
		out.RatingReason = out.Error
		for _, q := range questions {
			advance(channel, q.ID, label+"未就绪")
		}
		return out
	}

	for idx, q := range questions {
		if ctx.Err() != nil {
			out.Questions = append(out.Questions, BenchmarkQuestionResult{
				ID:       q.ID,
				Title:    q.Title,
				Category: q.Category,
				Expected: q.Expected,
				Error:    "测试已取消",
				Reason:   "测试已取消",
			})
			out.ErrorCount++
			continue
		}

		qRes := BenchmarkQuestionResult{
			ID:       q.ID,
			Title:    q.Title,
			Category: q.Category,
			Expected: q.Expected,
		}
		metrics, callErr := runner.invokeQuestion(ctx, channel, opts.Model, opts.ReasoningEffort, q.Prompt)
		qRes.TTFTMs = metrics.TTFTMs
		qRes.TotalMs = metrics.TotalMs
		qRes.ReturnedModel = metrics.ReturnedModel
		qRes.ReasoningTokens = metrics.ReasoningTokens
		qRes.HasReasoningTokens = metrics.HasReasoningTokens
		qRes.InputTokens = metrics.InputTokens
		qRes.OutputTokens = metrics.OutputTokens

		if callErr != nil {
			qRes.Error = callErr.Error()
			qRes.Reason = callErr.Error()
			out.ErrorCount++
		} else {
			qRes.Actual = strings.TrimSpace(metrics.Text)
			passed, reason := q.Grade(metrics.Text)
			qRes.Passed = passed
			if passed {
				qRes.Score = 100
				out.PassedCount++
			}
			qRes.Reason = reason
			if metrics.ReturnedModel != "" && isModelMismatch(opts.Model, metrics.ReturnedModel) {
				qRes.ModelMismatch = true
				out.ModelMismatch = true
			}
		}
		out.Questions = append(out.Questions, qRes)
		advance(channel, q.ID, fmt.Sprintf("%s完成第 %d/%d 题（%s）", label, idx+1, len(questions), q.Title))
	}

	finalizeChannelResult(&out)
	return out
}

func (runner *benchmarkRunner) invokeQuestion(ctx context.Context, channel, model, effort, prompt string) (responsesCallMetrics, error) {
	reqCtx, cancel := context.WithTimeout(ctx, benchmarkRequestTimeout)
	defer cancel()

	payload := map[string]any{
		"model":        model,
		"instructions": benchmarkInstructions,
		"input": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{"type": "input_text", "text": prompt},
				},
			},
		},
		"stream": true,
		"store":  false,
	}
	if effort != "" {
		payload["reasoning"] = map[string]any{"effort": effort}
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return responsesCallMetrics{}, err
	}

	var endpoint string
	if channel == benchmarkModeNative {
		endpoint = strings.TrimSpace(runner.nativeResponsesURL)
		if endpoint == "" {
			endpoint = defaultNativeResponsesURL
		}
	} else {
		base, err := normalizeBaseURL(runner.relayBaseURL)
		if err != nil {
			return responsesCallMetrics{}, err
		}
		endpoint = strings.TrimRight(base, "/") + "/responses"
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return responsesCallMetrics{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.Header.Set("User-Agent", "YunqiaoCodexBridge/"+appVersion)

	secrets := make([]string, 0, 2)
	if channel == benchmarkModeNative {
		secrets = append(secrets, runner.nativeAuth.accessToken)
		req.Header.Set("Authorization", "Bearer "+runner.nativeAuth.accessToken)
		req.Header.Set("chatgpt-account-id", runner.nativeAuth.AccountID)
	} else {
		secrets = append(secrets, runner.relayAPIKey)
		setRelayAuthorization(req, runner.relayAPIKey)
	}

	client := runner.client
	if client == nil {
		client = &http.Client{}
	}

	started := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return responsesCallMetrics{TotalMs: time.Since(started).Milliseconds()}, errors.New("测试已取消")
		}
		return responsesCallMetrics{TotalMs: time.Since(started).Milliseconds()}, errors.New(redactDiagnostics("请求失败："+err.Error(), secrets...))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized && channel == benchmarkModeNative {
		return responsesCallMetrics{TotalMs: time.Since(started).Milliseconds()},
			errors.New("原生登录令牌已过期或失效（HTTP 401）。请先通过「官方账号」启动一次 Codex 完成登录或刷新令牌，本工具不会自动刷新令牌。")
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		msg := redactDiagnostics(strings.TrimSpace(string(errBody)), secrets...)
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		return responsesCallMetrics{TotalMs: time.Since(started).Milliseconds()},
			fmt.Errorf("接口返回 HTTP %d：%s", resp.StatusCode, msg)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "text/event-stream") {
		metrics, parseErr := parseResponsesSSE(resp.Body, started)
		if parseErr != nil {
			return metrics, errors.New(redactDiagnostics(parseErr.Error(), secrets...))
		}
		return metrics, nil
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, benchmarkMaxResponseBytes))
	totalMs := time.Since(started).Milliseconds()
	if err != nil {
		return responsesCallMetrics{TotalMs: totalMs}, errors.New(redactDiagnostics("读取响应失败："+err.Error(), secrets...))
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte("data:")) {
		metrics, parseErr := parseResponsesSSE(bytes.NewReader(raw), started)
		if parseErr != nil {
			return metrics, errors.New(redactDiagnostics(parseErr.Error(), secrets...))
		}
		return metrics, nil
	}

	metrics, parseErr := parseResponsesJSON(trimmed, totalMs)
	if parseErr != nil {
		return metrics, errors.New(redactDiagnostics(parseErr.Error(), secrets...))
	}
	return metrics, nil
}

func parseResponsesSSE(r io.Reader, started time.Time) (responsesCallMetrics, error) {
	var metrics responsesCallMetrics
	var textBuf strings.Builder
	var lastEventError string

	scanner := bufio.NewScanner(io.LimitReader(r, benchmarkMaxResponseBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var evt map[string]any
		if err := json.Unmarshal([]byte(data), &evt); err != nil {
			continue
		}

		evtType, _ := evt["type"].(string)
		if m := extractModelFromMap(evt); m != "" {
			metrics.ReturnedModel = m
		}
		if respObj, ok := evt["response"].(map[string]any); ok {
			if m := extractModelFromMap(respObj); m != "" {
				metrics.ReturnedModel = m
			}
			extractUsageIntoMetrics(respObj["usage"], &metrics)
			if status, _ := respObj["status"].(string); status == "failed" {
				if errObj, ok := respObj["error"].(map[string]any); ok {
					if msg, _ := errObj["message"].(string); msg != "" {
						lastEventError = msg
					}
				}
			}
			if textBuf.Len() == 0 {
				if extracted := extractOutputTextFromResponse(respObj); extracted != "" {
					textBuf.WriteString(extracted)
					if metrics.TTFTMs == 0 {
						metrics.TTFTMs = time.Since(started).Milliseconds()
					}
				}
			}
		}
		extractUsageIntoMetrics(evt["usage"], &metrics)

		switch evtType {
		case "response.output_text.delta":
			if delta, _ := evt["delta"].(string); delta != "" {
				if metrics.TTFTMs == 0 {
					metrics.TTFTMs = time.Since(started).Milliseconds()
				}
				textBuf.WriteString(delta)
			}
		case "response.output_text.done":
			if textBuf.Len() == 0 {
				if text, _ := evt["text"].(string); text != "" {
					if metrics.TTFTMs == 0 {
						metrics.TTFTMs = time.Since(started).Milliseconds()
					}
					textBuf.WriteString(text)
				}
			}
		case "error", "response.failed":
			if errObj, ok := evt["error"].(map[string]any); ok {
				if msg, _ := errObj["message"].(string); msg != "" {
					lastEventError = msg
				}
			} else if msg, _ := evt["message"].(string); msg != "" {
				lastEventError = msg
			}
		}
	}

	metrics.TotalMs = time.Since(started).Milliseconds()
	if err := scanner.Err(); err != nil {
		return metrics, fmt.Errorf("读取流式响应失败：%w", err)
	}
	metrics.Text = textBuf.String()
	if metrics.TTFTMs == 0 && metrics.Text != "" {
		metrics.TTFTMs = metrics.TotalMs
	}
	if lastEventError != "" && strings.TrimSpace(metrics.Text) == "" {
		return metrics, errors.New("上游返回错误：" + lastEventError)
	}
	return metrics, nil
}

func parseResponsesJSON(raw []byte, totalMs int64) (responsesCallMetrics, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return responsesCallMetrics{TotalMs: totalMs}, fmt.Errorf("响应不是有效 JSON：%w", err)
	}
	metrics := responsesCallMetrics{
		TTFTMs:        totalMs,
		TotalMs:       totalMs,
		ReturnedModel: extractModelFromMap(root),
	}
	extractUsageIntoMetrics(root["usage"], &metrics)
	if respObj, ok := root["response"].(map[string]any); ok {
		if metrics.ReturnedModel == "" {
			metrics.ReturnedModel = extractModelFromMap(respObj)
		}
		extractUsageIntoMetrics(respObj["usage"], &metrics)
		metrics.Text = extractOutputTextFromResponse(respObj)
	}
	if metrics.Text == "" {
		metrics.Text = extractOutputTextFromResponse(root)
	}
	return metrics, nil
}

func extractModelFromMap(m map[string]any) string {
	if s, ok := m["model"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return ""
}

func extractUsageIntoMetrics(raw any, metrics *responsesCallMetrics) {
	usage, ok := raw.(map[string]any)
	if !ok || usage == nil {
		return
	}
	if v, ok := intFromAny(usage["input_tokens"]); ok {
		metrics.InputTokens = v
	}
	if v, ok := intFromAny(usage["output_tokens"]); ok {
		metrics.OutputTokens = v
	}
	// Shape 1: usage.output_tokens_details.reasoning_tokens
	if details, ok := usage["output_tokens_details"].(map[string]any); ok && details != nil {
		if v, ok := intFromAny(details["reasoning_tokens"]); ok {
			metrics.ReasoningTokens = v
			metrics.HasReasoningTokens = true
		}
	}
	// Shape 2: usage.reasoning_tokens
	if !metrics.HasReasoningTokens {
		if v, ok := intFromAny(usage["reasoning_tokens"]); ok {
			metrics.ReasoningTokens = v
			metrics.HasReasoningTokens = true
		}
	}
}

func extractOutputTextFromResponse(obj map[string]any) string {
	if text, ok := obj["output_text"].(string); ok && strings.TrimSpace(text) != "" {
		return text
	}
	var parts []string
	if output, ok := obj["output"].([]any); ok {
		for _, item := range output {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			content, ok := entry["content"].([]any)
			if !ok {
				continue
			}
			for _, c := range content {
				block, ok := c.(map[string]any)
				if !ok {
					continue
				}
				if text, ok := block["text"].(string); ok && text != "" {
					parts = append(parts, text)
				}
			}
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "")
	}
	if choices, ok := obj["choices"].([]any); ok && len(choices) > 0 {
		if first, ok := choices[0].(map[string]any); ok {
			if msg, ok := first["message"].(map[string]any); ok {
				if content, ok := msg["content"].(string); ok {
					return content
				}
			}
		}
	}
	return ""
}

func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
	}
	return 0, false
}

// isModelMismatch treats exact matches and dated snapshot suffixes (e.g. "gpt-6.3-astra-2026-12-11")
// as matching, while flagging materially different model names.
func isModelMismatch(requested, returned string) bool {
	req := strings.ToLower(strings.TrimSpace(requested))
	ret := strings.ToLower(strings.TrimSpace(returned))
	if req == "" || ret == "" {
		return false
	}
	if req == ret {
		return false
	}
	if strings.HasPrefix(ret, req+"-") || strings.HasPrefix(ret, req+":") {
		return false
	}
	return true
}

func finalizeChannelResult(res *BenchmarkChannelResult) {
	if res.TotalCount == 0 {
		res.Rating = benchmarkRatingAnomaly
		res.RatingReason = "无有效测试题目"
		return
	}
	res.Score = int(math.Round(float64(res.PassedCount) * 100.0 / float64(res.TotalCount)))

	seenModels := make(map[string]bool)
	var sumTTFT, sumTotal int64
	var ttftCount, totalCount int64
	var sumReasoning, reasoningCount int

	for _, q := range res.Questions {
		if q.ReturnedModel != "" && !seenModels[q.ReturnedModel] {
			seenModels[q.ReturnedModel] = true
			res.ReturnedModels = append(res.ReturnedModels, q.ReturnedModel)
		}
		if q.Error == "" {
			if q.TTFTMs > 0 {
				sumTTFT += q.TTFTMs
				ttftCount++
			}
			if q.TotalMs > 0 {
				sumTotal += q.TotalMs
				totalCount++
			}
			if q.HasReasoningTokens {
				res.HasReasoningTokens = true
				sumReasoning += q.ReasoningTokens
				reasoningCount++
			}
		}
	}
	if ttftCount > 0 {
		res.AvgTTFTMs = sumTTFT / ttftCount
	}
	if totalCount > 0 {
		res.AvgTotalMs = sumTotal / totalCount
	}
	res.TotalReasoning = sumReasoning
	if reasoningCount > 0 {
		res.AvgReasoningTokens = sumReasoning / reasoningCount
	}

	highEffortRequested := res.ReasoningEffort == "high" || res.ReasoningEffort == "xhigh"
	zeroReasoningOnHigh := highEffortRequested && res.HasReasoningTokens && res.TotalReasoning == 0

	switch {
	case res.ErrorCount == res.TotalCount:
		res.Rating = benchmarkRatingAnomaly
		res.RatingReason = "全部题目请求失败，请检查网络、令牌或模型可用性"
	case res.ModelMismatch:
		res.Rating = benchmarkRatingAnomaly
		res.RatingReason = fmt.Sprintf("返回模型（%s）与请求模型（%s）不匹配，疑似被替换模型", strings.Join(res.ReturnedModels, ", "), res.RequestedModel)
	case res.Score < 50:
		res.Rating = benchmarkRatingAnomaly
		res.RatingReason = fmt.Sprintf("正确率仅 %d%%（%d/%d），明显低于正常水平", res.Score, res.PassedCount, res.TotalCount)
	case zeroReasoningOnHigh:
		res.Rating = benchmarkRatingSuspected
		res.RatingReason = fmt.Sprintf("已请求 %s 推理强度，但返回 reasoning_tokens 为 0，疑似被降思考深度", res.ReasoningEffort)
	case res.Score >= 85 && res.ErrorCount == 0:
		res.Rating = benchmarkRatingFull
		res.RatingReason = fmt.Sprintf("正确率 %d%%（%d/%d），模型字段一致，表现正常", res.Score, res.PassedCount, res.TotalCount)
	default:
		res.Rating = benchmarkRatingSuspected
		res.RatingReason = fmt.Sprintf("正确率 %d%%（%d/%d，失败 %d 题），建议切换通道或对比完整模式复测", res.Score, res.PassedCount, res.TotalCount, res.ErrorCount)
	}
}

func summarizeComparison(nativeRes, relayRes *BenchmarkChannelResult) string {
	parts := []string{
		fmt.Sprintf("原生 %d 分（%s）vs 中转 %d 分（%s）", nativeRes.Score, nativeRes.Rating, relayRes.Score, relayRes.Rating),
	}
	if nativeRes.ModelMismatch || relayRes.ModelMismatch {
		parts = append(parts, "存在返回模型不一致")
	}
	if nativeRes.HasReasoningTokens && relayRes.HasReasoningTokens {
		parts = append(parts, fmt.Sprintf("平均思考 token：原生 %d vs 中转 %d", nativeRes.AvgReasoningTokens, relayRes.AvgReasoningTokens))
	}
	if nativeRes.AvgTotalMs > 0 && relayRes.AvgTotalMs > 0 {
		parts = append(parts, fmt.Sprintf("平均总耗时：原生 %dms vs 中转 %dms", nativeRes.AvgTotalMs, relayRes.AvgTotalMs))
	}
	return strings.Join(parts, "；")
}

func truncateSnippet(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "…"
}
