package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func setClaudeCatalogConfig(t *testing.T, env map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	for _, key := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_MODEL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		t.Setenv(key, "")
	}
	raw, err := json.Marshal(map[string]any{"env": env})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestClaudeConfiguredProviderCatalogMaestro(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/proxy/api/v1/lm/chatModels" {
			t.Errorf("unexpected discovery request: %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, `[
			{"id":"claude-known","name":"Known from provider","vendor":"copilot"},
			{"id":"gpt-6-astra[1m]","name":"GPT","vendor":"copilot"},
			{"id":"gpt-6-astra[1m]","vendor":"copilot"},
			{"id":"gpt-6-astra","vendor":"copilot"},
			{"id":"gemini-new","vendor":"copilot"},
			{"id":"unsupported","vendor":"copilotcli"},
			{"id":"no-vendor"},{"id":"","vendor":"copilot"}
		]`)
	}))
	defer server.Close()
	for _, suffix := range []string{"/api/anthropic/", "/api/anthropic/v1"} {
		t.Run(suffix, func(t *testing.T) {
			setClaudeCatalogConfig(t, map[string]string{
				"ANTHROPIC_BASE_URL": server.URL + "/proxy" + suffix,
				"ANTHROPIC_MODEL":    "gpt-6-astra[1m]",
			})
			thinking := &ModelThinking{SupportedLevels: []ThinkingLevel{{Value: "high"}}}
			native := Catalog{
				Fallback: true, CLIThinkingLevels: []string{"high"},
				Unavailable: []UnavailableModel{{ID: "native-disabled"}},
				Models: []Model{
					{ID: "claude-known", Default: true, Thinking: thinking},
					{ID: "gpt-6-astra", Thinking: thinking},
					{ID: "native-only"},
				},
			}
			got, err := claudeConfiguredProviderCatalog(context.Background(), Command{}, native)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, model := range got.Models {
				ids = append(ids, model.ID)
			}
			if !reflect.DeepEqual(ids, []string{"claude-known", "gpt-6-astra[1m]", "gpt-6-astra", "gemini-new"}) {
				t.Fatalf("provider inventory not preserved: %v", ids)
			}
			if got.Fallback || len(got.Unavailable) != 0 || !got.Verified() {
				t.Fatalf("native availability leaked into provider catalog: %+v", got)
			}
			if got.Models[0].Thinking != thinking || got.Models[2].Thinking != thinking ||
				got.Models[0].Label != "Known from provider" || got.Models[0].Default ||
				!got.Models[1].Default || got.Models[1].Thinking != nil || got.Models[3].Thinking != nil {
				t.Fatalf("metadata or default guessed instead of exact-ID matching: %+v", got.Models)
			}
			if !native.Fallback || !native.Models[0].Default || native.Models[0].Label != "" {
				t.Fatal("provider projection mutated the cached native catalog")
			}
		})
	}
}

func TestClaudeConfiguredProviderCatalogSettingsPrecedenceAndPagination(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/gateway/v1/models" || r.URL.Query().Get("api-version") != "test" ||
			r.Header.Get("x-api-key") != "settings-key" ||
			r.Header.Get("Authorization") != "Bearer settings-token" ||
			r.Header.Get("anthropic-version") != "2023-06-01" {
			t.Error("provider path, query, version or configured authentication not respected")
		}
		if r.URL.Query().Get("after_id") == "" {
			fmt.Fprint(w, `{"data":[{"id":"first","display_name":"First"}],"has_more":true,"last_id":"first"}`)
		} else {
			if r.URL.Query().Get("after_id") != "first" {
				t.Error("wrong pagination cursor")
			}
			fmt.Fprint(w, `{"data":[{"id":"second","display_name":"Second"}],"has_more":false}`)
		}
	}))
	defer server.Close()
	for _, suffix := range []string{"/gateway", "/gateway/v1/"} {
		t.Run(suffix, func(t *testing.T) {
			setClaudeCatalogConfig(t, map[string]string{
				"ANTHROPIC_BASE_URL":   server.URL + suffix + "?api-version=test",
				"ANTHROPIC_MODEL":      "second",
				"ANTHROPIC_API_KEY":    "settings-key",
				"ANTHROPIC_AUTH_TOKEN": "settings-token",
			})
			t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1/wrong")
			t.Setenv("ANTHROPIC_MODEL", "first")
			t.Setenv("ANTHROPIC_API_KEY", "process-key")
			t.Setenv("ANTHROPIC_AUTH_TOKEN", "process-token")
			got, err := claudeConfiguredProviderCatalog(context.Background(), Command{}, Catalog{})
			if err != nil || len(got.Models) != 2 || got.Models[1].Label != "Second" || !got.Models[1].Default {
				t.Fatalf("settings environment or pagination ignored: %+v %v", got, err)
			}
		})
	}
	if calls.Load() != 4 {
		t.Fatalf("expected two pages per base URL, got %d calls", calls.Load())
	}
}

func TestClaudeConfiguredProviderCatalogEnvironmentAndConfigDir(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("x-api-key") != "process-key" {
			t.Error("process environment not used when absent from settings")
		}
		fmt.Fprint(w, `{"data":[{"id":"process-model"}]}`)
	}))
	defer server.Close()
	dir := setClaudeCatalogConfig(t, nil)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("ANTHROPIC_BASE_URL", server.URL)
	t.Setenv("ANTHROPIC_API_KEY", "process-key")
	if err := os.Remove(filepath.Join(dir, "settings.json")); err != nil {
		t.Fatal(err)
	}
	got, err := claudeConfiguredProviderCatalog(context.Background(), Command{}, Catalog{})
	if err != nil || len(got.Models) != 1 || got.Models[0].ID != "process-model" {
		t.Fatalf("process-only provider not discovered: %+v %v", got, err)
	}
	// A second profile must not reuse the first profile's endpoint or catalog.
	setClaudeCatalogConfig(t, map[string]string{"ANTHROPIC_BASE_URL": ""})
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1/wrong")
	got, err = claudeConfiguredProviderCatalog(context.Background(), Command{}, Catalog{Models: []Model{{ID: "native"}}})
	if err != nil || len(got.Models) != 1 || got.Models[0].ID != "native" {
		t.Fatalf("profile isolation failed: %+v %v", got, err)
	}
}

func TestClaudeConfiguredProviderCatalogDefaultHomeAndEmptyInventory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer server.Close()
	dir := setClaudeCatalogConfig(t, nil)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"env": map[string]string{"ANTHROPIC_BASE_URL": server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// This file must be ignored after selecting the default home.
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := claudeConfiguredProviderCatalog(context.Background(), Command{}, Catalog{Models: []Model{{ID: "native"}}})
	if err != nil || got.Models == nil || len(got.Models) != 0 || got.Fallback {
		t.Fatalf("empty inventory was replaced by native models, or default home ignored: %+v %v", got, err)
	}
}

func TestClaudeConfiguredProviderCatalogErrorsDoNotExposeCredentials(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"non-success", 503, "sensitive-response"},
		{"invalid JSON", 200, "sensitive-response"},
		{"missing inventory", 200, `{}`},
		{"null inventory", 200, `{"data":null}`},
		{"invalid pagination", 200, `{"data":[],"has_more":true}`},
		{"repeated cursor", 200, `{"data":[],"has_more":true,"last_id":"same"}`},
		{"oversized", 200, strings.Repeat("x", providerCatalogLimit+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			setClaudeCatalogConfig(t, map[string]string{
				"ANTHROPIC_BASE_URL":   server.URL + "?key=sensitive-query",
				"ANTHROPIC_API_KEY":    "sensitive-key",
				"ANTHROPIC_AUTH_TOKEN": "sensitive-token",
			})
			got, err := claudeConfiguredProviderCatalog(context.Background(), Command{}, Catalog{Models: []Model{{ID: "stale"}}})
			if err == nil || len(got.Models) != 0 {
				t.Fatalf("provider failure hidden: %+v %v", got, err)
			}
			for _, secret := range []string{"sensitive-", server.URL} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error exposed provider details: %v", err)
				}
			}
		})
	}
	t.Run("redirect", func(t *testing.T) {
		var redirected atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redirected.Add(1)
		}))
		defer target.Close()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"?token=sensitive-token", http.StatusFound)
		}))
		defer server.Close()
		setClaudeCatalogConfig(t, map[string]string{"ANTHROPIC_BASE_URL": server.URL, "ANTHROPIC_API_KEY": "sensitive-key"})
		_, err := claudeConfiguredProviderCatalog(context.Background(), Command{}, Catalog{})
		if err == nil || redirected.Load() != 0 || strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), target.URL) {
			t.Fatalf("redirect followed or exposed: calls=%d error=%v", redirected.Load(), err)
		}
	})
	t.Run("invalid credential-bearing URL", func(t *testing.T) {
		setClaudeCatalogConfig(t, map[string]string{"ANTHROPIC_BASE_URL": "http://user:sensitive-password@127.0.0.1:1"})
		_, err := claudeConfiguredProviderCatalog(context.Background(), Command{}, Catalog{})
		if err == nil || strings.Contains(err.Error(), "sensitive-password") {
			t.Fatalf("unsafe URL accepted or exposed: %v", err)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		setClaudeCatalogConfig(t, map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:1?token=sensitive-query"})
		_, err := claudeConfiguredProviderCatalog(context.Background(), Command{}, Catalog{})
		if err == nil || strings.Contains(err.Error(), "sensitive-query") {
			t.Fatalf("transport failure hidden or exposed: %v", err)
		}
	})
}

func TestClaudeConfiguredProviderCatalogNativeAndWrapperIsolation(t *testing.T) {
	native := Catalog{Models: []Model{{ID: "native"}}, Fallback: true}
	for _, env := range []map[string]string{
		nil,
		{"ANTHROPIC_BASE_URL": "https://api.anthropic.com"},
		{"ANTHROPIC_BASE_URL": "http://127.0.0.1:1", "CLAUDE_CODE_USE_BEDROCK": "1"},
		{"ANTHROPIC_BASE_URL": "http://127.0.0.1:1", "CLAUDE_CODE_USE_VERTEX": "true"},
		{"ANTHROPIC_BASE_URL": "http://127.0.0.1:1", "CLAUDE_CODE_USE_FOUNDRY": "1"},
	} {
		setClaudeCatalogConfig(t, env)
		got, err := claudeConfiguredProviderCatalog(context.Background(), Command{}, native)
		if err != nil || !reflect.DeepEqual(got, native) {
			t.Fatalf("native discovery changed: %+v %v", got, err)
		}
	}
	dir := setClaudeCatalogConfig(t, nil)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte("invalid-sensitive-config"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := claudeConfiguredProviderCatalog(context.Background(), Command{Prefix: []string{"start", "other-profile"}}, native)
	if err != nil || !reflect.DeepEqual(got, native) {
		t.Fatalf("ambient config leaked into wrapper discovery: %+v %v", got, err)
	}
	_, err = claudeConfiguredProviderCatalog(context.Background(), Command{}, native)
	if err == nil || strings.Contains(err.Error(), "invalid-sensitive-config") {
		t.Fatalf("invalid settings not safely reported: %v", err)
	}
}

func TestListModelsClaudeRefreshesConfiguredProvider(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `[{"id":"first","vendor":"copilot"}]`)
		} else {
			fmt.Fprint(w, `[{"id":"first","vendor":"copilot"},{"id":"added","vendor":"copilot"}]`)
		}
	}))
	defer server.Close()
	setClaudeCatalogConfig(t, map[string]string{"ANTHROPIC_BASE_URL": server.URL + "/api/anthropic"})
	fake := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fake, []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "2.1.258 (Claude Code)"
else
  cat > /dev/null
  echo '{"type":"control_response","response":{"subtype":"success","request_id":"multica-list-models","response":{"models":[{"value":"native","resolvedModel":"native","displayName":"Native"}]}}}'
fi
`))
	for count := 1; count <= 2; count++ {
		got, err := ListModels(context.Background(), "claude", Command{Path: fake})
		if err != nil || len(got.Models) != count || got.Models[0].ID != "first" {
			t.Fatalf("provider additions hidden behind CLI discovery cache: %+v %v", got, err)
		}
	}
}
