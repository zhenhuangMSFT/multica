package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func claudeConfiguredProviderCatalog(ctx context.Context, cmd Command, native Catalog) (Catalog, error) {
	// A fixed-argument runtime may select an entirely different configuration.
	if len(cmd.Prefix) != 0 {
		return native, nil
	}
	dir, err := claudeConfigDir(os.Environ(), "")
	if err != nil {
		return Catalog{}, errors.New("cannot locate Claude model provider configuration")
	}
	var settings struct {
		Env map[string]string `json:"env"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Catalog{}, errors.New("cannot read Claude model provider configuration")
	}
	if err == nil && json.Unmarshal(raw, &settings) != nil {
		return Catalog{}, errors.New("cannot parse Claude model provider configuration")
	}
	// Claude applies settings env over the inherited process environment.
	env := func(key string) string {
		if value, ok := settings.Env[key]; ok {
			return value
		}
		return os.Getenv(key)
	}
	for _, key := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		if value := strings.ToLower(env(key)); value == "1" || value == "true" {
			return native, nil
		}
	}
	baseURL := strings.TrimSpace(env("ANTHROPIC_BASE_URL"))
	if baseURL == "" {
		return native, nil
	}
	base, parseErr := url.Parse(baseURL)
	if parseErr == nil && strings.EqualFold(base.Hostname(), "api.anthropic.com") {
		return native, nil
	}
	// /api/anthropic/v1 is the versioned form of the same Maestro API.
	endpoint, maestro, err := providerCatalogEndpoint(baseURL, "Claude",
		[]string{"/api/anthropic/v1", "/api/anthropic"}, "/v1/models")
	if err != nil {
		return Catalog{}, err
	}
	headers := make(http.Header)
	headers.Set("anthropic-version", "2023-06-01")
	if key := env("ANTHROPIC_API_KEY"); key != "" {
		headers.Set("x-api-key", key)
	}
	if token := env("ANTHROPIC_AUTH_TOKEN"); token != "" {
		headers.Set("Authorization", "Bearer "+token)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	remaining := int64(providerCatalogLimit)
	var available []providerModel
	seenCursors := make(map[string]bool)
	for pageNumber := 0; pageNumber < 100; pageNumber++ {
		page, err := readProviderModelPage(ctx, endpoint, headers, maestro, "Claude", &remaining)
		if err != nil {
			return Catalog{}, err
		}
		available = append(available, page.Data...)
		if maestro || !page.HasMore {
			return projectProviderModels(native, available, maestro, "anthropic", env("ANTHROPIC_MODEL")), nil
		}
		if page.LastID == "" || seenCursors[page.LastID] {
			return Catalog{}, errors.New("Claude provider returned invalid model catalog pagination")
		}
		seenCursors[page.LastID] = true
		query := endpoint.Query()
		query.Set("after_id", page.LastID)
		endpoint.RawQuery = query.Encode()
	}
	return Catalog{}, errors.New("Claude provider model catalog exceeded the pagination limit")
}
