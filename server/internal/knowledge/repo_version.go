package knowledge

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// semver is a tag read as a semantic version: an optional "v", then major.minor or
// major.minor.patch, then an optional "-pre-release" and "+build". ok is false for other tags.
type semver struct {
	major, minor, patch int
	pre                 string
	ok                  bool
}

func parseSemver(tag string) semver {
	s := strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V")
	s, _, _ = strings.Cut(s, "+")
	s, pre, _ := strings.Cut(s, "-")
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semver{}
	}
	nums := [3]int{}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || part == "" || part[0] == '+' {
			return semver{}
		}
		nums[i] = n
	}
	return semver{major: nums[0], minor: nums[1], patch: nums[2], pre: pre, ok: true}
}

// compare orders versions oldest first; a pre-release comes before its release.
func (v semver) compare(w semver) int {
	if c := cmp.Or(cmp.Compare(v.major, w.major), cmp.Compare(v.minor, w.minor), cmp.Compare(v.patch, w.patch)); c != 0 {
		return c
	}
	switch {
	case v.pre == w.pre:
		return 0
	case v.pre == "":
		return 1
	case w.pre == "":
		return -1
	}
	return comparePre(v.pre, w.pre)
}

// comparePre orders pre-releases as semantic versioning does: dot-separated parts, numbers by value
// (rc.2 before rc.10) and before words, a shorter list first when all its parts are equal.
func comparePre(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(as), len(bs)) {
		an, aErr := strconv.Atoi(as[i])
		bn, bErr := strconv.Atoi(bs[i])
		var c int
		switch {
		case aErr == nil && bErr == nil:
			c = cmp.Compare(an, bn)
		case aErr == nil:
			c = -1
		case bErr == nil:
			c = 1
		default:
			c = strings.Compare(as[i], bs[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(as), len(bs))
}

// sortTags orders tags for choosing a version: semantic versions newest first, then the other tags
// by name, last first.
func sortTags(tags []string) []string {
	slices.SortFunc(tags, func(a, b string) int {
		va, vb := parseSemver(a), parseSemver(b)
		switch {
		case va.ok && vb.ok:
			return cmp.Or(vb.compare(va), strings.Compare(b, a))
		case va.ok:
			return -1
		case vb.ok:
			return 1
		}
		return strings.Compare(b, a)
	})
	return tags
}

// line is the release line, major.minor.
func (v semver) line() string { return strconv.Itoa(v.major) + "." + strconv.Itoa(v.minor) }

// versionMap places the version in use among the tags: its release line, the releases before and
// after it on that line, and the newest release of each newer line. Pre-releases count only when the
// version in use is one. Semver is false when the version in use is not a semantic version: only
// tracing between two named references is possible then.
type versionMap struct {
	InUse      string        `json:"in_use"`
	Semver     bool          `json:"semver"`
	Line       string        `json:"line,omitempty"`
	Previous   []string      `json:"previous"`    // same line, older; newest first
	Next       []string      `json:"next"`        // same line, newer; oldest first
	NewerLines []lineRelease `json:"newer_lines"` // newest release of each newer line, oldest line first
	// LineBranch is the branch of the release line (branch-3.5, release-3.5, release/3.5), where
	// fixes not yet released land; "" when there is none.
	LineBranch string `json:"line_branch,omitempty"`
}

type lineRelease struct {
	Line   string `json:"line"`
	Latest string `json:"latest"`
}

func mapVersions(inUse string, tags, branches []string) versionMap {
	m := versionMap{InUse: inUse, Previous: []string{}, Next: []string{}, NewerLines: []lineRelease{}}
	use := parseSemver(inUse)
	if !use.ok {
		return m
	}
	m.Semver, m.Line = true, use.line()
	newest := map[string]semver{}
	names := map[string]string{}
	for _, tag := range tags {
		v := parseSemver(tag)
		if !v.ok || tag == inUse || v.pre != "" && use.pre == "" {
			continue
		}
		switch {
		case v.line() == m.Line && v.compare(use) < 0:
			m.Previous = append(m.Previous, tag)
		case v.line() == m.Line && v.compare(use) > 0:
			m.Next = append(m.Next, tag)
		case v.major > use.major || v.major == use.major && v.minor > use.minor:
			if old, ok := newest[v.line()]; !ok || v.compare(old) > 0 {
				newest[v.line()], names[v.line()] = v, tag
			}
		}
	}
	sortTags(m.Previous)
	slices.Reverse(sortTags(m.Next))
	for line := range names {
		m.NewerLines = append(m.NewerLines, lineRelease{Line: line, Latest: names[line]})
	}
	slices.SortFunc(m.NewerLines, func(a, b lineRelease) int { return parseSemver(a.Latest).compare(parseSemver(b.Latest)) })
	for _, name := range []string{"branch-" + m.Line, "release-" + m.Line, "release/" + m.Line} {
		if slices.Contains(branches, name) {
			m.LineBranch = name
			break
		}
	}
	return m
}
