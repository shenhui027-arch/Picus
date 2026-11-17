package llm

import (
	"fmt"
	"log/slog"

	"picus/internal/llm/catalog"
)

// NewDirect builds the client of a model that is not configured in the database, for the command
// line: the service of a preset (Presets; baseURL, when set, replaces its address) and a key the
// caller read itself. The catalog describes the model as it would one configured in the console.
func NewDirect(preset, baseURL, modelID, key string, log *slog.Logger) (Client, catalog.Profile, error) {
	for _, p := range Presets {
		if p.Key != preset {
			continue
		}
		if baseURL == "" {
			baseURL = p.BaseURL
		}
		if baseURL == "" && p.Kind != KindAnthropic {
			return nil, catalog.Profile{}, fmt.Errorf("服务 %q 需要指定地址", preset)
		}
		profile := catalog.Resolve(p.Kind, baseURL, modelID, catalog.Overrides{})
		return newClient(p.Kind, baseURL, modelID, key, profile, log), profile, nil
	}
	return nil, catalog.Profile{}, fmt.Errorf("没有名为 %q 的服务预设", preset)
}
