package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"

	"picus/internal/llm/catalog"
)

const (
	// maxListBytes and maxListed bound a model list: a service that sends more is cut off.
	maxListBytes = 1 << 20
	maxListed    = 1000
)

// errNotModelList means the address answered, but not with a list of models.
var errNotModelList = errors.New("answer is not a model list")

// listed is a model a provider offers, with what is known of it.
type listed struct {
	Model         string
	ContextWindow int
	Reasoning     bool
	// Described says the two values above are known (from the service or the model catalog);
	// false means nobody said, which the console shows as "not known" rather than "no".
	Described bool
	// MaxOutput is the answer cap to suggest; 0 when not known.
	MaxOutput int
}

// listModels asks the provider which models it serves. Anthropic reports the context window and
// thinking support of each model itself; of OpenAI-compatible services some do (DeepSeek) and most
// list only names, and then the rest comes from the model catalog.
func listModels(ctx context.Context, kind, baseURL, key string) ([]listed, error) {
	if kind == KindAnthropic {
		return listAnthropic(ctx, baseURL, key)
	}
	return listOpenAI(ctx, baseURL, key)
}

func listAnthropic(ctx context.Context, baseURL, key string) ([]listed, error) {
	client := anthropicSDK(baseURL, key)
	pager := client.Models.ListAutoPaging(ctx, anthropic.ModelListParams{Limit: anthropic.Int(100)})
	var out []listed
	for pager.Next() && len(out) < maxListed {
		m := pager.Current()
		out = append(out, listed{Model: m.ID, ContextWindow: int(m.MaxInputTokens), Reasoning: m.Capabilities.Thinking.Supported, Described: true, MaxOutput: int(m.MaxTokens)})
	}
	if err := pager.Err(); err != nil {
		return nil, anthropicFailure(ctx, err, key)
	}
	return out, nil
}

// listOpenAI reads GET {base_url}/models, the list every OpenAI-compatible service has. It is
// done by hand so that a service that answers a little differently (Ollama, vLLM) still works.
func listOpenAI(ctx context.Context, baseURL, key string) ([]listed, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := newHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxListBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxListBytes {
		return nil, errTooLarge
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, providerError(resp.StatusCode, string(raw), key, resp.Header)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
			// Not part of the OpenAI list; DeepSeek gives both.
			ContextWindow int `json:"context_window"`
			Effort        *struct {
				SupportedLevels []string `json:"supported_levels"`
			} `json:"effort"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Data == nil {
		return nil, errNotModelList
	}
	var out []listed
	for _, m := range body.Data {
		if m.ID == "" || len(out) >= maxListed {
			continue
		}
		item := listed{Model: m.ID}
		if p := catalog.Resolve(KindOpenAI, baseURL, m.ID, catalog.Overrides{}); p.Known {
			item.ContextWindow, item.Reasoning, item.MaxOutput, item.Described = p.ContextWindow, hasThinking(p), p.MaxOutput, true
		}
		// What the service says of its own model wins over the table.
		if m.ContextWindow > 0 && validContext(m.ContextWindow) {
			item.ContextWindow, item.Described = m.ContextWindow, true
		}
		if m.Effort != nil {
			item.Reasoning, item.Described = len(m.Effort.SupportedLevels) > 0, true
		}
		out = append(out, item)
	}
	return out, nil
}
