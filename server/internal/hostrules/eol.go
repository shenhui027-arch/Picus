package hostrules

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"picus/internal/catalog"
	"picus/internal/edgeproto"
)

type EOLPlatform struct {
	Platform string            `yaml:"platform"`
	Aliases  []string          `yaml:"aliases"`
	Releases map[string]string `yaml:"releases"`
	Samples  []EOLSample       `yaml:"samples"`
}

type EOLSample struct {
	Version string `yaml:"version"`
	Today   string `yaml:"today"`
	Expect  string `yaml:"expect"`
}

type eolCatalog struct {
	platforms []EOLPlatform
	releases  map[string]map[string]string // Canonical names and aliases.
}

func loadBuiltinEOL() ([]catalog.Item[EOLPlatform], error) {
	files, err := catalog.Load[[]EOLPlatform](embedFS, "os_eol.yaml")
	if err != nil {
		return nil, err
	}
	var platforms []catalog.Item[EOLPlatform]
	for _, file := range files {
		for i, entry := range file.Value {
			platforms = append(platforms, catalog.Item[EOLPlatform]{File: file.Name, Index: i, Value: entry})
		}
	}
	if len(platforms) == 0 {
		return nil, catalog.FieldError{File: "os_eol.yaml", Path: "$", Message: "至少需要一个平台"}
	}
	return platforms, nil
}

func mergeEOL(base []EOLPlatform, files []catalog.Item[EOLPlatform], builtIn bool) (eolCatalog, error) {
	var issues catalog.Errors
	names := make(map[string]string)
	for _, entry := range base {
		names[entry.Platform] = entry.Platform
		for _, alias := range entry.Aliases {
			names[alias] = entry.Platform
		}
	}
	additions := make([]EOLPlatform, 0, len(files))
	entries := make([]catalog.Item[EOLPlatform], 0, len(files))
	for _, file := range files {
		entry := file.Value
		d := itemDiagnostics(file)
		if strings.TrimSpace(entry.Platform) == "" {
			d.add("platform", "请输入平台名")
			issues.Add(d.issues.Err())
			continue
		}
		entries = append(entries, file)
		additions = append(additions, entry)
	}
	platforms, err := catalog.Merge(base, additions, func(p EOLPlatform) string {
		return strings.ToLower(p.Platform)
	}, func(current, entry EOLPlatform, exists bool, i int) (EOLPlatform, error) {
		d := itemDiagnostics(entries[i])
		platform := strings.ToLower(entry.Platform)
		if owner, used := names[platform]; used && (builtIn || owner != platform) {
			d.add("platform", "平台名 %q 已由 %q 使用", platform, owner)
		}
		if builtIn && entry.Platform != platform {
			d.add("platform", "内置平台名必须小写，实际为 %q", entry.Platform)
		}
		if builtIn && len(entry.Samples) == 0 {
			d.add("samples", "至少需要一条样例")
		}

		out := EOLPlatform{Platform: platform, Releases: make(map[string]string)}
		if exists {
			out.Aliases = slices.Clone(current.Aliases)
			maps.Copy(out.Releases, current.Releases)
		}
		seen := make(map[string]bool, len(entry.Aliases))
		for i, name := range entry.Aliases {
			alias := strings.ToLower(name)
			field := fmt.Sprintf("aliases[%d]", i)
			owner, used := names[alias]
			switch {
			case strings.TrimSpace(alias) == "":
				d.add(field, "请输入别名")
			case builtIn && name != alias:
				d.add(field, "内置别名必须小写，实际为 %q", name)
			case alias == platform || seen[alias]:
				d.add(field, "别名 %q 在平台 %q 中重复", alias, platform)
			case used:
				d.add(field, "别名 %q 已由 %q 使用", alias, owner)
			default:
				seen[alias] = true
				out.Aliases = append(out.Aliases, alias)
			}
		}
		for _, prefix := range slices.Sorted(maps.Keys(entry.Releases)) {
			date := entry.Releases[prefix]
			field := "releases." + prefix
			switch {
			case strings.TrimSpace(prefix) == "":
				d.add("releases", "版本前缀不能为空")
			case !validDate(date):
				d.add(field, "最后支持日须为 YYYY-MM-DD，实际为 %q", date)
			default:
				out.Releases[prefix] = date
			}
		}
		if err := d.issues.Err(); err != nil {
			issues.Add(err)
			return current, nil
		}
		names[platform] = platform
		for _, alias := range out.Aliases {
			names[alias] = platform
		}
		return out, nil
	})
	issues.Add(err)
	releases := make(map[string]map[string]string, len(names))
	for _, entry := range platforms {
		if entry.Platform == "" {
			continue
		}
		releases[entry.Platform] = entry.Releases
		for _, alias := range entry.Aliases {
			releases[alias] = entry.Releases
		}
	}
	for _, file := range files {
		d := itemDiagnostics(file)
		for i, sample := range file.Value.Samples {
			if err := checkEOLSample(file.Value.Platform, sample, func(facts edgeproto.HostFacts, now time.Time) ([]edgeproto.SecurityItem, string) {
				return evaluateEOL(releases, facts, now)
			}); err != nil {
				d.add(fmt.Sprintf("samples[%d]", i), "%v", err)
			}
		}
		issues.Add(d.issues.Err())
	}
	if err := issues.Err(); err != nil {
		return eolCatalog{}, err
	}
	return eolCatalog{platforms: platforms, releases: releases}, nil
}

