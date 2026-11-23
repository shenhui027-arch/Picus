package skilltool

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Version is a component version as the Edge reports it, parsed by the component's own rules.
type Version struct {
	Raw    string            `json:"raw"`
	Traits map[string]string `json:"traits,omitempty"`
	Parts  []int             `json:"parts,omitempty"`
}

var (
	versionPrefix     = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)*`)
	dorisVersion      = regexp.MustCompile(`(?:^|[[:space:]])doris-([0-9]+(?:\.[0-9]+)+)`)
	versionConstraint = regexp.MustCompile(`^(>=|<=|>|<|=)([0-9]+(?:\.[0-9]+)*)$`)
)

// DetectedVersion parses the native version and keeps any independently detected traits.
func DetectedVersion(component, raw string, traits map[string]string) (Version, bool) {
	v := Version{Raw: raw, Traits: traits}
	value := strings.ToLower(strings.TrimSpace(raw))
	switch component {
	case "mysql":
		if traits["flavor"] == "mariadb" || strings.Contains(value, "mariadb") {
			value = strings.TrimPrefix(value, "5.5.5-")
		}
	case "tidb":
		if _, tail, ok := strings.Cut(value, "-tidb-v"); ok {
			value = tail
		} else if tail, ok := strings.CutPrefix(value, "v"); ok {
			value = tail
		} else {
			return v, false
		}
	case "doris":
		match := dorisVersion.FindStringSubmatch(value)
		if match == nil {
			return v, false
		}
		value = match[1]
	case "tidb-pd", "proxysql", "prometheus", "alertmanager", "grafana", "loki", "tempo", "otel-collector", "docker", "keepalived", "mysqlrouter", "orchestrator":
		value = strings.TrimPrefix(value, "v")
	case "rocketmq":
		switch value {
		case "407":
			value = "4.9.7"
		case "475":
			value = "5.3.1"
		default:
			value = strings.ReplaceAll(strings.TrimPrefix(value, "v"), "_", ".")
			if !strings.Contains(value, ".") {
				return v, false
			}
		}
	case "sqlserver", "oracle", "mongodb", "etcd", "redis", "kafka", "starrocks", "postgres", "zookeeper", "zookeeper-admin", "clickhouse", "nginx", "haproxy", "elasticsearch", "rabbitmq", "nacos", "eureka", "dolphinscheduler":
	default:
		return v, false
	}
	number := versionPrefix.FindString(value)
	if number == "" || strings.HasPrefix(value[len(number):], ".") ||
		(component == "redis" || component == "kafka") && number != value {
		return v, false
	}
	var err error
	v.Parts, err = versionParts(number)
	return v, err == nil
}

// VersionLabel formats the detected version and non-default traits for people and models.
func VersionLabel(component, raw string, traits map[string]string) string {
	label := raw
	if v, ok := DetectedVersion(component, raw, traits); ok {
		parts := make([]string, len(v.Parts))
		for i, part := range v.Parts {
			parts[i] = strconv.Itoa(part)
		}
		label = strings.Join(parts, ".")
	}
	var details []string
	for _, key := range slices.Sorted(maps.Keys(traits)) {
		value := traits[key]
		if value != "" && value != "none" && value != "standalone" && !(key == "flavor" && value == component) {
			details = append(details, value)
		}
	}
	if len(details) != 0 {
		if label == "" {
			label = "版本未知"
		}
		label += "（" + strings.Join(details, "，") + "）"
	}
	return label
}

func versionParts(value string) ([]int, error) {
	var parts []int
	for part := range strings.SplitSeq(value, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, fmt.Errorf("版本数字超出范围")
		}
		parts = append(parts, n)
	}
	return parts, nil
}

type constraint struct {
	op    string
	parts []int
}

func versionRanges(expr string) ([][]constraint, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, nil
	}
	var alternatives [][]constraint
	for alt := range strings.SplitSeq(expr, "||") {
		var group []constraint
		for word := range strings.FieldsSeq(alt) {
			match := versionConstraint.FindStringSubmatch(word)
			if match == nil {
				return nil, fmt.Errorf("版本条件须由比较符和数字版本组成")
			}
			parts, err := versionParts(match[2])
			if err != nil {
				return nil, err
			}
			group = append(group, constraint{match[1], parts})
		}
		if len(group) == 0 {
			return nil, fmt.Errorf("版本区间的备选条件不能为空")
		}
		alternatives = append(alternatives, group)
	}
	return alternatives, nil
}

// CheckVersions validates a range expression: constraints joined by spaces are ANDed, "||" separates
// alternatives; each constraint is an operator (>=, >, <=, <, =) and a dotted version. "" matches all.
func CheckVersions(expr string) error {
	_, err := versionRanges(expr)
	return err
}

func (v Version) Matches(expr string) bool {
	ranges, err := versionRanges(expr)
	if err != nil {
		return false
	}
	if len(ranges) == 0 {
		return true
	}
	if len(v.Parts) == 0 {
		return false
	}
	for _, group := range ranges {
		matches := true
		for _, c := range group {
			order := compareVersionParts(v.Parts, c.parts)
			switch c.op {
			case ">=":
				matches = order >= 0
			case ">":
				matches = order > 0
			case "<=":
				matches = order <= 0
			case "<":
				matches = order < 0
			case "=":
				matches = order == 0
			}
			if !matches {
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

// Missing parts compare as zero.
func compareVersionParts(a, b []int) int {
	for i := 0; i < max(len(a), len(b)); i++ {
		var left, right int
		if i < len(a) {
			left = a[i]
		}
		if i < len(b) {
			right = b[i]
		}
		if left < right {
			return -1
		}
		if left > right {
			return 1
		}
	}
	return 0
}
