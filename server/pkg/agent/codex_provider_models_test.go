package agent

import (
	"context"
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

func setCodexCatalogConfig(t *testing.T, config string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCodexConfiguredProviderCatalogMaestro(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/proxy/api/v1/lm/chatModels" {
			t.Errorf("unexpected discovery request: %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, `[
			{"id":"known","name":"Known from provider","vendor":"copilot"},
			{"id":"new-model","name":"New model","vendor":"copilot"},
			{"id":"new-model","name":"Duplicate","vendor":"copilot"},
			{"id":"other-vendor","vendor":"copilotcli"},
			{"id":"another-family","vendor":"copilot"}
		]`)
	}))
	defer server.Close()
	setCodexCatalogConfig(t, fmt.Sprintf(`
model = "new-model"
model_provider = "gateway"
[model_providers.gateway]
base_url = %q
`, server.URL+"/proxy/api/openai/v1/"))
	thinking := &ModelThinking{DefaultLevel: "high", SupportedLevels: []ThinkingLevel{{Value: "high"}}}
	native := Catalog{Models: []Model{
		{ID: "known", Default: true, Thinking: thinking, ServiceTiers: []ModelServiceTier{{ID: "priority"}}},
		{ID: "native-only"},
	}}
	got, err := codexConfiguredProviderCatalog(context.Background(), Command{}, native)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, model := range got.Models {
		ids = append(ids, model.ID)
		if model.Provider != "gateway" {
			t.Errorf("wrong provider: %+v", model)
		}
	}
	if !reflect.DeepEqual(ids, []string{"known", "new-model", "another-family"}) {
		t.Fatalf("provider inventory not preserved: %v", ids)
	}
	if got.Models[0].Thinking != thinking || len(got.Models[0].ServiceTiers) != 1 || got.Models[0].Label != "Known from provider" {
		t.Fatalf("known metadata lost: %+v", got.Models[0])
	}
	if got.Models[0].Default || !got.Models[1].Default || got.Models[1].Thinking != nil || len(got.Models[1].ServiceTiers) != 0 {
		t.Fatalf("new model capabilities or default were guessed: %+v", got.Models)
	}
	if !native.Models[0].Default || native.Models[0].Label != "" {
		t.Fatal("provider projection mutated the cached CLI catalog")
	}
}

func TestCodexConfiguredProviderCatalogProfileAndHeaders(t *testing.T) {
	t.Setenv("MULTICA_TEST_MODEL_KEY", "fixture-key")
	t.Setenv("MULTICA_TEST_MODEL_HEADER", "fixture-header")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.URL.Query().Get("api-version") != "test" ||
			r.Header.Get("Authorization") != "Bearer fixture-key" ||
			r.Header.Get("X-Static") != "static" || r.Header.Get("X-Env") != "fixture-header" {
			t.Error("provider path, query or configured authentication was not respected")
		}
		fmt.Fprint(w, `{"data":[{"id":"profile-model","display_name":"Profile Model"}]}`)
	}))
	defer server.Close()
	setCodexCatalogConfig(t, fmt.Sprintf(`
profile = "selected"
model_provider = "openai"
[profiles.selected]
model = "profile-model"
model_provider = "custom"
[model_providers.custom]
base_url = %q
env_key = "MULTICA_TEST_MODEL_KEY"
[model_providers.custom.http_headers]
X-Static = "static"
[model_providers.custom.env_http_headers]
X-Env = "MULTICA_TEST_MODEL_HEADER"
`, server.URL+"/v1?api-version=test"))
	got, err := codexConfiguredProviderCatalog(context.Background(), Command{}, Catalog{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "profile-model" || got.Models[0].Label != "Profile Model" || !got.Models[0].Default {
		t.Fatalf("selected profile model missing: %+v", got)
	}
}

func TestCodexConfiguredProviderCatalogFailuresAreExplicit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"unavailable endpoint", http.StatusServiceUnavailable, "sensitive-response"},
		{"malformed JSON", http.StatusOK, "sensitive-response"},
		{"missing inventory", http.StatusOK, `{}`},
		{"null inventory", http.StatusOK, `{"data":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			setCodexCatalogConfig(t, fmt.Sprintf("model_provider='custom'\n[model_providers.custom]\nbase_url=%q\n", server.URL))
			got, err := codexConfiguredProviderCatalog(context.Background(), Command{}, Catalog{Models: []Model{{ID: "stale"}}})
			if err == nil || len(got.Models) != 0 || strings.Contains(err.Error(), "sensitive-response") {
				t.Fatalf("failure masked or response exposed: catalog=%+v error=%v", got, err)
			}
		})
	}
	t.Run("redirect does not forward credentials", func(t *testing.T) {
		var redirected atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redirected.Add(1)
		}))
		defer target.Close()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}))
		defer server.Close()
		setCodexCatalogConfig(t, fmt.Sprintf("model_provider='custom'\n[model_providers.custom]\nbase_url=%q\n", server.URL))
		_, err := codexConfiguredProviderCatalog(context.Background(), Command{}, Catalog{})
		if err == nil || redirected.Load() != 0 {
			t.Fatalf("redirect followed: calls=%d error=%v", redirected.Load(), err)
		}
	})
	t.Run("missing configured credentials", func(t *testing.T) {
		t.Setenv("MULTICA_TEST_MISSING_MODEL_KEY", "")
		setCodexCatalogConfig(t, "model_provider='custom'\n[model_providers.custom]\nbase_url='http://127.0.0.1:1/v1'\nenv_key='MULTICA_TEST_MISSING_MODEL_KEY'\n")
		if _, err := codexConfiguredProviderCatalog(context.Background(), Command{}, Catalog{}); err == nil || !strings.Contains(err.Error(), "API key environment variable") {
			t.Fatalf("missing credential was not reported: %v", err)
		}
	})
}

