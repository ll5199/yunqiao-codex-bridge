package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type nativeAuthState string

const (
	nativeAuthReady      nativeAuthState = "ready"
	nativeAuthMissing    nativeAuthState = "missing"
	nativeAuthKeyring    nativeAuthState = "keyring"
	nativeAuthAPIKeyOnly nativeAuthState = "api_key_only"
	nativeAuthInvalid    nativeAuthState = "invalid"
)

type nativeAuthStatus struct {
	State       nativeAuthState `json:"state"`
	Ready       bool            `json:"ready"`
	AccountID   string          `json:"accountID,omitempty"`
	Message     string          `json:"message"`
	accessToken string
}

type codexAuthFile struct {
	AuthMode     string `json:"auth_mode"`
	OpenAIAPIKey string `json:"OPENAI_API_KEY"`
	Tokens       *struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		AccountID    string `json:"account_id"`
	} `json:"tokens"`
}

func readEffectiveNativeAuth() nativeAuthStatus {
	home, err := effectiveCodexHome()
	if err != nil {
		return nativeAuthStatus{
			State:   nativeAuthInvalid,
			Ready:   false,
			Message: "无法定位 Codex 配置目录：" + err.Error(),
		}
	}
	return inspectNativeAuth(home)
}

// inspectNativeAuth performs read-only inspection of Codex native OAuth tokens.
// It never modifies auth.json/config.toml and never attempts automatic token refresh.
func inspectNativeAuth(codexHome string) nativeAuthStatus {
	storeMode := readCodexCredentialsStore(codexHome)
	authPath := filepath.Join(codexHome, "auth.json")
	raw, err := os.ReadFile(authPath)
	if err != nil {
		if os.IsNotExist(err) {
			if storeMode == "keyring" {
				return nativeAuthStatus{
					State:   nativeAuthKeyring,
					Ready:   false,
					Message: "检测到 Codex 使用系统凭据库（keyring）保存登录态，且未找到 auth.json。本工具不会自动刷新或读取系统凭据库，请在 Codex 配置改用文件存储，或通过「官方账号」启动一次 Codex 登录后重试。",
				}
			}
			return nativeAuthStatus{
				State:   nativeAuthMissing,
				Ready:   false,
				Message: "未找到原生登录文件 ~/.codex/auth.json。请先通过「官方账号」启动一次 Codex 并完成 ChatGPT 登录。",
			}
		}
		return nativeAuthStatus{
			State:   nativeAuthInvalid,
			Ready:   false,
			Message: "读取 ~/.codex/auth.json 失败：" + err.Error(),
		}
	}

	var parsed codexAuthFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nativeAuthStatus{
			State:   nativeAuthInvalid,
			Ready:   false,
			Message: "解析 ~/.codex/auth.json 失败，请通过「官方账号」重新启动一次 Codex 登录。",
		}
	}

	if parsed.Tokens != nil {
		token := strings.TrimSpace(parsed.Tokens.AccessToken)
		accountID := strings.TrimSpace(parsed.Tokens.AccountID)
		if token != "" && accountID != "" {
			return nativeAuthStatus{
				State:       nativeAuthReady,
				Ready:       true,
				AccountID:   accountID,
				Message:     "已检测到原生 ChatGPT 登录令牌（只读）",
				accessToken: token,
			}
		}
	}

	if storeMode == "keyring" {
		return nativeAuthStatus{
			State:   nativeAuthKeyring,
			Ready:   false,
			Message: "检测到 Codex 配置为 keyring 凭据库，auth.json 中无原生令牌。本工具不读取系统凭据库且不自动刷新，请改用文件存储或在「官方账号」模式下重新登录。",
		}
	}

	if strings.TrimSpace(parsed.OpenAIAPIKey) != "" {
		return nativeAuthStatus{
			State:   nativeAuthAPIKeyOnly,
			Ready:   false,
			Message: "当前 ~/.codex/auth.json 仅包含 API Key，缺少 ChatGPT 原生 OAuth 登录令牌。请先通过「官方账号」启动一次 Codex 并完成登录。",
		}
	}

	return nativeAuthStatus{
		State:   nativeAuthMissing,
		Ready:   false,
		Message: "auth.json 中缺少有效的 ChatGPT 原生令牌（access_token / account_id）。请先通过「官方账号」启动一次 Codex 并重新登录。",
	}
}

func readCodexCredentialsStore(codexHome string) string {
	raw, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return ""
	}
	var cfg map[string]any
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return ""
	}
	value, _ := cfg["cli_auth_credentials_store"].(string)
	return strings.ToLower(strings.TrimSpace(value))
}
