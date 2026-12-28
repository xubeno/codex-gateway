// Copyright (c) 2026 Wesley Liddick & TokenFlux. LGPL-3.0-or-later.
// TokenRouter b962b1d, 2026-12-25. Extracted from backend/internal/provider/provider/model_catalogue.go
// Use the standard ID selector for this account and skip hidden models.
package openai

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type upstreamModelEntry struct {
	ID, Slug, Name, Visibility string
}

func ExtractUpstreamModelIDs(body []byte) ([]string, error) {
	return extractUpstreamModelIDsWithSelector(body, func(entry upstreamModelEntry) string {
		if entry.Visibility == "hide" || entry.Visibility == "hidden" {
			return ""
		}
		return upstreamModelEntryID(entry)
	})
}

const DefaultCodexModelsURL = "https://chatgpt.com/backend-api/codex/models"

func extractUpstreamModelIDsWithSelector(body []byte, selectID func(upstreamModelEntry) string) ([]string, error) {
	var response struct {
		// Data and Models are alternate object arrays that can both appear.
		// Extraction appends entries from both before blank removal, deduplication,
		// and sorting.
		Data   []upstreamModelEntry `json:"data"`   // standard model entry array
		Models []upstreamModelEntry `json:"models"` // manifest model entry array
	}
	// A top-level array cannot decode into the object wrapper. Retry that
	// supported shape before returning the original decode failure for an unusable
	// response.
	if err := json.Unmarshal(body, &response); err != nil {
		var arrayResponse []upstreamModelEntry
		if arrayErr := json.Unmarshal(body, &arrayResponse); arrayErr != nil {
			return nil, fmt.Errorf("parse upstream model list: %w", err)
		}

		models := make([]string, 0, len(arrayResponse))
		for _, entry := range arrayResponse {
			models = append(models, selectID(entry))
		}
		return dedupeAndSortModelIDs(models), nil
	}

	models := make([]string, 0, len(response.Data)+len(response.Models))
	for _, entry := range response.Data {
		models = append(models, selectID(entry))
	}
	for _, entry := range response.Models {
		models = append(models, selectID(entry))
	}

	// An empty decoded wrapper contributes no entries. Attempt the array
	// representation as well, and leave the result empty when that alternative is
	// unavailable.
	if len(models) == 0 {
		var arrayResponse []upstreamModelEntry
		if err := json.Unmarshal(body, &arrayResponse); err == nil {
			for _, entry := range arrayResponse {
				models = append(models, selectID(entry))
			}
		}
	}

	return dedupeAndSortModelIDs(models), nil
}

// upstreamModelEntryID chooses a standard catalogue identity by ID, slug, then
// name. Each candidate is trimmed before deciding whether it is usable, and the
// selected value loses one leading models/ prefix.
//
// The precedence accepts standard API IDs, Codex manifest slugs, and Gemini
// resource names while keeping a supplied standard ID ahead of display-oriented
// alternatives. Model and metadata fields are left to the Grok selector. An
// entry with none of these usable fields returns empty text for the collection
// normalizer to discard.
func upstreamModelEntryID(entry upstreamModelEntry) string {
	// Codex manifests can supply slug when ID is absent, and Gemini can use its
	// resource name. Consult those representations after earlier identity fields
	// are blank.
	modelID := strings.TrimSpace(entry.ID)
	if modelID == "" {
		modelID = strings.TrimSpace(entry.Slug)
	}
	if modelID == "" {
		modelID = strings.TrimSpace(entry.Name)
	}
	return strings.TrimPrefix(modelID, "models/")
}

// dedupeAndSortModelIDs returns a new sorted slice of distinct trimmed nonblank
// names. Matching is case-sensitive, input slice contents stay unchanged, and
// an empty input yields an allocated empty result.
func dedupeAndSortModelIDs(models []string) []string {
	seen := make(map[string]struct{}, len(models))
	result := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if _, exists := seen[model]; exists {
			continue
		}
		seen[model] = struct{}{}
		result = append(result, model)
	}
	sort.Strings(result)
	return result
}
