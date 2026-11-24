package skills

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Dir is one skills directory and the source its skills are shown with.
type Dir struct {
	Path   string
	Source string // SourceBuiltin or SourceUser
}

// entry is one skill in effect.
type entry struct {
	Package
	source    string
	path      string
	modified  time.Time
	warnings  []Finding
	overrides bool
}

// catalog is what one pass over the directories found.
type catalog struct {
	skills   map[string]entry
	problems []string
}

// scan reads directories in order. Later valid skills replace earlier ones of the same name.
func scan(dirs []Dir, checker Checker) (catalog, error) {
	c := catalog{skills: make(map[string]entry)}
	for _, dir := range dirs {
		items, err := os.ReadDir(dir.Path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return catalog{}, fmt.Errorf("无法列出技能目录 %s：%w", dir.Path, err)
		}
		for _, item := range items {
			name := item.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			dirPath := filepath.Join(dir.Path, name)
			info, err := os.Stat(dirPath)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				c.problems = append(c.problems, fmt.Sprintf("%s：无法查看技能目录：%v", dirPath, err))
				continue
			}
			if !info.IsDir() {
				continue
			}
			c.readSkill(dirPath, name, dir.Source, info, checker)
		}
	}
	return c, nil
}

func (c *catalog) readSkill(dir, name, source string, dirInfo os.FileInfo, checker Checker) {
	filename := filepath.Join(dir, skillFile)
	var data []byte
	var modified time.Time
	info, err := os.Stat(filename)
	if err == nil {
		if !info.Mode().IsRegular() {
			c.problems = append(c.problems, dir+"：SKILL.md 不是普通文件")
			return
		}
		data, err = os.ReadFile(filename)
		modified = info.ModTime()
	} else if errors.Is(err, os.ErrNotExist) {
		if _, linkErr := os.Lstat(filename); errors.Is(linkErr, os.ErrNotExist) {
			err = nil
		}
	}
	if err != nil {
		c.problems = append(c.problems, fmt.Sprintf("%s：无法读取 SKILL.md：%v", dir, err))
		return
	}

	files, err := listSkillFiles(dir, dirInfo, maxPackageFiles-1) // with SKILL.md, what an upload may hold
	if err != nil {
		c.problems = append(c.problems, fmt.Sprintf("%s：%v", dir, err))
		return
	}
	pkg, findings := checker.Check(name, data, files, func(file string) ([]byte, error) {
		return readAttachment(dir, file, maxToolsFileBytes)
	})
	if hasErrors(findings) {
		for _, f := range findings {
			if f.Level == LevelError {
				c.problems = append(c.problems, dir+"："+f.Message["zh-CN"])
			}
		}
		return
	}
	old := c.skills[pkg.Meta.Name]
	overrides := source == SourceUser && (old.source == SourceBuiltin || old.overrides)
	if overrides {
		findings = append(findings, finding("overrides-builtin", "", "", 0))
	}
	c.skills[pkg.Meta.Name] = entry{
		Package: pkg, source: source, path: dir, modified: modified, warnings: findings, overrides: overrides,
	}
}

// listSkillFiles follows directory links and visits each path once per branch.
// A zero limit collects all attachments for copying.
func listSkillFiles(dir string, dirInfo os.FileInfo, limit int) ([]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var files []string
	var collect func(string, []os.FileInfo) error
	collect = func(prefix string, ancestors []os.FileInfo) error {
		children, err := fs.ReadDir(root.FS(), prefix)
		if err != nil {
			return fmt.Errorf("无法列出技能附带文件目录 %s：%w", filepath.Join(dir, prefix), err)
		}
		for _, child := range children {
			if limit > 0 && len(files) == limit {
				break
			}
			ref := path.Join(prefix, child.Name())
			if ref == skillFile || strings.HasPrefix(child.Name(), ".") {
				continue
			}
			info, err := root.Stat(filepath.FromSlash(ref))
			if err != nil {
				if child.Type()&os.ModeSymlink != 0 || errors.Is(err, os.ErrNotExist) {
					continue
				}
				return fmt.Errorf("无法查看技能附带文件 %s：%w", filepath.Join(dir, ref), err)
			}
			if info.IsDir() {
				if slices.ContainsFunc(ancestors, func(parent os.FileInfo) bool { return os.SameFile(parent, info) }) {
					continue
				}
				if err := collect(ref, append(ancestors, info)); err != nil {
					return err
				}
			} else if info.Mode().IsRegular() {
				files = append(files, ref)
			}
		}
		return nil
	}
	if err := collect(".", []os.FileInfo{dirInfo}); err != nil {
		return nil, err
	}
	slices.Sort(files)
	return files, nil
}

