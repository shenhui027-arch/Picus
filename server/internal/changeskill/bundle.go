package changeskill

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Files of a rendered package. There is never a scripts/ or tools.yaml: a change skill carries
// no executable content of its own (Render refuses; TestRenderHasNoScripts).
const (
	FileSkill      = "SKILL.md"
	FileChange     = "change.yaml"
	FileParams     = "params.yaml"
	FileProvenance = "references/provenance.json"
)

// Metadata keys of SKILL.md a change skill carries, read by the skill library to show "来自变更".
const (
	MetaCategory       = "变更"
	MetaChangeRevision = "picus-change-revision" // the change_skill_revisions id
	MetaChangeSource   = "picus-change-source"   // "change:<id>" of the source change record
)

// Provenance is references/provenance.json: where the skill came from, by ids only. No device
// names, commands, paths or replay content.
type Provenance struct {
	RevisionID     int64     `json:"revision_id"`
	Revision       int       `json:"revision"`
	SourceChangeID int64     `json:"source_change_id"`
	SourceOutcome  string    `json:"source_outcome"`
	SourceClosedAt time.Time `json:"source_closed_at"`
	Model          string    `json:"model"`
	// Steps maps a plan step id to its evidence event ids.
	Steps map[string][]int64 `json:"steps"`
	// Gaps are the capture gap reasons of the change, with counts.
	Gaps map[string]int `json:"gaps"`
	// OpenQuestions the reviewer accepted with the plan.
	OpenQuestions []string `json:"open_questions"`
}

// Render produces the package of a validated plan. Deterministic: the same plan and provenance
// always give byte-identical files (map keys sorted, no timestamps other than SourceClosedAt in
// UTC RFC 3339), so the digest only changes when the content does.
//
//   - SKILL.md: front matter name = plan.Name, description, compatibility "<component>" (the
//     version pairs are in params.yaml), metadata title, category MetaCategory, MetaChangeRevision,
//     MetaChangeSource. Body sections: 适用范围 (component, kind, version pairs, roles), 步骤
//     (numbered, one line per step: role, phase, action id or "人工", probes), 风险, 人工处置, 待确认
//     (open questions), and links to change.yaml, params.yaml and references/provenance.json.
//   - change.yaml: version 1; roles; steps (id, phase, role, title, action, params, probes, manual,
//     depends_on, executable); rollback in order. YAML via gopkg.in/yaml.v3.
//   - params.yaml: params and version_pairs.
//   - references/provenance.json: prov, indented two spaces.
//
// The result must pass the shared skill checker (Library.CheckPackage) without errors; Render
// itself only fails when plan.Name is not a valid skill name.
func Render(plan Plan, prov Provenance) (map[string][]byte, error) {
	if !validSkillName(plan.Name) {
		return nil, fmt.Errorf("技能名称无效")
	}
	front, err := yaml.Marshal(map[string]any{
		"name": plan.Name, "description": plan.Description, "compatibility": plan.Component,
		"metadata": map[string]string{
			"title": plan.Title, "category": MetaCategory,
			MetaChangeRevision: strconv.FormatInt(prov.RevisionID, 10), MetaChangeSource: fmt.Sprintf("change:%d", prov.SourceChangeID),
		},
	})
	if err != nil {
		return nil, err
	}
	var md strings.Builder
	fmt.Fprintf(&md, "---\n%s---\n\n%s\n\n## 适用范围\n\n- 组件：%s\n- 类型：%s\n", front, plan.Summary, plan.Component, plan.Kind)
	for _, pair := range plan.VersionPairs {
		fmt.Fprintf(&md, "- 版本：%s → %s\n", pair.From, pair.To)
	}
	for _, role := range plan.Roles {
		fmt.Fprintf(&md, "- 角色：%s（最少 %d 个节点，顺序 %d）\n", role.Name, role.MinNodes, role.Order)
	}
	md.WriteString("\n## 步骤\n\n")
	steps := make([]map[string]any, 0, len(plan.Steps))
	for i, s := range plan.Steps {
		description := s.Action
		if len(s.Probes) > 0 {
			description = strings.Join(s.Probes, "、")
		} else if s.Manual != "" {
			description = "人工"
		}
		fmt.Fprintf(&md, "%d. %s · %s · %s · %s\n", i+1, s.Role, s.Phase, description, s.Title)
		line := map[string]any{"id": s.ID, "phase": s.Phase, "role": s.Role, "title": s.Title, "executable": s.Executable}
		addStepFields(line, s.Action, s.Params, s.Manual)
		if len(s.Probes) > 0 {
			line["probes"] = s.Probes
		}
		if len(s.DependsOn) > 0 {
			line["depends_on"] = s.DependsOn
		}
		steps = append(steps, line)
	}
	for _, section := range []struct {
		name  string
		items []string
	}{{"风险", plan.Risks}, {"人工处置", plan.Manual}, {"待确认", plan.OpenQuestions}} {
		fmt.Fprintf(&md, "\n## %s\n\n", section.name)
		for _, item := range section.items {
			fmt.Fprintf(&md, "- %s\n", item)
		}
	}
	md.WriteString("\n## 附件\n\n- [变更计划](change.yaml)\n- [参数与版本](params.yaml)\n- [来源](references/provenance.json)\n")
	rollback := make([]map[string]any, 0, len(plan.Rollback))
	for _, r := range plan.Rollback {
		line := map[string]any{"for_step": r.ForStep}
		addStepFields(line, r.Action, r.Params, r.Manual)
		if r.None != "" {
			line["none"] = r.None
		}
		rollback = append(rollback, line)
	}
	change, err := yaml.Marshal(map[string]any{"version": 1, "roles": plan.Roles, "steps": steps, "rollback": rollback})
	if err != nil {
		return nil, err
	}
	paramRows := make([]map[string]any, 0, len(plan.Params))
	for _, p := range plan.Params {
		row := map[string]any{"name": p.Name, "kind": p.Kind, "required": p.Required}
		if len(p.Values) > 0 {
			row["values"] = p.Values
		}
		if p.Min != nil {
			row["min"] = *p.Min
		}
		if p.Max != nil {
			row["max"] = *p.Max
		}
		if p.Default != "" {
			row["default"] = p.Default
		}
		paramRows = append(paramRows, row)
	}
	params, err := yaml.Marshal(map[string]any{"params": paramRows, "version_pairs": plan.VersionPairs})
	if err != nil {
		return nil, err
	}
	prov.SourceClosedAt = prov.SourceClosedAt.UTC()
	provenance, err := json.MarshalIndent(prov, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string][]byte{FileSkill: []byte(md.String()), FileChange: change, FileParams: params, FileProvenance: provenance}, nil
}

func addStepFields(dst map[string]any, action string, params map[string]string, manual string) {
	if action != "" {
		dst["action"] = action
	}
	if len(params) > 0 {
		dst["params"] = params
	}
	if manual != "" {
		dst["manual"] = manual
	}
}

// Digest hashes the paths and bytes of a package in path order.
func Digest(files map[string][]byte) string {
	h := sha256.New()
	for _, path := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(h, "%s\x00%d\x00", path, len(files[path]))
		h.Write(files[path])
	}
	return fmt.Sprintf("sha256:%x", h.Sum(nil))
}

func textFiles(files map[string][]byte) map[string]string {
	out := make(map[string]string, len(files))
	for path, data := range files {
		out[path] = string(data)
	}
	return out
}
