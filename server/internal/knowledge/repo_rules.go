package knowledge

import (
	"bytes"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// repoRules decides which files of a repository are indexed.
type repoRules struct {
	include, exclude []string
	extensions       map[string]bool
	notesPaths       []string // only with a version set
}

func newRepoRules(r Repo) repoRules {
	rules := repoRules{include: r.IncludePaths, exclude: r.ExcludePaths, extensions: map[string]bool{}}
	if r.Version != "" {
		rules.notesPaths = r.NotesPaths
	}
	for _, extension := range r.Extensions {
		rules.extensions[strings.ToLower(extension)] = true
	}
	return rules
}

func (r repoRules) match(filePath string) bool {
	included := len(r.include) == 0
	for _, prefix := range r.include {
		if filePath == prefix || strings.HasPrefix(filePath, prefix+"/") {
			included = true
			break
		}
	}
	if !included || matchesAny(r.exclude, filePath) {
		return false
	}
	name := strings.ToLower(path.Base(filePath))
	return r.extensions[strings.TrimPrefix(path.Ext(name), ".")] || r.extensions[name]
}

// notes reports whether a file is release notes, read from the branch while the code is indexed at
// the version in use. A notes rule is anchored at the top of the repository: a glob over as many
// path segments as it has, matching that file or everything under that directory ("releases" is
// releases/… at the top, not pkg/releases/…). Only documents count (see notesExtensions), so source
// code is never taken from the branch. The exclude rules still apply; include
// paths and the source's file types do not.
func (r repoRules) notes(filePath string) bool {
	if len(r.notesPaths) == 0 || matchesAny(r.exclude, filePath) {
		return false
	}
	name := strings.ToLower(path.Base(filePath))
	if ext := strings.TrimPrefix(path.Ext(name), "."); !notesExtensions[ext] && !(ext == "" && notesNames.MatchString(name)) {
		return false
	}
	segments := strings.Split(strings.ToLower(filePath), "/")
	for _, rule := range r.notesPaths {
		ruleSegments := strings.Split(strings.ToLower(rule), "/")
		if len(ruleSegments) > len(segments) {
			continue
		}
		matched := true
		for i, part := range ruleSegments {
			if ok, _ := path.Match(part, segments[i]); !ok {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// notesExtensions are the document types release notes are read as. A file without an extension
// counts only when its name says it is notes (CHANGELOG, CHANGES, NEWS, HISTORY, RELEASE…NOTES):
// a Makefile or scripts/run is code.
var notesExtensions = map[string]bool{"md": true, "markdown": true, "txt": true, "rst": true, "adoc": true}

var notesNames = regexp.MustCompile(`^(changelog|changes|news|history|release[-_ ]?notes)([-_].*)?$`)

// matchesAny matches a path against rules: one with a slash is a path prefix, one without is a glob
// matched, ignoring case, against every segment.
func matchesAny(rules []string, filePath string) bool {
	segments := strings.Split(filePath, "/")
	for _, rule := range rules {
		if strings.Contains(rule, "/") {
			prefix := strings.TrimSuffix(rule, "/")
			if filePath == rule || strings.HasPrefix(filePath, prefix+"/") {
				return true
			}
			continue
		}
		for _, segment := range segments {
			if matched, _ := path.Match(strings.ToLower(rule), strings.ToLower(segment)); matched {
				return true
			}
		}
	}
	return false
}

func repoText(data []byte) (string, bool) {
	if bytes.IndexByte(data, 0) >= 0 {
		return "", false
	}
	text, err := decodeText(data)
	return text, err == nil
}

func lineChunks(text string) (chunks []chunk, longLine bool) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		if utf8.RuneCountInString(line) > repoLineMaxRunes {
			return nil, true
		}
	}
	for start := 0; start < len(lines); {
		end, runes := start, 0
		for end < len(lines) && end-start < repoChunkLines {
			n := utf8.RuneCountInString(lines[end])
			if end > start {
				if runes+1+n > maxChunkRunes {
					break
				}
				runes++
			}
			runes += n
			end++
			if end-start >= repoChunkLines/2 && strings.TrimSpace(lines[end-1]) == "" {
				break
			}
		}
		first, last := start, end
		for first < last && strings.TrimSpace(lines[first]) == "" {
			first++
		}
		for last > first && strings.TrimSpace(lines[last-1]) == "" {
			last--
		}
		if first < last {
			c := chunk{section: -1, content: strings.Join(lines[first:last], "\n"), startLine: first + 1, endLine: last}
			if len(chunks) > 0 {
				c.continues, c.glue = true, "\n"
			}
			chunks = append(chunks, c)
		}
		start = end
	}
	return chunks, false
}
