package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeAuthInspectReadyAndRedactedJSON(t *testing.T) {
	dir := t.TempDir()
	authJSON := `{
		"auth_mode": "chatgpt",
		"tokens": {
			"access_token": "eyJhbGciOiJSUzI1NiJ9.secret-native-token",
			"account_id": "acct_123456"
		}
	}`
	authPath := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(authPath, []byte(authJSON), 0600); err != nil {
		t.Fatal(err)
	}

	status := inspectNativeAuth(dir)
	if !status.Ready || status.State != nativeAuthReady {
		t.Fatalf("expected ready, got %+v", status)
	}
	if status.AccountID != "acct_123456" || status.accessToken != "eyJhbGciOiJSUzI1NiJ9.secret-native-token" {
		t.Fatalf("unexpected credentials parsed: %+v", status)
	}

	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret-native-token") {
		t.Fatalf("accessToken must never be serialized to JSON: %s", string(encoded))
	}

	after, err := os.ReadFile(authPath)
	if err != nil || string(after) != authJSON {
		t.Fatalf("auth.json was modified")
	}
}

func TestNativeAuthInspectMissing(t *testing.T) {
	dir := t.TempDir()
	status := inspectNativeAuth(dir)
	if status.Ready || status.State != nativeAuthMissing {
		t.Fatalf("expected missing, got %+v", status)
	}
}

func TestNativeAuthInspectKeyring(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("cli_auth_credentials_store = \"keyring\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	status := inspectNativeAuth(dir)
	if status.Ready || status.State != nativeAuthKeyring {
		t.Fatalf("expected keyring, got %+v", status)
	}
	if !strings.Contains(status.Message, "keyring") {
		t.Fatalf("expected keyring explanation, got %q", status.Message)
	}

	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	status2 := inspectNativeAuth(dir)
	if status2.Ready || status2.State != nativeAuthKeyring {
		t.Fatalf("expected keyring with empty auth.json, got %+v", status2)
	}
}

func TestNativeAuthInspectAPIKeyOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"OPENAI_API_KEY":"sk-test-123"}`), 0600); err != nil {
		t.Fatal(err)
	}
	status := inspectNativeAuth(dir)
	if status.Ready || status.State != nativeAuthAPIKeyOnly {
		t.Fatalf("expected api_key_only, got %+v", status)
	}
}

func TestNativeAuthInspectInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte("{bad"), 0600); err != nil {
		t.Fatal(err)
	}
	status := inspectNativeAuth(dir)
	if status.Ready || status.State != nativeAuthInvalid {
		t.Fatalf("expected invalid, got %+v", status)
	}
}
