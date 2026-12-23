package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBenchmarkQuestionBankAndGrading(t *testing.T) {
	quick := selectBenchmarkQuestions(benchmarkDepthQuick)
	full := selectBenchmarkQuestions(benchmarkDepthFull)
	if len(quick) != 3 {
		t.Fatalf("expected 3 quick questions, got %d", len(quick))
	}
	if len(full) != 7 {
		t.Fatalf("expected 7 full questions, got %d", len(full))
	}

	for _, q := range full {
		if ok, reason := q.Grade(q.Expected); !ok {
			t.Fatalf("question %s failed on its own expected answer %q: %s", q.ID, q.Expected, reason)
		}
		if ok, _ := q.Grade(""); ok {
			t.Fatalf("question %s should fail on empty output", q.ID)
		}
	}

	var jsonQ benchmarkQuestion
	for _, q := range full {
		if q.ID == "logic_strict_json" {
			jsonQ = q
		}
	}
	if ok, _ := jsonQ.Grade(`{"parity": "odd", "sum": 867}`); !ok {
		t.Fatalf("strict JSON grader should accept reversed key order")
	}
	if ok, _ := jsonQ.Grade("```json\n{\"sum\":867,\"parity\":\"odd\"}\n```"); ok {
		t.Fatalf("strict JSON grader should reject markdown fences")
	}
	if ok, _ := jsonQ.Grade(`{"sum":867,"parity":"odd","extra":1}`); ok {
		t.Fatalf("strict JSON grader should reject extra keys")
	}
}