func TestCodexConfiguredProviderCatalogLeavesOtherRuntimesAlone(t *testing.T) {
	native := Catalog{Models: []Model{{ID: "native"}}}
	t.Run("missing config", func(t *testing.T) {
		t.Setenv("CODEX_HOME", t.TempDir())
		got, err := codexConfiguredProviderCatalog(context.Background(), Command{}, native)
		if err != nil || !reflect.DeepEqual(got, native) {
			t.Fatalf("unconfigured native discovery changed: %+v %v", got, err)
		}
	})
	t.Run("built-in provider", func(t *testing.T) {
		setCodexCatalogConfig(t, "model_provider='openai'\n")
		got, err := codexConfiguredProviderCatalog(context.Background(), Command{}, native)
		if err != nil || !reflect.DeepEqual(got, native) {
			t.Fatalf("native provider changed: %+v %v", got, err)
		}
	})
	t.Run("wrapper controls its own config", func(t *testing.T) {
		setCodexCatalogConfig(t, "model_provider='custom'\n[model_providers.custom]\nbase_url='http://127.0.0.1:1/v1'\n")
		got, err := codexConfiguredProviderCatalog(context.Background(), Command{Prefix: []string{"start", "other-profile"}}, native)
		if err != nil || !reflect.DeepEqual(got, native) {
			t.Fatalf("ambient provider replaced wrapper discovery: %+v %v", got, err)
		}
	})
}

func TestListModelsCodexRefreshesConfiguredProvider(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"data":[{"id":"model-%d"}]}`, calls.Add(1))
	}))
	defer server.Close()
	setCodexCatalogConfig(t, fmt.Sprintf("model_provider='custom'\n[model_providers.custom]\nbase_url=%q\n", server.URL))
	fake := filepath.Join(t.TempDir(), "codex")
	writeTestExecutable(t, fake, []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "codex-cli 0.163.0"
else
  echo '{"models":[{"slug":"native","visibility":"list"}]}'
fi
`))
	for i := 1; i <= 2; i++ {
		got, err := ListModels(context.Background(), "codex", Command{Path: fake})
		if err != nil || len(got.Models) != 1 || got.Models[0].ID != fmt.Sprintf("model-%d", i) {
			t.Fatalf("provider inventory hidden behind native discovery cache: %+v %v", got, err)
		}
	}
}
