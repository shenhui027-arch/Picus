package alertrules

import (
	"context"

	"picus/internal/catalog"
)

// fileContent is the rule file the file delivery offers: the enabled custom rules, or an empty file.
func fileContent() ([]byte, error) {
	unlock := catalog.Lock(Dir)
	value := activeRules.Load()
	unlock()
	if value != nil {
		return value.content, nil
	}
	return render(nil)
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
func (s *Service) ManagedContent(context.Context) ([]byte, error) { return fileContent() }

// OnFileChange registers what runs after the custom rules were saved for file delivery.
func (s *Service) OnFileChange(fn func()) { s.fileChanged.Store(&fn) }

func (s *Service) notifyFileChange() {
	if fn := s.fileChanged.Load(); fn != nil {
		(*fn)()
	}
}
