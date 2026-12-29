package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCompareVersionsSemver(t *testing.T) {
	cases := []struct {
		left, right string
		want        int
	}{
		{"1.7.10", "1.7.9", 1},
		{"1.7.9", "1.7.10", -1},
		{"v1.7.3", "1.7.3", 0},
		{"V1.7.3", "v1.7.3", 0},
		{" 1.7.3 ", "1.7.3", 0},
		{"1.8", "1.7.99", 1},
		{"2.0.0", "1.99.99", 1},
		{"1.7.2", "1.7.3", -1},
		{"1.7.3", "1.7.3.0", 0},
	}
	for _, tc := range cases {
		if got := compareVersions(tc.left, tc.right); got != tc.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tc.left, tc.right, got, tc.want)
		}
	}
}

func TestParseBridgeUpdateManifestForcedFields(t *testing.T) {
	// Backward compatible: old 4-field manifest still parses cleanly.
	oldJSON := []byte(`{"version":"1.7.2","download_url":"https://index.velyn65.com/download/app.exe","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","notes":"legacy"}`)
	oldManifest, err := parseBridgeUpdateManifest(oldJSON)
	if err != nil {
		t.Fatalf("legacy manifest failed: %v", err)
	}
	if oldManifest.Force || oldManifest.MinVersion != "" || oldManifest.ForceMessage != "" {
		t.Fatalf("unexpected forced fields on legacy manifest: %+v", oldManifest)
	}

	// New optional fields parsed and normalized.
	newJSON := []byte(`{"version":"v1.7.4","download_url":"https://index.velyn65.com/download/app.exe","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","notes":"n","min_version":"v1.7.3","force":true,"force_message":" 包含重要安全修复 "}`)
	newManifest, err := parseBridgeUpdateManifest(newJSON)
	if err != nil {
		t.Fatalf("new manifest failed: %v", err)
	}
	if newManifest.Version != "1.7.4" || newManifest.MinVersion != "1.7.3" || !newManifest.Force || newManifest.ForceMessage != "包含重要安全修复" {
		t.Fatalf("unexpected parsed manifest: %+v", newManifest)
	}
}

func TestEvaluateUpdateDecision(t *testing.T) {
	base := bridgeUpdateManifest{
		DownloadURL:  "https://index.velyn65.com/download/YunqiaoCodexBridge-v1.7.4.exe",
		SHA256:       strings.Repeat("a", 64),
		Notes:        "更新说明",
		ForceMessage: "请升级以继续使用",
	}

	cases := []struct {
		name       string
		current    string
		version    string
		minVersion string
		force      bool
		wantKind   updateDecisionKind
		wantAvail  bool
		wantForced bool
	}{
		{"up_to_date_no_force", "1.7.3", "1.7.3", "", false, updateNone, false, false},
		{"up_to_date_with_force", "1.7.3", "1.7.3", "", true, updateNone, false, false},
		{"newer_optional", "1.7.3", "1.7.4", "", false, updateOptional, true, false},
		{"newer_forced_by_flag", "1.7.3", "1.7.4", "", true, updateForced, true, true},
		{"below_min_version_forces_even_when_flag_false", "1.7.2", "1.7.4", "1.7.3", false, updateForced, true, true},
		{"at_min_version_optional_when_flag_false", "1.7.3", "1.7.4", "1.7.3", false, updateOptional, true, false},
		{"at_min_version_forced_when_flag_true", "1.7.3", "1.7.4", "1.7.3", true, updateForced, true, true},
		{"above_latest_not_forced", "1.7.10", "1.7.9", "1.7.5", true, updateNone, false, false},
		{"semver_1_7_9_to_1_7_10_forced", "1.7.9", "1.7.10", "", true, updateForced, true, true},
		{"below_min_with_leading_v", "v1.7.2", "v1.7.3", "v1.7.3", false, updateForced, true, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := base
			m.Version = tc.version
			m.MinVersion = tc.minVersion
			m.Force = tc.force
			got := evaluateUpdateDecision(tc.current, m)
			if got.Kind != tc.wantKind || got.Available != tc.wantAvail || got.Forced != tc.wantForced {
				t.Fatalf("got (kind=%s avail=%v forced=%v), want (kind=%s avail=%v forced=%v)",
					got.Kind, got.Available, got.Forced, tc.wantKind, tc.wantAvail, tc.wantForced)
			}
		})
	}
}

