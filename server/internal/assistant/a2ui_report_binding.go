package assistant

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"picus/internal/genui"
)

// Report links need equality, not the original label sets, filters or queries.
func reportSeriesIdentity(labels map[string]string) string {
	for _, field := range []string{"cluster", "cluster_id", "k8s_cluster_name", "service_instance_id", "pod_uid", "device_id"} {
		if strings.TrimSpace(labels[field]) != "" {
			scope := maps.Clone(labels)
			delete(scope, "__name__")
			wire, _ := json.Marshal(scope)
			return fmt.Sprintf("%x", sha256.Sum256(wire))
		}
	}
	return ""
}

func reportBinding(b genui.Binding, c, data map[string]any) map[string]any {
	out := map[string]any{"tool": b.Tool, "ref": b.Ref}
	if b.DatasourceID != "" {
		out["datasource_id"] = b.DatasourceID
	}
	if b.Origin != "" {
		out["origin"] = b.Origin
	}
	if b.Metric != "" {
		out["metric"], out["inputs"] = b.Metric, b.Inputs
	}
	if len(b.Filter) > 0 {
		out["filtered"] = true
	}
	if b.Unit != "" {
		out["unit"] = b.Unit
	}
	if b.Aggregate != "" {
		out["aggregate"] = b.Aggregate
	}
	if b.Denominator != nil {
		out["denominator"] = *b.Denominator
	}
	if b.Start > 0 && b.End >= b.Start {
		out["start"], out["end"] = b.Start, b.End
	}
	if len(b.RowKeys) == 0 {
		return out
	}
	keys := make([]string, len(b.RowKeys))
	for i, key := range b.RowKeys {
		if key == "" {
			return out
		}
		keys[i] = fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	}
	// BarList sorts and limits its source. Use the same validated, unique labels
	// to associate the saved rows with the displayed order, including ties.
	if c["component"] == "BarList" {
		items, _ := c["items"].([]any)
		if len(keys) != len(items) {
			return out
		}
		byLabel := make(map[string]string, len(items))
		for i, item := range items {
			row, _ := item.(map[string]any)
			label, _ := row["label"].(string)
			if label == "" || byLabel[label] != "" {
				return out
			}
			byLabel[label] = keys[i]
		}
		values, _ := data["categories"].([]figureValue)
		if len(values) == 0 {
			return out
		}
		keys = make([]string, len(values))
		for i, value := range values {
			keys[i] = byLabel[value.Label]
			if keys[i] == "" {
				return out
			}
		}
	} else {
		n := 0
		switch c["component"] {
		case "Stat":
			n = 1
		case "Table", "KeyValue", "OpsView":
			rows, _ := data["rows"].([]map[string]any)
			n = len(rows)
		case "Chart":
			for _, key := range []string{"items", "links", "points"} {
				if values, ok := c[key].([]any); ok {
					n = len(values)
				}
			}
			if c["value"] != nil {
				n = 1
			}
		}
		if len(keys) != n {
			return out
		}
	}
	out["row_keys"] = keys
	return out
}
