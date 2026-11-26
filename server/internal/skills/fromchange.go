package skills

import (
	"context"
	"errors"

	"picus/internal/auth"
)

// Skills distilled from a change record (internal/changeskill) are installed into the user
// directory when an admin publishes them. Their SKILL.md carries metaChangeRevision; the library
// shows them as "来自变更" and links to the revision. The directory copy is for reading only: what
// a change skill runs (PR 3) is the frozen revision in the database, never this copy.
const metaChangeRevision = "picus-change-revision"

// ErrNotFromChange means a skill of the name exists and was not installed from a change.
var ErrNotFromChange = errors.New("skill exists and is not from a change")

// ChangeRevision is the change skill revision id the skill was installed from, 0 for any other
// skill (metadata picus-change-revision, a positive decimal integer; anything else is 0).
func (m Meta) ChangeRevision() int64 {
	// TODO(codex): strconv.ParseInt(m.Metadata[metaChangeRevision], 10, 64), 0 unless > 0.
	return 0
}

// CheckPackage runs the shared checker on a package given as files (slash paths, SKILL.md
// included), as an upload would be checked. Used by changeskill before a draft is saved.
func (m *Module) CheckPackage(name string, files map[string][]byte) []Finding {
	// TODO(codex): m.checker.Check(name, files[skillFile], the other paths sorted, read from the map
	// (missing -> os.ErrNotExist)). Return the findings; nil SKILL.md gives skill-md-missing.
	return nil
}

// InstallFromChange writes a published change skill into the write directory, like upload does
// (stage under incomingDir, write each file with the archive.go helpers, checker must pass, place
// with replace). An existing skill of the name is replaced only when its Meta.ChangeRevision() > 0;
// otherwise, or when the name is built in or in another user directory, ErrNotFromChange.
// Holds writeMu; audits "skills.install_from_change" with {"revision": id}; reloads.
func (m *Module) InstallFromChange(ctx context.Context, actor auth.User, name string, files map[string][]byte) error {
	// TODO(codex): implement as documented above. No scripts/ and no tools.yaml are accepted here
	// (return an *invalidError with a finding when present): a change skill has no tools.
	return nil
}