// Options are what the module is built with.
type Options struct {
	Dirs  []Dir
	Tools []string
	// ToolsEnabled and MaxToolCalls come from config.Skills.Tools.
	ToolsEnabled bool
	MaxToolCalls int
	// DisableDiagnostic hides and refuses model-written diagnostic tools.
	DisableDiagnostic bool
	// Hosts runs skill tools on devices; nil (the evaluation, tests) offers no run_skill_tool.
	Hosts Hosts
}

// Module serves the catalog, file operations and skill state.
type Module struct {
	pool               *pgxpool.Pool
	log                *slog.Logger
	dirs               []Dir
	checker            Checker
	toolsEnabled       bool
	diagnosticDisabled bool
	maxToolCalls       int
	hosts              Hosts

	mu           sync.RWMutex
	cat          catalog
	lastProblems string

	writeMu sync.Mutex // one filesystem change or scan at a time

	runMu  sync.Mutex
	loaded map[int64]*runUse

	hostMu     sync.Mutex
	hostQueues map[int64]*toolHostQueue
}

func New(pool *pgxpool.Pool, log *slog.Logger, o Options) *Module {
	return &Module{
		pool: pool, log: log, dirs: slices.Clone(o.Dirs), checker: Checker{Tools: slices.Clone(o.Tools)},
		toolsEnabled: o.ToolsEnabled, diagnosticDisabled: o.DisableDiagnostic, maxToolCalls: o.MaxToolCalls, hosts: o.Hosts,
	}
}

// Reload reads the directories again and puts what it finds in effect.
func (m *Module) Reload() error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	return m.reload()
}

// reload runs with writeMu held, so a watch scan cannot see a directory mid-replacement.
func (m *Module) reload() error {
	c, err := scan(m.dirs, m.checker)
	if err != nil {
		return err
	}
	problems := strings.Join(c.problems, "\n")
	m.mu.Lock()
	countChanged := len(m.cat.skills) != len(c.skills)
	problemsChanged := problems != m.lastProblems
	m.cat = c
	m.lastProblems = problems
	m.mu.Unlock()
	if problemsChanged {
		for _, problem := range c.problems {
			m.log.Warn("skip skill", "problem", problem)
		}
	}
	if countChanged {
		m.log.Info("loaded skills", "count", len(c.skills))
	}
	return nil
}

// Watch calls Reload every interval until ctx is done.
func (m *Module) Watch(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var lastError string
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := m.Reload(); err != nil {
				if message := err.Error(); message != lastError {
					m.log.Warn("reload skills", "error", err)
					lastError = message
				}
			} else {
				lastError = ""
			}
		}
	}
}

// Count 返回技能列表使用的目录条目数。
func (m *Module) Count() int { return len(m.snapshot().skills) }

func (m *Module) snapshot() catalog {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cat
}

// DirReport counts the effective skills in a directory.
type DirReport struct {
	Path, Source string
	Loaded       int
}

// Report is the result of scanning all configured skill directories.
type Report struct {
	Dirs     []DirReport
	Problems []string
}

// Check scans skill directories with the platform's rules, without checking platform tool names.
func Check(dirs []Dir) (Report, error) {
	c, err := scan(dirs, Checker{})
	if err != nil {
		return Report{}, err
	}
	loaded := make(map[string]int)
	for _, skill := range c.skills {
		loaded[filepath.Dir(skill.path)]++
	}
	report := Report{Dirs: make([]DirReport, len(dirs)), Problems: c.problems}
	for i, dir := range dirs {
		report.Dirs[i] = DirReport{Path: dir.Path, Source: dir.Source, Loaded: loaded[filepath.Clean(dir.Path)]}
	}
	return report, nil
}
