package skills

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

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
	id, err := strconv.ParseInt(m.Metadata[metaChangeRevision], 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// CheckPackage runs the shared checker on a package given as files (slash paths, SKILL.md included).
func (m *Module) CheckPackage(name string, files map[string][]byte) []Finding {
	_, findings := m.checkChangePackage(name, files)
	return findings
}

func (m *Module) checkChangePackage(name string, files map[string][]byte) (Package, []Finding) {
	paths := slices.Sorted(maps.Keys(files))
	paths = slices.DeleteFunc(paths, func(path string) bool { return path == skillFile })
	return m.checker.Check(name, files[skillFile], paths, func(path string) ([]byte, error) {
		data, ok := files[path]
		if !ok {
			return nil, os.ErrNotExist
		}
		return data, nil
	})
}

// InstallFromChange places a rendered change skill in the user skill directory.
func (m *Module) InstallFromChange(ctx context.Context, actor auth.User, name string, files map[string][]byte) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	dir := m.writeDir()
	if dir == "" {
		return errNoUserDir
	}
	for _, file := range slices.Sorted(maps.Keys(files)) {
		lower := strings.ToLower(file)
		if lower == "tools.yaml" || lower == "scripts" || strings.HasPrefix(lower, "scripts/") || !safeSkillZipPath(file) {
			return &invalidError{[]Finding{finding("zip-unsafe-path", file, "", 0, file)}}
		}
	}
	pkg, findings := m.checkChangePackage(name, files)
	if name == "" || hasErrors(findings) || pkg.Meta.ChangeRevision() == 0 || len(pkg.Meta.Tools()) != 0 {
		return &invalidError{findings}
	}
	for _, other := range m.dirs {
		if other.Source == SourceUser && filepath.Clean(other.Path) == filepath.Clean(dir) {
			continue
		}
		if taken, err := pathExists(filepath.Join(other.Path, name)); err != nil {
			return err
		} else if taken {
			return ErrNotFromChange
		}
	}
	dest := filepath.Join(dir, name)
	info, err := os.Lstat(dest)
	switch {
	case err == nil:
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return ErrNotFromChange
		}
		data, err := readAttachment(dest, skillFile, maxFileBytes)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return ErrNotFromChange
			}
			return err
		}
		meta, _, _, ok := parseSkill(data)
		if !ok || meta.ChangeRevision() == 0 {
			return ErrNotFromChange
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	staged, err := incomingDir(dir)
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	root, err := os.OpenRoot(staged)
	if err != nil {
		return err
	}
	for _, file := range slices.Sorted(maps.Keys(files)) {
		if err := writeSkillZipFile(root, file, files[file]); err != nil {
			return errors.Join(err, root.Close())
		}
	}
	if err := root.Close(); err != nil {
		return err
	}
	var previous string
	var placed bool
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := auth.AuditDetailIn(ctx, tx, actor.Username, "skills.install_from_change", "skill:"+name,
			map[string]any{"revision": pkg.Meta.ChangeRevision()}); err != nil {
			return err
		}
		if info != nil {
			var err error
			previous, err = moveToTrash(dest)
			if err != nil {
				return err
			}
		}
		if err := m.place(staged, name, false); err != nil {
			if errors.Is(err, errNameTaken) {
				return ErrNotFromChange
			}
			return err
		}
		placed = true
		return m.reload()
	})
	if err != nil {
		if placed {
			err = errors.Join(err, os.RemoveAll(dest))
		}
		if previous != "" {
			err = errors.Join(err, os.Rename(previous, dest))
		}
		if placed {
			err = errors.Join(err, m.reload())
		}
		return err
	}
	if previous != "" {
		if err := os.RemoveAll(previous); err != nil {
			m.log.Warn("remove replaced skill", "path", previous, "error", err)
		}
	}
	return nil
}
