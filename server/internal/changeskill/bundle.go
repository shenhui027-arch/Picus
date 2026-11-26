package changeskill

import (
	"time"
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
	// TODO(codex): implement as documented above.
	return nil, nil
}

// Digest is the content digest of a package: "sha256:" + hex of SHA-256 over the files sorted by
// path, each as path, NUL, decimal length, NUL, content. Identical for identical content whatever
// the map order; any byte of any file, or a file added or removed, changes it.
func Digest(files map[string][]byte) string {
	// TODO(codex): implement as documented above.
	return ""
}

// textFiles converts a package for the files jsonb column and the API (all files are UTF-8 text).
func textFiles(files map[string][]byte) map[string]string {
	// TODO(codex): copy each file as a string.
	return nil
}
