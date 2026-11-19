package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

var (
	errNotFound  = errors.New("skill not found")
	errNameTaken = errors.New("skill name taken")
	errReadonly  = errors.New("built-in skill is read-only")
	errNoUserDir = errors.New("no user skills directory")
)

// invalidError carries the findings of a skill that broke a rule of level error.
type invalidError struct{ findings []Finding }

func (*invalidError) Error() string { return "invalid skill" }

// existsError is an upload whose skill is already in the write directory.
type existsError struct {
	name     string
	findings []Finding
}

func (e *existsError) Error() string { return "skill already exists: " + e.name }

func (m *Module) writeDir() string {
	for _, dir := range m.dirs {
		if dir.Source == SourceUser {
			return dir.Path
		}
	}
	return ""
}

func trimInput(in Input) Input {
	in.Name = strings.TrimSpace(in.Name)
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	in.Category = strings.TrimSpace(in.Category)
	in.Instructions = strings.TrimSpace(in.Instructions)
	in.Tools = slices.Clone(in.Tools)
	for i, tool := range in.Tools {
		in.Tools[i] = strings.TrimSpace(tool)
	}
	return in
}

func incomingDir(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	staged, err := os.MkdirTemp(dir, ".incoming-")
	if err != nil {
		return "", err
	}
	if err := os.Chmod(staged, 0o755); err != nil {
		return "", errors.Join(err, os.RemoveAll(staged))
	}
	return staged, nil
}

func stageSkill(dir string, data []byte) (string, error) {
	if data == nil {
		return "", errors.New("cannot render SKILL.md")
	}
	staged, err := incomingDir(dir)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(staged, skillFile), data, 0o644); err != nil {
		return "", errors.Join(err, os.RemoveAll(staged))
	}
	return staged, nil
}

func moveToTrash(dir string) (string, error) {
	trash, err := os.MkdirTemp(filepath.Dir(dir), ".trash-")
	if err != nil {
		return "", err
	}
	if err := os.Remove(trash); err != nil {
		return "", err
	}
	if err := os.Rename(dir, trash); err != nil {
		return "", err
	}
	return trash, nil
}

// place moves a prepared directory into the write directory.
func (m *Module) place(staged, name string, replace bool) error {
	dest := filepath.Join(m.writeDir(), name)
	info, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return os.Rename(staged, dest)
	}
	if err != nil {
		return err
	}
	if !replace || !info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		return errNameTaken
	}
	trash, err := moveToTrash(dest)
	if err != nil {
		return err
	}
	if err := os.Rename(staged, dest); err != nil {
		return errors.Join(err, os.Rename(trash, dest))
	}
	// The new skill is in place; what is left of the old one is hidden from the loader.
	if err := os.RemoveAll(trash); err != nil {
		m.log.Warn("remove replaced skill", "path", trash, "error", err)
	}
	return nil
}

// elsewhere reports whether name is a skill of a user directory other than the write directory.
// It would stay in effect over whatever is written, so the name counts as taken.
func (m *Module) elsewhere(name string) bool {
	e, ok := m.snapshot().skills[name]
	return ok && e.source == SourceUser && filepath.Dir(e.path) != filepath.Clean(m.writeDir())
}

func pathExists(filename string) (bool, error) {
	_, err := os.Lstat(filename)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (m *Module) create(ctx context.Context, user auth.User, in Input) (string, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	dir := m.writeDir()
	if dir == "" {
		return "", errNoUserDir
	}
	in = trimInput(in)
	var meta Meta
	in.apply(&meta)
	meta.Name, meta.Description = in.Name, in.Description
	data := renderSkill(meta, in.Instructions)
	if _, findings := m.checker.Check(in.Name, data, nil, nil); hasErrors(findings) {
		return "", &invalidError{findings}
	}
	if m.elsewhere(in.Name) {
		return "", errNameTaken
	}
	staged, err := stageSkill(dir, data)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staged)
	if err := m.place(staged, in.Name, false); err != nil {
		return "", err
	}
	return in.Name, m.auditAndReload(ctx, user, "skills.create", in.Name)
}

