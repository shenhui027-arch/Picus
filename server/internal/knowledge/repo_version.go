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
	return strings.Compare(v.pre, w.pre)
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
