package models

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// OpenRouterCatalog returns the exact tool-capable routes available on the
// selected access path, together with exact route IDs OpenRouter or a
// separately verified serving publisher says must not be offered for new
// assignments. The public inventory is always read for lifecycle metadata:
// an account-scoped list can omit a route because of guardrails or preferences
// and that omission must not erase a public expiration notice.
//
// When account is true, selected IDs come from /models/user; otherwise they
// come from /models. do is the credential-store-backed sender when a key is
// configured, or the plain client.Do when no key is configured. This function
// never reads or retains a credential.
func OpenRouterCatalog(ctx context.Context, c *http.Client, do Do, base string, account bool) (List, error) {
	if c == nil {
		c = http.DefaultClient
	}
	if do == nil {
		do = c.Do
	}
	type modelPage struct {
		Data []struct {
			ID            string  `json:"id"`
			Name          string  `json:"name"`
			ContextLength int64   `json:"context_length"`
			Expiration    *string `json:"expiration_date"`
		} `json:"data"`
	}
	origin := strings.TrimSuffix(base, "/")
	query := "?supported_parameters=tools"
	var public modelPage
	if err := get(ctx, do, origin+"/v1/models"+query, func(http.Header) {}, &public); err != nil {
		return List{}, err
	}
	selected := public
	if account {
		var user modelPage
		if err := get(ctx, do, origin+"/v1/models/user"+query, func(http.Header) {}, &user); err != nil {
			return List{}, err
		}
		selected = user
	}

	out := List{Models: make([]Model, 0, len(selected.Data))}
	excluded := make(map[string]struct{})
	for _, row := range public.Data {
		if row.Expiration != nil {
			excluded[row.ID] = struct{}{}
			out.Excluded = append(out.Excluded, ExcludedModel{
				ID: row.ID, Label: row.Name,
				Reason: "OpenRouter published a non-null expiration_date for this exact route; it is excluded from new assignments.",
				Date:   *row.Expiration,
			})
			continue
		}
		if openRouterMistralDeprecated(ctx, do, origin, row.ID) {
			excluded[row.ID] = struct{}{}
			out.Excluded = append(out.Excluded, ExcludedModel{
				ID: row.ID, Label: row.Name,
				Reason: "Mistral marks this exact native model deprecated and OpenRouter currently reports only Mistral as a serving host.",
				Date:   "2027-04-30",
			})
		}
	}
	for _, row := range selected.Data {
		if _, denied := excluded[row.ID]; denied {
			continue
		}
		out.Models = append(out.Models, Model{
			ID: row.ID, Label: row.Name,
			Capabilities: []string{"completion", "tools"}, ContextLength: row.ContextLength,
		})
	}
	out.Models = keep(out.Models)
	slices.SortFunc(out.Excluded, func(a, b ExcludedModel) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// Only these exact Mistral serverless IDs have a matching native lifecycle
// notice in the captured audit. A provider namespace by itself is not enough:
// OpenRouter can route the same ID through Bedrock, Azure, DeepInfra or other
// hosts with their own lifecycle. Apply Mistral's notice only if the current
// endpoint API proves every serving host is Mistral.
var mistralDeprecatedRoutes = map[string]struct{}{
	"mistralai/mistral-large-2512":       {},
	"mistralai/mistral-large-2512:batch": {},
	"mistralai/mistral-medium-3-5":       {},
	"mistralai/mistral-medium-3-5:batch": {},
}

func openRouterMistralDeprecated(ctx context.Context, do Do, base, id string) bool {
	if _, ok := mistralDeprecatedRoutes[id]; !ok {
		return false
	}
	parts := strings.SplitN(id, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	path := "/v1/models/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1]) + "/endpoints"
	var reply struct {
		Data struct {
			Endpoints []struct {
				ProviderName string `json:"provider_name"`
			} `json:"endpoints"`
		} `json:"data"`
	}
	if err := get(ctx, do, strings.TrimSuffix(base, "/")+path, func(http.Header) {}, &reply); err != nil || len(reply.Data.Endpoints) == 0 {
		// Unknown host identity is not evidence of retirement.
		return false
	}
	for _, endpoint := range reply.Data.Endpoints {
		if !strings.EqualFold(strings.TrimSpace(endpoint.ProviderName), "Mistral") {
			return false
		}
	}
	return true
}

// Provider lists a provider catalog by the protocol named in the provider
// registry. The catalog name is data; it is not inferred from an agent ID.
func Provider(ctx context.Context, do Do, catalog, base string) ([]Model, error) {
	switch catalog {
	case "xai":
		return XAI(ctx, do, base)
	default:
		return nil, ErrUnreadable
	}
}

// XAI lists the language models available to the configured API key. This is
// narrower and more useful than a generic /v1/models list: it carries aliases,
// modalities, context length and reasoning-effort metadata for chat models.
func XAI(ctx context.Context, do Do, base string) ([]Model, error) {
	// The provider splits useful metadata across two authenticated catalogs:
	// /v1/models carries context_length, while /v1/language-models narrows the
	// list to chat/image-understanding models and adds modalities and aliases.
	// Merge by exact canonical ID so image-generation-only models never enter
	// the coding-agent picker.
	var baseCatalog struct {
		Data []struct {
			ID            string `json:"id"`
			ContextLength int64  `json:"context_length"`
		} `json:"data"`
	}
	var page struct {
		Models []struct {
			ID            string   `json:"id"`
			Aliases       []string `json:"aliases"`
			Input         []string `json:"input_modalities"`
			ContextLength int64    `json:"context_length"`
			Capabilities  struct {
				ReasoningEffort json.RawMessage `json:"reasoning_effort"`
			} `json:"capabilities"`
		} `json:"models"`
	}
	if do == nil {
		return nil, ErrUnreachable
	}
	if err := get(ctx, do, strings.TrimSuffix(base, "/")+"/v1/models", func(http.Header) {}, &baseCatalog); err != nil {
		return nil, err
	}
	contextByID := make(map[string]int64, len(baseCatalog.Data))
	for _, model := range baseCatalog.Data {
		if idShape.MatchString(model.ID) && model.ContextLength > 0 {
			contextByID[model.ID] = model.ContextLength
		}
	}
	if err := get(ctx, do, strings.TrimSuffix(base, "/")+"/v1/language-models", func(http.Header) {}, &page); err != nil {
		return nil, err
	}
	canonical := make(map[string]Model, len(page.Models))
	order := make([]string, 0, len(page.Models))
	for _, item := range page.Models {
		if !idShape.MatchString(item.ID) {
			continue
		}
		if _, seen := canonical[item.ID]; seen {
			continue
		}
		capabilities := []string{"completion"}
		if slices.Contains(item.Input, "image") {
			capabilities = append(capabilities, "vision")
		}
		thinking := reasoningValues(item.Capabilities.ReasoningEffort)
		contextLength := contextByID[item.ID]
		if item.ContextLength > 0 {
			// Keep the value only if the richer endpoint itself supplied it;
			// otherwise rely on the exact-ID companion catalog above.
			contextLength = item.ContextLength
		}
		canonical[item.ID] = Model{ID: item.ID, Capabilities: capabilities, Thinking: thinking, ContextLength: contextLength}
		order = append(order, item.ID)
	}
	// Canonical IDs must take precedence over aliases. A provider can retain
	// an old alias whose spelling later becomes another model's canonical ID;
	// presenting that ID as an alias would make the picker lie about its target.
	out := make([]Model, 0, len(page.Models)*2)
	for _, id := range order {
		out = append(out, canonical[id])
	}
	for _, item := range page.Models {
		if _, ok := canonical[item.ID]; !ok {
			continue
		}
		contextLength := canonical[item.ID].ContextLength
		capabilities := canonical[item.ID].Capabilities
		thinking := canonical[item.ID].Thinking
		for _, alias := range cleanModelAliases(item.Aliases, item.ID) {
			if _, isCanonical := canonical[alias]; isCanonical {
				continue
			}
			out = append(out, Model{ID: alias, Label: alias + " (alias for " + item.ID + ")", Capabilities: capabilities, Thinking: thinking, ContextLength: contextLength})
		}
	}
	return keep(out), nil
}

func cleanModelAliases(values []string, canonical string) []string {
	seen := map[string]bool{canonical: true}
	var out []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if !idShape.MatchString(value) || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func reasoningValues(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var values []string
	if json.Unmarshal(raw, &values) == nil {
		return cleanWords(values)
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return nil
	}
	for _, key := range []string{"supported", "levels", "values", "efforts"} {
		if json.Unmarshal(object[key], &values) == nil {
			return cleanWords(values)
		}
	}
	return nil
}

func cleanWords(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(strings.ToLower(value))
		if value == "" || len(value) > 40 {
			continue
		}
		valid := true
		for _, r := range value {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' {
				valid = false
				break
			}
		}
		if valid && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	slices.Sort(out)
	return out
}