func TestUpdateCoordinatorFailOpenOnNetworkError(t *testing.T) {
	var logged []string
	coord := newUpdateCoordinator(
		"1.7.3",
		func() (bridgeUpdateManifest, error) {
			return bridgeUpdateManifest{}, errors.New("dial tcp: network unreachable")
		},
		func(updateViewState) {
			t.Error("onState should not be called on network error")
		},
		func(event, detail string) {
			logged = append(logged, event+":"+detail)
		},
	)

	st, err := coord.CheckOnce()
	if err == nil {
		t.Fatal("expected network error")
	}
	if st.Forced || st.Available {
		t.Fatalf("expected fail-open state, got %+v", st)
	}
	if err := coord.CheckLaunchAllowed(); err != nil {
		t.Fatalf("network error must not block launch: %v", err)
	}
	if len(logged) == 0 || !strings.Contains(logged[0], "update.auto_check_failed") {
		t.Fatalf("expected failure to be logged, got %v", logged)
	}
}

func TestUpdateCoordinatorBlocksLaunchWhileForced(t *testing.T) {
	forcedManifest := bridgeUpdateManifest{
		Version:      "1.7.4",
		MinVersion:   "1.7.4",
		Force:        true,
		ForceMessage: "必须升级",
		DownloadURL:  "https://index.velyn65.com/download/YunqiaoCodexBridge-v1.7.4.exe",
		SHA256:       strings.Repeat("b", 64),
	}
	current := forcedManifest
	var emitted []updateViewState
	coord := newUpdateCoordinator(
		"1.7.3",
		func() (bridgeUpdateManifest, error) { return current, nil },
		func(st updateViewState) { emitted = append(emitted, st) },
		nil,
	)

	if err := coord.CheckLaunchAllowed(); err != nil {
		t.Fatalf("expected launch allowed before check: %v", err)
	}

	st, err := coord.CheckOnce()
	if err != nil {
		t.Fatalf("CheckOnce failed: %v", err)
	}
	if !st.Forced || !st.Available || st.Latest != "1.7.4" {
		t.Fatalf("expected forced state, got %+v", st)
	}
	launchErr := coord.CheckLaunchAllowed()
	if launchErr == nil {
		t.Fatal("expected launch to be blocked while forced update is pending")
	}
	if !strings.Contains(launchErr.Error(), "1.7.3") || !strings.Contains(launchErr.Error(), "1.7.4") {
		t.Fatalf("unexpected launch error message: %v", launchErr)
	}
	if len(emitted) != 1 || !emitted[0].Forced {
		t.Fatalf("expected forced state emitted, got %+v", emitted)
	}

	// If server relaxes force & min_version, subsequent check clears block.
	current.Force = false
	current.MinVersion = "1.7.3"
	st, err = coord.CheckOnce()
	if err != nil {
		t.Fatalf("second CheckOnce failed: %v", err)
	}
	if st.Forced || !st.Available {
		t.Fatalf("expected optional state after server relaxation, got %+v", st)
	}
	if err := coord.CheckLaunchAllowed(); err != nil {
		t.Fatalf("expected launch unblocked after server relaxation: %v", err)
	}
}

func TestUpdateCoordinatorAutoCheckAndResumeDebounce(t *testing.T) {
	var calls atomic.Int32
	done := make(chan struct{}, 4)
	var mu sync.Mutex
	fakeNow := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	coord := newUpdateCoordinator(
		"1.7.3",
		func() (bridgeUpdateManifest, error) {
			calls.Add(1)
			select {
			case done <- struct{}{}:
			default:
			}
			return bridgeUpdateManifest{
				Version:     "1.7.3",
				DownloadURL: "https://index.velyn65.com/download/YunqiaoCodexBridge-v1.7.3.exe",
				SHA256:      strings.Repeat("c", 64),
			}, nil
		},
		nil,
		nil,
	)
	coord.nowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return fakeNow
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	coord.StartAutoCheck(ctx, 10*time.Millisecond, time.Hour)
	defer coord.StopAutoCheck()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("startup auto-check did not run")
	}

	// Immediate resume check should be debounced.
	if coord.TriggerResumeCheck(5 * time.Minute) {
		t.Fatal("expected resume check within debounce window to be skipped")
	}

	// Advance clock past debounce window and trigger again.
	mu.Lock()
	fakeNow = fakeNow.Add(6 * time.Minute)
	mu.Unlock()
	if !coord.TriggerResumeCheck(5 * time.Minute) {
		t.Fatal("expected resume check after debounce window to run")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("resume check did not run")
	}
	if calls.Load() < 2 {
		t.Fatalf("expected at least 2 checks, got %d", calls.Load())
	}
}

func TestVerifyFileSHA256MismatchRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "update.exe")
	payload := []byte("yunqiao-test-binary-payload")
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	sum := sha256.Sum256(payload)
	validHash := hex.EncodeToString(sum[:])

	if err := verifyFileSHA256(path, validHash); err != nil {
		t.Fatalf("expected matching sha256 to pass: %v", err)
	}
	wrongHash := strings.Repeat("0", 64)
	err := verifyFileSHA256(path, wrongHash)
	if err == nil {
		t.Fatal("expected sha256 mismatch to be rejected")
	}
	if !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("unexpected error: %v", err)
	}
}