func validDate(date string) bool {
	day, err := time.Parse(time.DateOnly, date)
	return err == nil && day.Format(time.DateOnly) == date
}

func checkEOLSample(platform string, sample EOLSample, facts func(edgeproto.HostFacts, time.Time) ([]edgeproto.SecurityItem, string)) error {
	today, err := time.Parse(time.DateOnly, sample.Today)
	if err != nil || today.Format(time.DateOnly) != sample.Today {
		return fmt.Errorf("today 须为 YYYY-MM-DD，实际为 %q", sample.Today)
	}
	if sample.Expect != "" && !validDate(sample.Expect) {
		return fmt.Errorf("expect 须为空或 YYYY-MM-DD，实际为 %q", sample.Expect)
	}
	items, state := facts(edgeproto.HostFacts{OS: "linux", Platform: platform, PlatformVersion: sample.Version}, today.Add(12*time.Hour))
	if state != edgeproto.SecurityOK {
		return fmt.Errorf("期望检查状态为 %s，实际为 %s", edgeproto.SecurityOK, state)
	}
	if len(items) > 1 {
		return fmt.Errorf("期望最多一项停止维护结果，实际为 %d 项", len(items))
	}
	if len(items) == 0 && sample.Expect == "" || len(items) == 1 && sample.Expect != "" && items[0].Attrs["eol"] == sample.Expect {
		return nil
	}
	got := ""
	if len(items) == 1 {
		got = items[0].Attrs["eol"]
	}
	return fmt.Errorf("停止维护样例期望 %q，实际有 %d 项，日期为 %q", sample.Expect, len(items), got)
}

func osEndOfLife(facts edgeproto.HostFacts, now time.Time) ([]edgeproto.SecurityItem, string) {
	return evaluateEOL(currentEOL().releases, facts, now)
}

func evaluateEOL(releases map[string]map[string]string, facts edgeproto.HostFacts, now time.Time) ([]edgeproto.SecurityItem, string) {
	if !strings.EqualFold(facts.OS, "linux") {
		return nil, edgeproto.SecurityNotApplicable
	}
	platform, version := strings.ToLower(facts.Platform), facts.PlatformVersion
	var longest, eol string
	for prefix, date := range releases[platform] {
		if len(prefix) > len(longest) && (version == prefix || strings.HasPrefix(version, prefix+".")) {
			longest, eol = prefix, date
		}
	}
	if eol == "" || now.UTC().Format(time.DateOnly) <= eol {
		return nil, edgeproto.SecurityOK
	}
	name := platform + " " + version
	return []edgeproto.SecurityItem{{
		Key: "os", Fingerprint: name, Summary: name + " (" + eol + ")",
		Attrs: map[string]string{"platform": platform, "version": version, "eol": eol},
	}}, edgeproto.SecurityOK
}