func (m *Module) editable(name string) (entry, error) {
	if m.writeDir() == "" {
		return entry{}, errNoUserDir
	}
	e, ok := m.snapshot().skills[name]
	if !ok {
		return entry{}, errNotFound
	}
	if e.source != SourceUser {
		return entry{}, errReadonly
	}
	return e, nil
}

func (m *Module) update(ctx context.Context, user auth.User, name string, in Input) (string, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	e, err := m.editable(name)
	if err != nil {
		return "", err
	}
	oldData, err := os.ReadFile(filepath.Join(e.path, skillFile))
	if err != nil {
		return "", err
	}
	meta, _, problem, ok := parseSkill(oldData)
	if !ok {
		return "", fmt.Errorf("cannot edit %s: %s", e.path, problem)
	}
	in = trimInput(in)
	in.apply(&meta)
	meta.Name, meta.Description = in.Name, in.Description
	data := renderSkill(meta, in.Instructions)
	info, err := os.Stat(e.path)
	if err != nil {
		return "", err
	}
	files, err := listSkillFiles(e.path, info, maxPackageFiles-1)
	if err != nil {
		return "", err
	}
	if _, findings := m.checker.Check(in.Name, data, files, func(file string) ([]byte, error) {
		return readAttachment(e.path, file, maxToolsFileBytes)
	}); hasErrors(findings) {
		return "", &invalidError{findings}
	}
	dest := filepath.Join(filepath.Dir(e.path), in.Name)
	if in.Name != name {
		taken, err := pathExists(dest)
		if err != nil {
			return "", err
		}
		if other, ok := m.snapshot().skills[in.Name]; taken || ok && other.source == SourceUser {
			return "", errNameTaken
		}
	}
	if err := replaceSkillFile(e.path, data); err != nil {
		return "", err
	}
	if in.Name != name {
		if err := os.Rename(e.path, dest); err != nil {
			return "", errors.Join(err, replaceSkillFile(e.path, oldData))
		}
		err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			return renameState(ctx, tx, name, in.Name)
		})
		if err != nil {
			if restoreErr := os.Rename(dest, e.path); restoreErr != nil {
				return "", errors.Join(err, restoreErr)
			}
			return "", errors.Join(err, replaceSkillFile(e.path, oldData))
		}
	}
	return in.Name, m.auditAndReload(ctx, user, "skills.update", in.Name)
}

func replaceSkillFile(dir string, data []byte) error {
	f, err := os.CreateTemp(dir, ".incoming-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o644); err != nil {
		return errors.Join(err, f.Close())
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, skillFile))
}

func (m *Module) remove(ctx context.Context, user auth.User, name string) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	e, err := m.editable(name)
	if err != nil {
		return err
	}
	trash, err := moveToTrash(e.path)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// A restored built-in keeps the skill's state, but the deleted tools lose their decisions.
		if e.overrides {
			_, err := tx.Exec(ctx, `DELETE FROM skill_tool_state WHERE skill = $1 AND source = 'user'`, name)
			return err
		}
		return deleteState(ctx, tx, name)
	})
	if err != nil {
		return errors.Join(err, os.Rename(trash, e.path))
	}
	return errors.Join(os.RemoveAll(trash), m.auditAndReload(ctx, user, "skills.delete", name))
}