func TestBenchmarkReasoningTokensBothShapesAndSSE(t *testing.T) {
	sseBody := strings.Join([]string{
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"3"}`,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"8"}`,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"model":"gpt-6.3-astra-2026-12-11","usage":{"input_tokens":50,"output_tokens":120,"output_tokens_details":{"reasoning_tokens":95}}}}`,
		"",
	}, "\n")
	m1, err := parseResponsesSSE(strings.NewReader(sseBody), time.Now().Add(-50*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if m1.Text != "38" || m1.ReturnedModel != "gpt-6.3-astra-2026-12-11" || !m1.HasReasoningTokens || m1.ReasoningTokens != 95 {
		t.Fatalf("unexpected SSE metrics: %+v", m1)
	}
	if isModelMismatch("gpt-6.3-astra", m1.ReturnedModel) {
		t.Fatalf("dated snapshot should not be flagged as model mismatch")
	}

	jsonBody := `{"model":"gpt-6.3-astra","output":[{"content":[{"type":"output_text","text":"12,12,12"}]}],"usage":{"input_tokens":40,"output_tokens":80,"reasoning_tokens":64}}`
	m2, err := parseResponsesJSON([]byte(jsonBody), 120)
	if err != nil {
		t.Fatal(err)
	}
	if m2.Text != "12,12,12" || !m2.HasReasoningTokens || m2.ReasoningTokens != 64 {
		t.Fatalf("unexpected JSON metrics: %+v", m2)
	}
}

func TestBenchmarkCompareParallelAndHeaders(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32

	answerForPrompt := func(prompt string) string {
		switch {
		case strings.Contains(prompt, "睡莲"):
			return "38"
		case strings.Contains(prompt, "lambda"):
			return "12,12,12"
		case strings.Contains(prompt, "三个箱子"):
			return "10,25,25"
		default:
			return "wrong"
		}
	}

	handler := func(channel string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)
			time.Sleep(25 * time.Millisecond)

			if channel == benchmarkModeNative {
				if r.Header.Get("Authorization") != "Bearer native-tok-xyz" {
					t.Errorf("missing native bearer header: %q", r.Header.Get("Authorization"))
				}
				if r.Header.Get("chatgpt-account-id") != "acct-native-1" {
					t.Errorf("missing chatgpt-account-id header: %q", r.Header.Get("chatgpt-account-id"))
				}
			} else {
				if r.Header.Get("Authorization") != "Bearer sk-relay-secret-999" {
					t.Errorf("missing relay bearer header: %q", r.Header.Get("Authorization"))
				}
			}

			var reqBody map[string]any
			if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if store, ok := reqBody["store"].(bool); !ok || store {
				t.Errorf("expected store:false, got %v", reqBody["store"])
			}
			if reqBody["reasoning"] == nil {
				t.Errorf("expected reasoning effort to be forwarded")
			}

			prompt := ""
			if input, ok := reqBody["input"].([]any); ok && len(input) > 0 {
				if msg, ok := input[0].(map[string]any); ok {
					if content, ok := msg["content"].([]any); ok && len(content) > 0 {
						if part, ok := content[0].(map[string]any); ok {
							prompt, _ = part["text"].(string)
						}
					}
				}
			}
			ans := answerForPrompt(prompt)

			if channel == benchmarkModeNative {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":%q}\n\n", ans)
				fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"model\":\"gpt-6.3-astra\",\"usage\":{\"input_tokens\":30,\"output_tokens\":50,\"output_tokens_details\":{\"reasoning_tokens\":180}}}}\n\n")
			} else {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"model":"gpt-4o-mini","output_text":%q,"usage":{"input_tokens":30,"output_tokens":20,"reasoning_tokens":0}}`, ans)
			}
		}
	}

	relaySrv := httptest.NewServer(handler(benchmarkModeRelay))
	defer relaySrv.Close()
	nativeSrv := httptest.NewServer(handler(benchmarkModeNative))
	defer nativeSrv.Close()

	runner := &benchmarkRunner{
		client:             &http.Client{Timeout: 10 * time.Second},
		relayBaseURL:       relaySrv.URL,
		relayAPIKey:        "sk-relay-secret-999",
		nativeResponsesURL: nativeSrv.URL,
		nativeAuth: nativeAuthStatus{
			State:       nativeAuthReady,
			Ready:       true,
			AccountID:   "acct-native-1",
			accessToken: "native-tok-xyz",
		},
	}

	res, err := runner.run(context.Background(), BenchmarkOptions{
		Mode:            benchmarkModeCompare,
		Depth:           benchmarkDepthQuick,
		Model:           "gpt-6.3-astra",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("expected parallel execution across relay and native, maxInFlight=%d", maxInFlight.Load())
	}
	if res.Native == nil || res.Relay == nil {
		t.Fatalf("expected both native and relay results")
	}
	if res.Native.Rating != benchmarkRatingFull || res.Native.Score != 100 || res.Native.AvgReasoningTokens != 180 {
		t.Fatalf("unexpected native result: %+v", res.Native)
	}
	if !res.Relay.ModelMismatch || res.Relay.Rating != benchmarkRatingAnomaly {
		t.Fatalf("expected relay model mismatch anomaly, got %+v", res.Relay)
	}
	if !strings.Contains(res.ComparisonSummary, "原生 100 分") {
		t.Fatalf("unexpected comparison summary: %q", res.ComparisonSummary)
	}
}

