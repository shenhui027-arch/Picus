package knowledge

import (
	"bytes"
	"path"
	"strings"
	"unicode/utf8"
)

// repoRules decides which files of a repository are indexed.
type repoRules struct {
	include, exclude []string
	extensions       map[string]bool
}

func newRepoRules(r Repo) repoRules {
	rules := repoRules{include: r.IncludePaths, exclude: r.ExcludePaths, extensions: map[string]bool{}}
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
	if !included {
		return false
	}
	segments := strings.Split(filePath, "/")
	for _, rule := range r.exclude {
		if strings.Contains(rule, "/") {
			if filePath == rule || strings.HasPrefix(filePath, rule+"/") {
				return false
			}
			continue
		}
		for _, segment := range segments {
			if matched, _ := path.Match(strings.ToLower(rule), strings.ToLower(segment)); matched {
				return false
			}
		}
	}
	name := strings.ToLower(path.Base(filePath))
	return r.extensions[strings.TrimPrefix(path.Ext(name), ".")] || r.extensions[name]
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
