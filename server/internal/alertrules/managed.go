package alertrules

import (
	"context"

	"picus/internal/catalog"
)

// fileContent is the rule file the file delivery offers, with both managed groups.
func (s *Service) fileContent(ctx context.Context) ([]byte, error) {
	unlock := catalog.Lock(Dir)
	value := activeRules.Load()
	unlock()
	group, _, _, err := s.anomalyGroup(ctx)
	if err != nil {
		return nil, err
	}
	return renderFile(expectedRuleGroup(value), group)
}

// ManagedReady says whether the rule file can be written to an external Prometheus through an Edge:
// only when Prometheus loads it from a file (not the bundled one, not a ruler).
func (s *Service) ManagedReady(ctx context.Context) (code, message string) {
	if s.delivery(ctx).Mode != "file" {
		return "not_file_mode", "只有用规则文件加载的外接 Prometheus 才能经 Edge 下发"
	}
	return "", ""
}

// ManagedContent is the rule file an Edge writes as picus-custom.yml.
func (s *Service) ManagedContent(ctx context.Context) ([]byte, error) { return s.fileContent(ctx) }
