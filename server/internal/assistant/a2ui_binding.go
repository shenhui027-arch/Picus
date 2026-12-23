package assistant

import (
	"encoding/json"
	"fmt"
	"reflect"

	"picus/internal/agent"
	"picus/internal/genui"
)

// Frozen is server-only. Reapply the saved transform on replay, including
// selections and reports. Materialized also reads pre-derivation presentations.
type uiBindings struct {
	Bindings     map[string]genui.Binding              `json:"bindings,omitempty"`
	Operations   map[string]json.RawMessage            `json:"operations,omitempty"`
	Materialized map[string]map[string]json.RawMessage `json:"materialized,omitempty"`
	Frozen       map[string]genui.Dataset              `json:"source_datasets,omitempty"`
}

func bindFields(c map[string]json.RawMessage, d genui.Dataset) (map[string]json.RawMessage, genui.Binding, error) {
	var b genui.Binding
	for _, k := range []string{"query", "items", "rows", "columns", "value", "max", "limit", "points", "links", "values", "data", "range", "legend", "denominator", "window"} {
		if _, ok := c[k]; ok {
			return nil, b, fmt.Errorf("source 与 %s 不能同时使用。请保留 source，删除 %s，数据与条数由证据确定", k, k)
		}
	}
	var name, kind, metric, aggregate string
	_ = json.Unmarshal(c["component"], &name)
	_ = json.Unmarshal(c["kind"], &kind)
	if raw, ok := c["metric"]; ok && (json.Unmarshal(raw, &metric) != nil || metric != d.Metric) {
		return nil, b, fmt.Errorf("metric 与证据不匹配")
	}
	if raw, ok := c["aggregate"]; ok && (json.Unmarshal(raw, &aggregate) != nil || aggregate == "") {
		return nil, b, fmt.Errorf("aggregate 必须是有效的聚合方式")
	}
	var filter map[string]string
	if raw, ok := c["filter"]; ok {
		var fields map[string]any
		if json.Unmarshal(raw, &fields) != nil || len(fields) == 0 {
			return nil, b, fmt.Errorf("filter 需要非空的维度和值")
		}
		filter = make(map[string]string, len(fields))
		for key, v := range fields {
			value, ok := v.(string)
			if !ok {
				return nil, b, fmt.Errorf("filter 只支持精确的字符串匹配")
			}
			filter[key] = value
		}
	}
	props, b, err := d.Bind(name, kind, aggregate, filter)
	if err != nil {
		return nil, b, err
	}
	// A supplied unit can only confirm the server's final display unit. Never
	// use it to infer a missing unit, rescale a value or change an aggregate.
	if raw, ok := c["unit"]; ok {
		if d.Unit == "" {
			return nil, b, fmt.Errorf("证据未提供单位，请省略 unit，不要根据查询名或标题推断单位")
		}
		var unit string
		if json.Unmarshal(raw, &unit) != nil || unit == "" || unit != d.Unit || unit != props["unit"] {
			return nil, b, fmt.Errorf("unit 与证据的展示单位不一致或无法核验，请省略 unit")
		}
	}
	fields := make(map[string]json.RawMessage, len(props))
	for k, v := range props {
		field, err := json.Marshal(v)
		if err != nil {
			return nil, b, err
		}
		fields[k] = field
	}
	return fields, b, nil
}

func (b *uiBindings) resolve(c map[string]json.RawMessage, step agent.Step, id, name string) error {
	var kind, metric string
	_ = json.Unmarshal(c["kind"], &kind)
	if raw, ok := c["metric"]; ok && (json.Unmarshal(raw, &metric) != nil || metric == "") {
		return fmt.Errorf("metric 必须是有效的数据列名")
	}
	binding := genui.Binding{Ref: step.Ref, Tool: step.Name}
	if name == "OpsView" {
		op, err := operationData(kind, step)
		if err != nil {
			return err
		}
		if b.Operations == nil {
			b.Operations = map[string]json.RawMessage{}
		}
		b.Operations[id] = op
	} else {
		d, err := boundData(step, metric, c)
		if err != nil {
			return err
		}
		fields, verified, err := bindFields(c, d)
		if err != nil {
			return err
		}
		binding = verified
		if b.Materialized == nil {
			b.Materialized = map[string]map[string]json.RawMessage{}
			b.Frozen = map[string]genui.Dataset{}
		}
		b.Frozen[d.Ref+"/"+d.Metric] = d
		b.Materialized[id] = fields
	}
	b.Bindings[id] = binding
	return nil
}

