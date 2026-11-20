package config

import "path"

// Catalog locates the site catalog directory (catalog.d). Product knowledge — component recognition,
// metric dialects, SNMP vendor profiles, host check thresholds, resident tools, fusion rule patterns —
// is a built-in catalog; a site adds to it with YAML files under <dir>/<category>/, never in this file.
type Catalog struct {
	Dir string `yaml:"dir"` // absolute path; the platform container mounts the installation's catalog.d here
}

func (c Catalog) check(bad func(string, ...any)) {
	if !path.IsAbs(c.Dir) {
		bad("catalog.dir 应为非空的绝对路径：%q", c.Dir)
	}
}