func TestBenchmarkNative401AndSecretRedaction(t *testing.T) {
	nativeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("invalid token native-secret-abc"))
	}))
	defer nativeSrv.Close()

	runner := &benchmarkRunner{
		client:             &http.Client{Timeout: 5 * time.Second},
		nativeResponsesURL: nativeSrv.URL,
		nativeAuth: nativeAuthStatus{
			State:       nativeAuthReady,
			Ready:       true,
			AccountID:   "acct-1",
			accessToken: "native-secret-abc",
		},
	}

	res, err := runner.run(context.Background(), BenchmarkOptions{
		Mode:  benchmarkModeNative,
		Depth: benchmarkDepthQuick,
		Model: "gpt-6.3-astra",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Native == nil || res.Native.Rating != benchmarkRatingAnomaly {
		t.Fatalf("expected anomaly on 401, got %+v", res.Native)
	}
	for _, q := range res.Native.Questions {
		if !strings.Contains(q.Error, "HTTP 401") || !strings.Contains(q.Error, "不会自动刷新") {
			t.Fatalf("expected clear 401 no-refresh prompt, got %q", q.Error)
		}
		if strings.Contains(q.Error, "native-secret-abc") {
			t.Fatalf("token leaked into error message: %q", q.Error)
		}
	}
}

func TestBenchmarkCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(3 * time.Second):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()

	runner := &benchmarkRunner{
		client:       &http.Client{},
		relayBaseURL: srv.URL,
		relayAPIKey:  "sk-cancel-test",
	}
	res, err := runner.run(ctx, BenchmarkOptions{
		Mode:  benchmarkModeRelay,
		Depth: benchmarkDepthQuick,
		Model: "gpt-6.3-astra",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Cancelled {
		t.Fatalf("expected Cancelled=true")
	}
	if res.DurationMs > 1500 {
		t.Fatalf("cancellation took too long: %dms", res.DurationMs)
	}
}

func TestBenchmarkZeroReasoningOnHighEffortSuspected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reqBody map[string]any
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		prompt := fmt.Sprint(reqBody["input"])
		ans := "38"
		if strings.Contains(prompt, "lambda") {
			ans = "12,12,12"
		} else if strings.Contains(prompt, "三个箱子") {
			ans = "10,25,25"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"model":"gpt-6.3-astra","output_text":%q,"usage":{"input_tokens":20,"output_tokens":10,"output_tokens_details":{"reasoning_tokens":0}}}`, ans)
	}))
	defer srv.Close()

	runner := &benchmarkRunner{
		client:       &http.Client{Timeout: 5 * time.Second},
		relayBaseURL: srv.URL,
		relayAPIKey:  "sk-test-zero",
	}
	res, err := runner.run(context.Background(), BenchmarkOptions{
		Mode:            benchmarkModeRelay,
		Depth:           benchmarkDepthQuick,
		Model:           "gpt-6.3-astra",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Relay.Rating != benchmarkRatingSuspected {
		t.Fatalf("expected 疑似降智 when high effort returns 0 reasoning_tokens, got %s (%s)", res.Relay.Rating, res.Relay.RatingReason)
	}
}

func TestSyncedBenchmarkModelsOnlySyncedModels(t *testing.T) {
	synced := []string{" yunqiao-auto ", "gpt-6.3-astra", "gpt-6.2-sol", "gpt-6.3-astra", "", "  "}
	got := syncedBenchmarkModels(synced)
	want := []string{"gpt-6.3-astra", "gpt-6.2-sol"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("syncedBenchmarkModels = %v, want %v", got, want)
	}
}

func TestSyncedBenchmarkModelsEmptyWhenNothingSynced(t *testing.T) {
	for _, input := range [][]string{nil, {}, {"yunqiao-auto"}} {
		if got := syncedBenchmarkModels(input); len(got) != 0 {
			t.Fatalf("expected no models for %v (no built-in fallback list), got %v", input, got)
		}
	}
}

func TestBenchmarkStatusInfoSelectedModelJSON(t *testing.T) {
	body, err := json.Marshal(BenchmarkStatusInfo{Models: syncedBenchmarkModels([]string{"yunqiao-auto", "gpt-6.3-astra"}), SelectedModel: "yunqiao-auto"})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["selectedModel"] != "yunqiao-auto" {
		t.Fatalf("selectedModel missing from status JSON: %s", body)
	}
	models, _ := decoded["models"].([]any)
	if len(models) != 1 || models[0] != "gpt-6.3-astra" {
		t.Fatalf("unexpected models in status JSON: %s", body)
	}
}

func TestNormalizeBenchmarkOptionsRejectsEmptyModel(t *testing.T) {
	if _, err := normalizeBenchmarkOptions(BenchmarkOptions{Mode: "relay", Model: "  "}); err == nil {
		t.Fatal("expected error for empty model")
	}
	if _, err := normalizeBenchmarkOptions(BenchmarkOptions{Mode: "compare", Model: smartRouterModel}); err == nil {
		t.Fatal("expected error for yunqiao-auto")
	}
}
