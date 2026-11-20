package amconfig

import "context"

// ManagedReady says whether the generated configuration can be written to an external
// Alertmanager through an Edge.
func (s *Service) ManagedReady(ctx context.Context) (code, message string) {
	switch {
	case s.mode() != "external":
		return "not_external", "只有外接的 Alertmanager 才能经 Edge 下发"
	case s.cfg.Server.PublicURL == "":
		return "public_url_missing", "请先设置 Picus 的公开访问地址"
	case s.cfg.Security.AlertWebhookToken == "":
		return "webhook_token_missing", "请先设置 security.alert_webhook_token"
	}
	var imported bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM alertmanager_residual
		WHERE kind = 'import' AND status = 'applied' AND rolled_back_at IS NULL)`).Scan(&imported); err != nil {
		return "unavailable", "无法读取导入记录"
	}
	if !imported {
		return "import_required", "请先在「通知策略」导入这台 Alertmanager 现有的配置，预览并确认后才能接管"
	}
	return "", ""
}

// ManagedContent is the external configuration with the real webhook token, for an Edge to write
// as is. It holds secrets.
func (s *Service) ManagedContent(ctx context.Context) ([]byte, error) {
	in, err := s.generateInput(ctx, "external")
	if err != nil {
		return nil, err
	}
	in.Token = s.cfg.Security.AlertWebhookToken
	content, err := Generate(in)
	if err != nil {
		return nil, err
	}
	return []byte(generatedHeader + content), nil
}
