package config

import (
	"errors"
	"path"
	"strings"
)

// The native systemd unit supplies only its installation root. The administrator
// configures the HTTP bind address in the same place as a Compose installation.
func configureNative(c *Config, home string) error {
	if home == "" {
		return nil
	}
	if !path.IsAbs(home) || home == "/" || path.Clean(home) != home {
		return errors.New("PICUS_NATIVE_HOME 应为 / 以外的规范绝对路径")
	}
	if c.Deploy.Observability.Bundled || c.Deploy.DataDir != "" {
		return errors.New("原生部署要求 deploy.observability.bundled 为 false 且 deploy.data_dir 为空")
	}
	if c.Database.Password == "@DB_PASSWORD@" {
		return errors.New("请先配置外部 PostgreSQL 的 database.password")
	}
	c.Listen = c.Deploy.Ports.HTTP
	if !strings.Contains(c.Listen, ":") {
		c.Listen = ":" + c.Listen
	}
	c.DataDir = path.Join(home, "data")
	c.EdgeDir = path.Join(home, "lib", "edge")
	return nil
}
