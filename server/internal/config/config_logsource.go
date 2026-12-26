package config

import (
	"regexp"
	"strings"
)

// LogStoreSource configures a read-only Elasticsearch or OpenSearch log evidence source.
type LogStoreSource struct {
	URL         string         `yaml:"url"`
	Environment string         `yaml:"environment"`
	Indices     []string       `yaml:"indices"`
	Fields      LogFieldConfig `yaml:"fields"`
}

// LogSourceConfig holds the engine, environment binding, allowed indices, and field mapping of a
// read-only Elasticsearch or OpenSearch log source.
type LogSourceConfig struct {
	Engine      string         `json:"engine,omitempty" yaml:"engine"`
	Environment string         `json:"environment,omitempty" yaml:"environment"`
	Indices     []string       `json:"indices,omitempty" yaml:"indices"`
	Fields      LogFieldConfig `json:"fields,omitempty" yaml:"fields"`
}

// LogFieldConfig maps logical log fields to ECS-compatible document field names.
type LogFieldConfig struct {
	Timestamp   string `json:"timestamp,omitempty" yaml:"timestamp"`
	Service     string `json:"service,omitempty" yaml:"service"`
	Level       string `json:"level,omitempty" yaml:"level"`
	TraceID     string `json:"trace_id,omitempty" yaml:"trace_id"`
	Message     string `json:"message,omitempty" yaml:"message"`
	Host        string `json:"host,omitempty" yaml:"host"`
	Environment string `json:"environment,omitempty" yaml:"environment"`
}

// DefaultLogFieldConfig returns the ECS default field names.
func DefaultLogFieldConfig() LogFieldConfig {
	return LogFieldConfig{
		Timestamp:   "@timestamp",
		Service:     "service.name",
		Level:       "log.level",
		TraceID:     "trace.id",
		Message:     "message",
		Host:        "host.name",
		Environment: "service.environment",
	}
}

// EffectiveFields fills omitted field overrides with ECS defaults.
func (c LogSourceConfig) EffectiveFields() LogFieldConfig {
	d := DefaultLogFieldConfig()
	f := c.Fields
	if f.Timestamp == "" {
		f.Timestamp = d.Timestamp
	}
	if f.Service == "" {
		f.Service = d.Service
	}
	if f.Level == "" {
		f.Level = d.Level
	}
	if f.TraceID == "" {
		f.TraceID = d.TraceID
	}
	if f.Message == "" {
		f.Message = d.Message
	}
	if f.Host == "" {
		f.Host = d.Host
	}
	if f.Environment == "" {
		f.Environment = d.Environment
	}
	return f
}

var (
	logFieldNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_@][a-zA-Z0-9_@.-]{0,127}$`)
	logEnvNamePattern   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)
	logIndexPatternRe   = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.*:@-]{0,254}$`)
)

// ValidLogFieldName reports whether name is a safe Elasticsearch/OpenSearch document field path.
func ValidLogFieldName(name string) bool {
	return logFieldNamePattern.MatchString(name) && !strings.Contains(name, "..") && !strings.HasSuffix(name, ".")
}

// ValidLogEnvironment reports whether env is a valid environment identifier (empty is valid when unbound).
func ValidLogEnvironment(env string) bool {
	return env == "" || logEnvNamePattern.MatchString(env)
}

// ValidLogIndexPattern reports whether pattern is a safe allowlist index pattern or data stream name.
// It rejects bare wildcards ("*", "**", "*:*"), "_all", leading punctuation, and path traversal.
func ValidLogIndexPattern(pattern string) bool {
	if pattern == "" || pattern == "_all" || strings.Contains(pattern, "..") {
		return false
	}
	if !logIndexPatternRe.MatchString(pattern) {
		return false
	}
	return strings.Trim(pattern, "*.") != ""
}

func (c *Config) checkLogStore(prefix string, src *LogStoreSource, bad func(string, ...any)) {
	src.Environment = strings.TrimSpace(src.Environment)
	if !ValidLogEnvironment(src.Environment) {
		bad("%s.environment 包含非法字符：%q", prefix, src.Environment)
	}
	seen := make(map[string]bool, len(src.Indices))
	for i, idx := range src.Indices {
		idx = strings.TrimSpace(idx)
		src.Indices[i] = idx
		if !ValidLogIndexPattern(idx) || seen[idx] {
			bad("%s.indices[%d] 不是有效的索引模式或重复：%q", prefix, i, idx)
		}
		seen[idx] = true
	}
	for name, value := range map[string]*string{
		"timestamp":   &src.Fields.Timestamp,
		"service":     &src.Fields.Service,
		"level":       &src.Fields.Level,
		"trace_id":    &src.Fields.TraceID,
		"message":     &src.Fields.Message,
		"host":        &src.Fields.Host,
		"environment": &src.Fields.Environment,
	} {
		*value = strings.TrimSpace(*value)
		if *value != "" && !ValidLogFieldName(*value) {
			bad("%s.fields.%s 不是有效的字段名：%q", prefix, name, *value)
		}
	}
}