func (m *Module) copySkill(ctx context.Context, user auth.User, name string) (string, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	dir := m.writeDir()
	if dir == "" {
		return "", errNoUserDir
	}
	c := m.snapshot()
	e, ok := c.skills[name]
	if !ok {
		return "", errNotFound
	}
	var newName string
	for n := 1; ; n++ {
		suffix := "-copy"
		if n > 1 {
			suffix += "-" + strconv.Itoa(n)
		}
		stem := strings.TrimRight(name[:min(len(name), maxName-len(suffix))], "-")
		newName = stem + suffix
		if _, ok := c.skills[newName]; ok {
			continue
		}
		taken, err := pathExists(filepath.Join(dir, newName))
		if err != nil {
			return "", err
		}
		if !taken {
			break
		}
	}
	meta := e.Meta
	meta.Metadata = maps.Clone(meta.Metadata)
	if meta.Metadata == nil {
		meta.Metadata = make(map[string]string)
	}
	meta.Metadata[metaTitle] = meta.Title("") + "（副本）"
	meta.Name = newName
	data := renderSkill(meta, e.Body)
	staged, err := stageSkill(dir, data)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staged)
	info, err := os.Stat(e.path)
	if err != nil {
		return "", err
	}
	files, err := listSkillFiles(e.path, info, 0)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(e.path)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, file := range files {
		rel := filepath.FromSlash(file)
		if err := copyAttachment(root, rel, filepath.Join(staged, rel)); err != nil {
			return "", err
		}
	}
	if _, findings := m.checker.Check(newName, data, files, func(file string) ([]byte, error) {
		return readAttachment(staged, file, maxToolsFileBytes)
	}); hasErrors(findings) {
		return "", &invalidError{findings}
	}
	if err := m.place(staged, newName, false); err != nil {
		return "", err
	}
	return newName, m.auditAndReload(ctx, user, "skills.copy", newName)
}

func copyAttachment(root *os.Root, rel, dest string) error {
	src, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	dst, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}

func (m *Module) upload(ctx context.Context, user auth.User, data []byte, overwrite bool) (string, []Finding, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	dir := m.writeDir()
	if dir == "" {
		return "", nil, errNoUserDir
	}
	staged, err := incomingDir(dir)
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(staged)
	files, zipFindings, err := unpack(data, staged)
	if err != nil {
		return "", nil, err
	}
	if files == nil && len(zipFindings) != 0 {
		return "", nil, &invalidError{zipFindings}
	}
	skillData, err := os.ReadFile(filepath.Join(staged, skillFile))
	if errors.Is(err, os.ErrNotExist) {
		skillData = nil
	} else if err != nil {
		return "", nil, err
	}
	files = slices.DeleteFunc(files, func(file string) bool { return file == skillFile })
	meta, _, _, _ := parseSkill(skillData)
	name := meta.Name
	_, findings := m.checker.Check(name, skillData, files, func(file string) ([]byte, error) {
		return readAttachment(staged, file, maxToolsFileBytes)
	})
	if hasErrors(findings) {
		return "", nil, &invalidError{findings}
	}
	if len(zipFindings) != 0 {
		return "", nil, &invalidError{zipFindings}
	}
	old := m.snapshot().skills[name]
	if old.source == SourceBuiltin || old.overrides {
		findings = append(findings, finding("overrides-builtin", "", "", 0))
	}
	if findings == nil {
		findings = []Finding{}
	}
	if m.elsewhere(name) {
		return "", nil, errNameTaken
	}
	if !overwrite {
		taken, err := pathExists(filepath.Join(dir, name))
		if err != nil {
			return "", nil, err
		}
		if taken {
			return "", nil, &existsError{name, findings}
		}
	}
	if err := m.place(staged, name, overwrite); err != nil {
		return "", nil, err
	}
	auditErr := auth.AuditDetailIn(ctx, m.pool, user.Username, "skills.upload", "skill:"+name, map[string]any{"overwrite": overwrite})
	return name, findings, errors.Join(auditErr, m.reload())
}

func (m *Module) setEnabled(ctx context.Context, user auth.User, name string, enabled bool) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	if _, ok := m.snapshot().skills[name]; !ok {
		return errNotFound
	}
	action := "skills.disable"
	if enabled {
		action = "skills.enable"
	}
	if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := upsertEnabled(ctx, tx, name, enabled); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, action, "skill:"+name)
	}); err != nil {
		return err
	}
	return m.reload()
}

func (m *Module) auditAndReload(ctx context.Context, user auth.User, action, name string) error {
	auditErr := auth.AuditIn(ctx, m.pool, user.Username, action, "skill:"+name)
	return errors.Join(auditErr, m.reload())
}
