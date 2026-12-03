package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type providerModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Vendor      string `json:"vendor"`
}

type providerModelPage struct {
	Data    []providerModel `json:"data"`
	HasMore bool            `json:"has_more"`
	LastID  string          `json:"last_id"`
}

const providerCatalogLimit = 4 << 20

func readProviderModelPage(ctx context.Context, endpoint *url.URL, headers http.Header, maestro bool, runtime string, remaining *int64) (providerModelPage, error) {
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return providerModelPage{}, fmt.Errorf("cannot construct %s provider model discovery request", runtime)
	}
	request.Header = headers.Clone()
	request.Header.Set("Accept", "application/json")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(request)
	if err != nil {
		return providerModelPage{}, fmt.Errorf("cannot reach the configured %s provider model discovery endpoint", runtime)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return providerModelPage{}, fmt.Errorf("%s provider model discovery returned HTTP %d", runtime, response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, *remaining+1))
	if err != nil || int64(len(body)) > *remaining {
		return providerModelPage{}, fmt.Errorf("cannot read %s provider model catalog within the 4 MiB limit", runtime)
	}
	*remaining -= int64(len(body))
	var page providerModelPage
	if maestro {
		err = json.Unmarshal(body, &page.Data)
	} else {
		err = json.Unmarshal(body, &page)
	}
	if err != nil || page.Data == nil {
		return providerModelPage{}, fmt.Errorf("%s provider returned an invalid model catalog", runtime)
	}
	return page, nil
}

func providerCatalogEndpoint(baseURL, runtime string, maestroSuffixes []string, modelsSuffix string) (*url.URL, bool, error) {
	endpoint, err := url.Parse(baseURL)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return nil, false, fmt.Errorf("configured %s model provider requires an HTTP(S) base URL", runtime)
	}
	if endpoint.User != nil || endpoint.Fragment != "" {
		return nil, false, errors.New("model provider base URL must not contain user information or a fragment")
	}
	endpoint.Path = strings.TrimRight(endpoint.Path, "/")
	maestro := false
	for _, suffix := range maestroSuffixes {
		if strings.HasSuffix(endpoint.Path, suffix) {
			// Maestro's inventory is separate from its compatibility APIs.
			endpoint.Path = strings.TrimSuffix(endpoint.Path, suffix) + "/api/v1/lm/chatModels"
			maestro = true
			break
		}
	}
	if !maestro {
		if modelsSuffix == "/v1/models" && strings.HasSuffix(endpoint.Path, "/v1") {
			endpoint.Path += "/models"
		} else {
			endpoint.Path += modelsSuffix
		}
	}
	endpoint.RawPath = ""
	return endpoint, maestro, nil
}

func projectProviderModels(native Catalog, available []providerModel, maestro bool, provider, defaultModel string) Catalog {
	known := make(map[string]Model, len(native.Models))
	for _, model := range native.Models {
		known[model.ID] = model
	}
	models := make([]Model, 0, len(available))
	seen := make(map[string]bool, len(available))
	defaultIndex := 0
	for _, entry := range available {
		// The Maestro proxy cannot execute other VS Code vendors.
		if maestro && entry.Vendor != "copilot" {
			continue
		}
		id := strings.TrimSpace(entry.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		model := known[id]
		model.ID = id
		model.Provider = provider
		model.Default = false
		switch {
		case entry.Name != "":
			model.Label = entry.Name
		case entry.DisplayName != "":
			model.Label = entry.DisplayName
		case model.Label == "":
			model.Label = id
		}
		if id == defaultModel {
			defaultIndex = len(models)
		}
		models = append(models, model)
	}
	if len(models) > 0 {
		models[defaultIndex].Default = true
	}
	native.Models = models
	native.Unavailable = nil
	native.Fallback = false
	return native
}
