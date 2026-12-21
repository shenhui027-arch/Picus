// Run with bash tools/quality.sh. No Git binary or history is needed inside the Go container.
package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	fileLimit = 800
	funcLimit = 150
)

type item struct {
	at    string
	lines int
	text  string
}

type snapshot struct {
	files map[string]item
	funcs map[string]item
	// Exact signature and body, indexed once per package, including unexported helpers.
	copies   map[string]map[string]string
	closures []item
}

func newSnapshot() snapshot {
	return snapshot{files: map[string]item{}, funcs: map[string]item{}, copies: map[string]map[string]string{}}
}

var excluded = regexp.MustCompile(`(^|/)(vendor|node_modules|dist|tests?|testdata|__tests__|__generated__|generated)/|(_test|[.]test|[.]spec|[.]d|[._]gen|[._]generated|[.]pb)[.](go|tsx?)$`)
var generated = regexp.MustCompile(`(?i)^\s*(?://|/\*)\s*(?:@generated\b|(?:code |file )?(?:auto-?)?generated\b.*do not edit)`)

func source(name string) bool {
	return (strings.HasPrefix(name, "server/") && path.Ext(name) == ".go" ||
		strings.HasPrefix(name, "web/") && (path.Ext(name) == ".ts" || path.Ext(name) == ".tsx")) && !excluded.MatchString(name)
}

func (s *snapshot) add(name string, src []byte) error {
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	if generated.Match(src) {
		return nil
	}
	if path.Ext(name) == ".go" {
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, name, src, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		if ast.IsGenerated(file) {
			return nil
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if fn, ok := node.(*ast.FuncLit); ok {
				start := set.PositionFor(fn.Pos(), false).Line
				n := set.PositionFor(fn.End(), false).Line - start + 1
				if n > 300 {
					s.closures = append(s.closures, item{at: fmt.Sprintf("%s:%d", name, start), lines: n})
				}
			}
			return true
		})
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			start, end := set.PositionFor(fn.Pos(), false), set.PositionFor(fn.End(), false)
			n := end.Line - start.Line + 1
			label := fn.Name.Name
			if fn.Recv != nil {
				recv := fn.Recv.List[0].Type
				label = "(" + string(src[recv.Pos()-1:recv.End()-1]) + ")." + label
			}
			at := fmt.Sprintf("%s:%d %s", name, start.Line, label)
			pkg := path.Dir(name)
			function := item{at: at, lines: n}
			if n > funcLimit {
				function.text = string(src[fn.Pos()-1 : fn.End()-1])
			}
			// A helper can move to another file in its package during a split.
			id := pkg + "/" + label
			if label == "init" || file.Name.Name == "main" && label == "main" {
				id = name + "/" + label
			}
			if function.lines > s.funcs[id].lines {
				s.funcs[id] = function
			}
			if fn.Recv == nil && n >= 10 && label != "init" && label != "main" {
				key := string(src[fn.Name.End()-1 : fn.End()-1])
				if s.copies[key] == nil {
					s.copies[key] = map[string]string{}
				}
				s.copies[key][pkg] = at
			}
		}
	}
	n := bytes.Count(src, []byte("\n"))
	if len(src) > 0 && src[len(src)-1] != '\n' {
		n++
	}
	file := item{at: name, lines: n}
	if n > fileLimit {
		file.text = string(src)
	}
	s.files[name] = file
	return nil
}

func compare(base, current snapshot) []string {
	var warnings []string
	growth := func(before, after map[string]item, warn, high int) {
		// Match deleted declarations and files to identical additions before reporting moves.
		moved := map[string]int{}
		for key, old := range before {
			if _, ok := after[key]; !ok && old.text != "" {
				moved[old.text]++
			}
		}
		for _, key := range slices.Sorted(maps.Keys(after)) {
			now, old := after[key], before[key]
			if now.lines <= warn || now.lines <= old.lines {
				continue
			}
			if old.lines == 0 && moved[now.text] > 0 {
				moved[now.text]--
				continue
			}
			level := "WARN"
			if now.lines > high || path.Ext(key) == ".go" && now.lines > 1000 {
				level = "WARN 重点"
			}
			warnings = append(warnings, fmt.Sprintf("%s %s  %d → %d 行", level, now.at, old.lines, now.lines))
		}
	}
	growth(base.files, current.files, fileLimit, 1500)
	growth(base.funcs, current.funcs, funcLimit, 300)
	for key, locations := range current.copies {
		if len(locations) < 2 || len(locations) <= len(base.copies[key]) {
			continue
		}
		var names []string
		for _, loc := range locations {
			names = append(names, loc)
		}
		slices.Sort(names)
		warnings = append(warnings, "WARN 跨包重复函数 "+strings.Join(names, " ↔ "))
	}
	slices.Sort(warnings)
	return warnings
}

// Check the entire tree, including code moved between files or packages.
func (s snapshot) violations() []string {
	var problems []string
	limit := func(i item, max int) {
		if i.lines > max {
			problems = append(problems, fmt.Sprintf("%s  %d 行，限制 %d 行", i.at, i.lines, max))
		}
	}
	for name, file := range s.files {
		if path.Ext(name) == ".go" {
			limit(file, 1000)
		} else {
			limit(file, 1500)
		}
	}
	for _, fn := range s.funcs {
		limit(fn, 300)
	}
	for _, fn := range s.closures {
		limit(fn, 300)
	}
	slices.Sort(problems)
	return problems
}

func check(in io.Reader) error {
	reader := bufio.NewReader(in)
	current, base := newSnapshot(), newSnapshot()
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	for {
		name, err := reader.ReadString(0)
		if err != nil {
			return fmt.Errorf("读取 Git 文件清单失败: %w", err)
		}
		name = strings.TrimSuffix(name, "\x00")
		if name == "" {
			break
		}
		if !source(name) {
			continue
		}
		src, err := root.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) { // tracked, deleted locally
			continue
		}
		if err != nil {
			return err
		}
		if err := current.add(name, src); err != nil {
			return err
		}
	}
	archive := tar.NewReader(reader)
	for {
		entry, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if !entry.FileInfo().Mode().IsRegular() || !source(entry.Name) {
			continue
		}
		src, err := io.ReadAll(archive)
		if err != nil {
			return err
		}
		if err := base.add(entry.Name, src); err != nil {
			return err
		}
	}
	// Drain Git's final tar block before the shell checks the pipeline status.
	if _, err := io.Copy(io.Discard, reader); err != nil {
		return err
	}
	if len(base.files) == 0 || len(current.files) == 0 {
		return errors.New("基线或工作树没有可比较的源码")
	}
	warnings := compare(base, current)
	for _, w := range warnings {
		fmt.Println(w)
	}
	fmt.Printf("quality 基线 %d 个源文件，当前 %d 个，%d 条提醒\n", len(base.files), len(current.files), len(warnings))
	if problems := current.violations(); len(problems) > 0 {
		return fmt.Errorf("源码超过规模上限\n%s", strings.Join(problems, "\n"))
	}
	return nil
}

func main() {
	log.SetFlags(0)
	if err := check(os.Stdin); err != nil {
		log.Fatal(err)
	}
}
