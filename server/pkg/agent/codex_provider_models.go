package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type codexCatalogProvider struct {
	BaseURL    string            `toml:"base_url"`
	EnvKey     string            `toml:"env_key"`
	Headers    map[string]string `toml:"http_headers"`
	EnvHeaders map[string]string `toml:"env_http_headers"`
}

type codexCatalogSelection struct {
	Model    string `toml:"model"`
	Provider string `toml:"model_provider"`
}

type codexCatalogConfig struct {
	codexCatalogSelection
	Profile   string                           `toml:"profile"`
	Providers map[string]codexCatalogProvider  `toml:"model_providers"`
	Profiles  map[string]codexCatalogSelection `toml:"profiles"`
}

// Codex's debug catalog can remain bundled even for a custom provider. Query
// that provider for availability; use Codex only for known capability metadata.
func codexConfiguredProviderCatalog(ctx context.Context, cmd Command, native Catalog) (Catalog, error) {
	// A wrapper may select a different home or provider. Its own discovery,
	// rather than the daemon's ambient config, remains authoritative.
	if len(cmd.Prefix) != 0 {
		return native, nil
	}
	codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if codexHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Catalog{}, fmt.Errorf("locate Codex model configuration: %w", err)
		}
		codexHome = filepath.Join(home, ".codex")
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if errors.Is(err, os.ErrNotExist) {
		return native, nil
	}
	if err != nil {
		return Catalog{}, errors.New("cannot read Codex model provider configuration")
	}
	var config codexCatalogConfig
	if err := toml.Unmarshal(raw, &config); err != nil {
		return Catalog{}, errors.New("cannot parse Codex model provider configuration")
	}
	if config.Profile != "" {
		profile, ok := config.Profiles[config.Profile]
		if !ok {
			return Catalog{}, errors.New("configured Codex profile does not exist")
		}
		if profile.Provider != "" {
			config.Provider = profile.Provider
		}
		if profile.Model != "" {
			config.Model = profile.Model
		}
	}
	if config.Provider == "" || config.Provider == "openai" {
		return native, nil
	}
	provider, ok := config.Providers[config.Provider]
	if !ok {
		return native, nil
	}
	endpoint, maestro, err := providerCatalogEndpoint(provider.BaseURL, "Codex", []string{"/api/openai/v1"}, "/models")
	if err != nil {
		return Catalog{}, err
	}
	headers := make(http.Header)
	for key, value := range provider.Headers {
		headers.Set(key, value)
	}
	for key, name := range provider.EnvHeaders {
		value := os.Getenv(name)
		if value == "" {
			return Catalog{}, errors.New("Codex provider model discovery requires a configured header environment variable")
		}
		headers.Set(key, value)
	}
	if provider.EnvKey != "" {
		token := os.Getenv(provider.EnvKey)
		if token == "" {
			return Catalog{}, errors.New("Codex provider model discovery requires its configured API key environment variable")
		}
		headers.Set("Authorization", "Bearer "+token)
	}
	remaining := int64(providerCatalogLimit)
	page, err := readProviderModelPage(ctx, endpoint, headers, maestro, "Codex", &remaining)
	if err != nil {
		return Catalog{}, err
	}
	return projectProviderModels(native, page.Data, maestro, config.Provider, config.Model), nil
}
