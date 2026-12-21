package assistant

import (
	"encoding/json"
	"fmt"

	"picus/internal/agent"
	"picus/internal/genui"
)

// Materialized stores only generated properties for replay. Audit arguments
// remain as submitted, with the reference, never copied values from the model.
type uiBindings struct {
	Bindings     map[string]genui.Binding              `json:"bindings,omitempty"`
	Operations   map[string]json.RawMessage            `json:"operations,omitempty"`
	Materialized map[string]map[string]json.RawMessage `json:"materialized,omitempty"`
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
		for _, k := range []string{"query", "items", "rows", "columns", "unit", "value", "max", "limit", "points", "links", "values", "data"} {
			if _, ok := c[k]; ok {
				return fmt.Errorf("source 与 %s 不能同时使用", k)
			}
		}
		d, err := boundData(step, metric, c)
		if err != nil {
			return err
		}
		props, keys, err := d.Project(name, kind)
		if err != nil {
			return err
		}
		binding.Metric, binding.RowKeys = d.Metric, keys
		if b.Materialized == nil {
			b.Materialized = map[string]map[string]json.RawMessage{}
		}
		fields := map[string]json.RawMessage{}
		for k, v := range props {
			field, err := json.Marshal(v)
			if err != nil {
				return err
			}
			fields[k] = field
		}
		b.Materialized[id] = fields
	}
	b.Bindings[id] = binding
	return nil
}

// Both live and saved responses use exactly the same frozen rows. Never
// substitute a new query when the source is missing, stale or mismatched.
func (b uiBindings) expand(raw json.RawMessage) (json.RawMessage, error) {
	if len(b.Materialized) == 0 {
		return raw, nil
	}
	var parts []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil, err
	}
	count := 0
	for _, part := range parts {
		var id, ref string
		_ = json.Unmarshal(part["id"], &id)
		props, ok := b.Materialized[id]
		if !ok {
			continue
		}
		if json.Unmarshal(part["source"], &ref) != nil || ref == "" || ref != b.Bindings[id].Ref {
			return nil, fmt.Errorf("缺少匹配的证据快照")
		}
		delete(part, "source")
		delete(part, "metric")
		for key, v := range props {
			part[key] = v
		}
		count++
	}
	if count != len(b.Materialized) {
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
	}
	if len(bound.Materialized) > 0 {
		expanded, err := bound.expand(envelope["components"])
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