func applyBoundFields(part, props map[string]json.RawMessage) {
	for _, key := range []string{"source", "metric", "filter", "aggregate", "unit"} {
		delete(part, key)
	}
	for key, value := range props {
		part[key] = value
	}
}

// Both live and saved responses use exactly the same frozen rows. Never
// substitute a new query when the source is missing, stale or mismatched.
func (b uiBindings) expand(raw json.RawMessage) (json.RawMessage, error) {
	if len(b.Materialized) == 0 && len(b.Frozen) == 0 && len(b.Bindings) == 0 {
		return raw, nil
	}
	var parts []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, part := range parts {
		var id, ref string
		_ = json.Unmarshal(part["id"], &id)
		props, ok := b.Materialized[id]
		original := b.Bindings[id]
		if original.Origin != "" {
			dataset, exists := b.Frozen[original.Ref+"/"+original.Metric]
			if !exists {
				return nil, fmt.Errorf("缺少原始证据数据集")
			}
			fields, binding, err := bindFields(part, dataset)
			if err != nil || !reflect.DeepEqual(binding, original) {
				return nil, fmt.Errorf("组件与原始证据、单位或计算方式不一致")
			}
			props, ok = fields, true
		}
		if !ok {
			continue
		}
		if seen[id] || json.Unmarshal(part["source"], &ref) != nil || ref == "" || ref != original.Ref {
			return nil, fmt.Errorf("缺少匹配的证据快照")
		}
		applyBoundFields(part, props)
		seen[id] = true
	}
	if len(seen) != len(b.Bindings)-len(b.Operations) {
		return nil, fmt.Errorf("证据组件不匹配")
	}
	return json.Marshal(parts)
}

func bindDisplay(raw json.RawMessage, steps []agent.Step) (showUIArgs, []string) {
	var envelope map[string]json.RawMessage
	var parts []map[string]json.RawMessage
	if len(raw) > genui.MaxBytes || json.Unmarshal(raw, &envelope) != nil || json.Unmarshal(envelope["components"], &parts) != nil || len(parts) > genui.MaxComponents {
		return checkShowUI(raw)
	}
	var bound uiBindings
	sources := map[string]bool{}
	for i, c := range parts {
		if _, has := c["source"]; !has {
			continue
		}
		var id, ref, name string
		_ = json.Unmarshal(c["id"], &id)
		_ = json.Unmarshal(c["component"], &name)
		_ = json.Unmarshal(c["source"], &ref)
		sources[ref] = true
		if len(sources) > 4 || len(bound.Bindings) >= 8 {
			return showUIArgs{}, []string{"最多绑定 8 个组件、4 个不同的证据"}
		}
		if bound.Bindings == nil {
			bound.Bindings = map[string]genui.Binding{}
		}
		if _, dup := bound.Bindings[id]; dup || genui.CheckID("id", id) != nil {
			return showUIArgs{}, []string{fmt.Sprintf("components[%d].id 无效或重复", i)}
		}
		var found *agent.Step
		for j := range steps {
			if steps[j].Ref != ref || !steps[j].Citable() {
				continue
			}
			if found != nil {
				return showUIArgs{}, []string{"同一证据号对应多条记录"}
			}
			found = &steps[j]
		}
		if found == nil || found.ResultContent() == "" || found.Name == showUITool {
			return showUIArgs{}, []string{fmt.Sprintf("components[%d].source 必须引用本轮成功且有数据的工具证据", i)}
		}
		if err := bound.resolve(c, *found, id, name); err != nil {
			return showUIArgs{}, []string{fmt.Sprintf("components[%d].source: %v", i, err)}
		}
		if fields := bound.Materialized[id]; fields != nil {
			applyBoundFields(c, fields)
		}
	}
	if len(bound.Materialized) > 0 {
		expanded, err := json.Marshal(parts)
		if err != nil {
			return showUIArgs{}, []string{err.Error()}
		}
		envelope["components"] = expanded
		raw, err = json.Marshal(envelope)
		if err != nil {
			return showUIArgs{}, []string{err.Error()}
		}
	}
	args, problems := checkShowUI(raw)
	args.bound = bound
	return args, problems
}
