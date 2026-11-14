// Command build turns the fetched held-out sources ($HOLDOUT/raw, see ../fetch.sh) into the
// evaluation set ($HOLDOUT/set): the documents to import, the queries and their answers. The rules
// are fixed here before the data is looked at (../README.md); we write no query ourselves.
//
//	S1  English alert → runbook: the alert's summary and description (alert name removed, template
//	    variables replaced by fixed examples) → the runbook its runbook_url points to.
//	S2  Apache project FAQs: the question → its answer section; question headings are removed from
//	    the corpus, the rest of the projects' docs stay in as distractors.
//	S4  Nightingale alert rules (Chinese): rule name and note → the rule's action text.
//
// It prints counts only, never a query: 90% of the queries are sealed (see ../README.md).
//
// Usage (in a golang container): HOLDOUT=/corpus go run .
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

type query struct {
	ID      string   `json:"id"`
	Source  string   `json:"source"`
	Subset  string   `json:"subset"`
	Lang    string   `json:"lang"`
	Text    string   `json:"q"`
	Answers []string `json:"answers"` // corpus paths; any of them answers the query
	Overlap bool     `json:"overlap_topic"` // the topic is one the development set covers
	Exact   bool     `json:"exact"`         // an error message or identifier: reported apart
	Scored  bool     `json:"scored"`        // false for the ceiling variants
	Smoke   bool     `json:"smoke"`         // in the visible 10%; the rest is sealed
}

var (
	raw, out string
	queries  []query
	docs     = map[string]string{} // corpus path -> content
)

func main() {
	holdout := os.Getenv("HOLDOUT")
	if holdout == "" {
		fail("set HOLDOUT")
	}
	raw, out = filepath.Join(holdout, "raw"), filepath.Join(holdout, "set")
	buildS1()
	buildS2()
	buildS4()
	write()
}

// ---- S1: alert → runbook -------------------------------------------------------------------------

type ruleFile struct {
	Spec struct {
		Groups []struct {
			Rules []struct {
				Alert       string            `yaml:"alert"`
				Annotations map[string]string `yaml:"annotations"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	} `yaml:"spec"`
}

var kubePrometheusAlerts = map[string][]string{} // alert name -> its S1 answers, for S4's cross-language subset

func buildS1() {
	byName := map[string]string{}        // lower-case runbook name -> corpus path (prometheus-operator)
	openshiftByName := map[string][]string{}
	openshiftByPath := map[string]string{} // "alerts/<operator>/<file>" -> corpus path
	walkFiles(filepath.Join(raw, "prom-runbooks", "content", "runbooks"), func(rel, full string) {
		if !strings.HasSuffix(rel, ".md") || path.Base(rel) == "_index.md" {
			return
		}
		p := "s1/prometheus-operator/" + rel
		docs[p] = read(full)
		byName[strings.ToLower(strings.TrimSuffix(path.Base(rel), ".md"))] = p
	})
	walkFiles(filepath.Join(raw, "openshift-runbooks", "alerts"), func(rel, full string) {
		base := path.Base(rel)
		if !strings.HasSuffix(base, ".md") || strings.EqualFold(base, "README.md") {
			return
		}
		p := "s1/openshift/" + rel
		docs[p] = read(full)
		name := strings.ToLower(strings.TrimSuffix(base, ".md"))
		openshiftByName[name] = append(openshiftByName[name], p)
		openshiftByPath["alerts/"+rel] = p
	})

	seen := map[string]bool{}
	files, _ := filepath.Glob(filepath.Join(raw, "kube-prometheus", "manifests", "*prometheusRule.yaml"))
	sort.Strings(files)
	for _, f := range files {
		for _, r := range rules(f) {
			url := r.Annotations["runbook_url"]
			if r.Alert == "" || url == "" || seen[r.Alert] {
				continue
			}
			answer, ok := byName[strings.ToLower(path.Base(strings.TrimRight(url, "/")))]
			if !ok {
				continue // the link points to a page that does not exist
			}
			seen[r.Alert] = true
			answers := append([]string{answer}, openshiftByName[strings.ToLower(r.Alert)]...)
			kubePrometheusAlerts[r.Alert] = answers
			addAlertQuery("s1-kp-"+r.Alert, "s1-kube-prometheus", r.Alert, r.Annotations, answers)
		}
	}

	// OpenShift's own rules that link to its runbooks: at most one query per runbook page.
	used := map[string]bool{}
	walkFiles(filepath.Join(raw, "openshift-cmo", "assets"), func(rel, full string) {
		if !strings.HasSuffix(rel, ".yaml") {
			return
		}
		for _, r := range rules(full) {
			url := r.Annotations["runbook_url"]
			i := strings.Index(url, "/alerts/")
			if r.Alert == "" || i < 0 || seen[r.Alert] {
				continue
			}
			answer, ok := openshiftByPath[url[i+1:]]
			if !ok || used[answer] {
				continue
			}
			seen[r.Alert], used[answer] = true, true
			addAlertQuery("s1-cmo-"+r.Alert, "s1-openshift", r.Alert, r.Annotations, []string{answer})
		}
	})
}

func rules(file string) []struct {
	Alert       string            `yaml:"alert"`
	Annotations map[string]string `yaml:"annotations"`
} {
	var all []struct {
		Alert       string            `yaml:"alert"`
		Annotations map[string]string `yaml:"annotations"`
	}
	dec := yaml.NewDecoder(strings.NewReader(read(file)))
	for {
		var rf ruleFile
		if err := dec.Decode(&rf); err != nil {
			break // end of the documents, or not a rule file
		}
		for _, g := range rf.Spec.Groups {
			all = append(all, g.Rules...)
		}
	}
	return all
}

func addAlertQuery(id, subset, alert string, annotations map[string]string, answers []string) {
	text := strings.TrimSpace(annotations["summary"] + " " + firstNonEmpty(annotations["description"], annotations["message"]))
	if text == "" {
		return
	}
	text = fillTemplates(text)
	withName := alert + " " + text
	text = collapse(regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(alert)+`\b`).ReplaceAllString(text, " "))
	add(query{ID: id, Source: "s1", Subset: subset, Lang: "en", Text: text, Answers: answers, Scored: true})
	// The ceiling: the same query with the alert name, which usually is the runbook's title.
	add(query{ID: id + "-name", Source: "s1", Subset: "s1-with-name", Lang: "en", Text: collapse(withName), Answers: answers})
}

var (
	template = regexp.MustCompile(`\{\{[^}]*\}\}`)
	label    = regexp.MustCompile(`\$labels\.([A-Za-z_]+)`)
	examples = map[string]string{
		"namespace": "payments", "pod": "api-6d4cf56db6-x2l9k", "container": "api", "node": "node-3",
		"instance": "10.0.3.7:9100", "job": "node-exporter", "device": "/dev/sda1", "mountpoint": "/data",
		"fstype": "ext4", "service": "api", "deployment": "api", "statefulset": "db", "daemonset": "agent",
		"job_name": "backup-20261114", "cronjob": "backup", "persistentvolumeclaim": "data-db-0",
		"horizontalpodautoscaler": "api", "cluster": "prod", "resource": "cpu", "condition": "MemoryPressure",
		"status": "true", "reason": "CrashLoopBackOff", "phase": "Pending", "interface": "eth0",
	}
)

func fillTemplates(s string) string {
	return template.ReplaceAllStringFunc(s, func(t string) string {
		if m := label.FindStringSubmatch(t); m != nil {
			if v, ok := examples[m[1]]; ok {
				return v
			}
			return m[1]
		}
		switch {
		case strings.Contains(t, "humanizePercentage"):
			return "92%"
		case strings.Contains(t, "humanizeDuration"):
			return "15m"
		case strings.Contains(t, "$value"):
			return "0.92"
		}
		return ""
	})
}

// ---- S2: Apache FAQs -----------------------------------------------------------------------------

type faqSource struct {
	project, lang, file string // file under raw/
	allLevel                int    // when not 0, every heading of this level is a question
}

func buildS2() {
	faqs := []faqSource{
		{"apisix", "zh", "apisix/docs/zh/latest/FAQ.md", 2},
		{"apisix", "en", "apisix/docs/en/latest/FAQ.md", 2},
		{"dolphinscheduler", "zh", "dolphinscheduler/docs/docs/zh/faq.md", 0},
		{"shardingsphere", "zh", "shardingsphere/docs/document/content/faq/_index.cn.md", 0},
	}
	// Format fix (../README.md, 格式修改登记): Doris's load-faq titles its entries as level-3 issue
	// headings, not phrased as questions, so every level-3 heading there is a question.
	dorisAllLevel := map[string]int{"load-faq.md": 3}
	for _, dir := range []struct{ lang, rel string }{
		{"zh", "doris/i18n/zh-CN/docusaurus-plugin-content-docs/current/faq"},
		{"en", "doris/docs/faq"},
	} {
		walkFiles(filepath.Join(raw, dir.rel), func(rel, _ string) {
			if strings.HasSuffix(rel, ".md") || strings.HasSuffix(rel, ".mdx") {
				faqs = append(faqs, faqSource{"doris", dir.lang, dir.rel + "/" + rel, dorisAllLevel[path.Base(rel)]})
			}
		})
	}
	faqFiles := map[string]bool{}
	for _, f := range faqs {
		faqFiles[f.file] = true
		for n, qa := range questions(read(filepath.Join(raw, f.file)), f.allLevel) {
			p := fmt.Sprintf("s2/%s/faq/%s/%s-%d.md", f.project, f.lang, strings.TrimSuffix(path.Base(f.file), path.Ext(f.file)), n+1)
			docs[p] = fmt.Sprintf("---\ntitle: %s FAQ %d\n---\n\n%s\n", f.project, len(docs)+1, qa.answer)
			subset := "s2-faq-" + f.lang
			id := fmt.Sprintf("s2-%s-%s-%s-%d", f.project, f.lang, strings.TrimSuffix(path.Base(f.file), path.Ext(f.file)), n+1)
			add(query{ID: id, Source: "s2", Subset: subset, Lang: f.lang, Text: qa.question, Answers: []string{p}, Scored: true, Exact: exactLike(qa.question)})
		}
	}
	// The rest of the Chinese docs are distractors (English ones only through their FAQ answers).
	for _, dir := range []struct{ project, rel string }{
		{"apisix", "apisix/docs/zh/latest"},
		{"dolphinscheduler", "dolphinscheduler/docs/docs/zh"},
		{"doris", "doris/i18n/zh-CN/docusaurus-plugin-content-docs/current"},
	} {
		walkFiles(filepath.Join(raw, dir.rel), func(rel, full string) {
			if (!strings.HasSuffix(rel, ".md") && !strings.HasSuffix(rel, ".mdx")) || faqFiles[dir.rel+"/"+rel] || strings.HasPrefix(rel, "faq/") {
				return
			}
			docs["s2/"+dir.project+"/zh/"+strings.TrimSuffix(rel, ".mdx")+mdExt(rel)] = read(full)
		})
	}
}

func mdExt(rel string) string {
	if strings.HasSuffix(rel, ".mdx") {
		return ".md"
	}
	return ""
}

type qa struct{ question, answer string }

var (
	headingLine = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	questionish = regexp.MustCompile(`[?？]|^Q\s*\d*\s*[.:：、]|^Q\d+|如何|怎么|怎样|为什么|为何|是否|能否|可否|吗$`)
	qPrefix     = regexp.MustCompile(`^(\[[^\]]*\]\s*)?(Q\s*\d*\s*[.:：、]?\s*|\d+\s*[.、]\s*)?`)
	aPrefix     = regexp.MustCompile(`^\s*(\*\*)?A\s*[:：](\*\*)?\s*`)
)

// questions splits a FAQ page at its question headings: a heading of level allLevel when given,
// else any heading that reads as a question. The answer is the text up to the next heading of the
// same or a higher level; empty answers are skipped.
func questions(page string, allLevel int) []qa {
	lines := strings.Split(strings.ReplaceAll(page, "\r\n", "\n"), "\n")
	type heading struct{ line, level int; text string }
	var hs []heading
	fence := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
			continue
		}
		if m := headingLine.FindStringSubmatch(l); m != nil && !fence {
			hs = append(hs, heading{i, len(m[1]), m[2]})
		}
	}
	var out []qa
	for k, h := range hs {
		isQ := (allLevel != 0 && h.level == allLevel) || (allLevel == 0 && h.level >= 2 && questionish.MatchString(h.text))
		if !isQ {
			continue
		}
		end := len(lines)
		for _, next := range hs[k+1:] {
			if next.level <= h.level {
				end = next.line
				break
			}
		}
		answer := strings.TrimSpace(aPrefix.ReplaceAllString(strings.Join(lines[h.line+1:end], "\n"), ""))
		question := collapse(qPrefix.ReplaceAllString(strings.Trim(h.text, "*` "), ""))
		if len([]rune(answer)) < 20 || question == "" {
			continue
		}
		out = append(out, qa{question, answer})
	}
	return out
}

var exactPattern = regexp.MustCompile("`|Exception|Error|ERROR|errCode|error:|[A-Za-z0-9_.:/%\\-]{25,}")

func exactLike(q string) bool { return exactPattern.MatchString(q) }

// ---- S4: Nightingale alert rules -----------------------------------------------------------------

func buildS4() {
	seen := map[string]bool{}
	walkFiles(filepath.Join(raw, "nightingale", "integrations"), func(rel, full string) {
		if !strings.HasSuffix(rel, ".json") || !strings.Contains(rel, "/alerts/") {
			return
		}
		var v any
		if json.Unmarshal([]byte(read(full)), &v) != nil {
			return
		}
		component := strings.Split(rel, "/")[0]
		for _, r := range ruleObjects(v) {
			name, _ := r["name"].(string)
			note, _ := r["note"].(string)
			action := ""
			if a, ok := r["annotations"].(map[string]any); ok {
				action, _ = a["action"].(string)
			}
			if strings.TrimSpace(name) == "" || len([]rune(strings.TrimSpace(action))) < 10 {
				continue
			}
			expr, _ := json.Marshal(firstPresent(r, "rule_config", "prom_ql", "prom_qls"))
			key := sum(name + "\x00" + string(expr))
			if seen[key] {
				continue // the same rule for another collector (categraf / exporter / telegraf)
			}
			seen[key] = true
			p := fmt.Sprintf("s4/nightingale/%s/%s.md", component, key[:12])
			docs[p] = fmt.Sprintf("---\ntitle: 告警处置 %s\n---\n\n%s\n", key[:8], strings.TrimSpace(action))
			text := name
			if n := strings.TrimSpace(note); n != "" && n != name {
				text += "：" + n
			}
			lang := "en"
			if hasHan(name) || hasHan(note) {
				lang = "zh"
			}
			answers, subset := []string{p}, "s4-nightingale"
			if s1, ok := kubePrometheusAlerts[name]; ok {
				answers, subset = append(answers, s1...), "s4-cross" // the same alert name as kube-prometheus
			}
			add(query{ID: "s4-" + key[:12], Source: "s4", Subset: subset, Lang: lang, Text: collapse(text), Answers: answers, Scored: true})
		}
	})
}

func ruleObjects(v any) []map[string]any {
	switch t := v.(type) {
	case []any:
		var out []map[string]any
		for _, e := range t {
			if m, ok := e.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case map[string]any:
		for _, k := range []string{"rules", "data", "dat"} {
			if inner, ok := t[k]; ok {
				return ruleObjects(inner)
			}
		}
		if _, ok := t["name"]; ok {
			return []map[string]any{t}
		}
	}
	return nil
}

// ---- common --------------------------------------------------------------------------------------

var overlapTopics = regexp.MustCompile(`(?i)notready|not ready|节点|disk|磁盘|filesystem|文件系统|inode|mysql|连接数|redis|cert|证书|kafka|consumer.?lag|积压|消费延迟`)

func add(q query) {
	q.Overlap = overlapTopics.MatchString(q.Text)
	h := fnv.New32a()
	h.Write([]byte(strings.TrimSuffix(q.ID, "-name")))
	q.Smoke = h.Sum32()%10 == 0
	queries = append(queries, q)
}

func write() {
	if err := os.RemoveAll(out); err != nil {
		fail(err.Error())
	}
	corpusLines := make([]string, 0, len(docs))
	bytesBySource := map[string]int{}
	docsBySource := map[string]int{}
	for p, content := range docs {
		full := filepath.Join(out, "corpus", filepath.FromSlash(p))
		must(os.MkdirAll(filepath.Dir(full), 0o755))
		must(os.WriteFile(full, []byte(content), 0o644))
		corpusLines = append(corpusLines, p+"\t"+sum(content))
		src := strings.SplitN(p, "/", 2)[0]
		docsBySource[src]++
		bytesBySource[src] += len(content)
	}
	sort.Strings(corpusLines)
	sort.Slice(queries, func(i, j int) bool { return queries[i].ID < queries[j].ID })
	var jsonl strings.Builder
	for _, q := range queries {
		b, _ := json.Marshal(q)
		jsonl.Write(b)
		jsonl.WriteByte('\n')
	}
	must(os.WriteFile(filepath.Join(out, "queries.jsonl"), []byte(jsonl.String()), 0o644))

	type counts struct{ Total, Smoke, Sealed, Exact, Overlap int }
	bySubset := map[string]*counts{}
	for _, q := range queries {
		key := q.Subset + "/" + q.Lang
		c := bySubset[key]
		if c == nil {
			c = &counts{}
			bySubset[key] = c
		}
		c.Total++
		if q.Smoke {
			c.Smoke++
		} else {
			c.Sealed++
		}
		if q.Exact {
			c.Exact++
		}
		if q.Overlap {
			c.Overlap++
		}
	}
	snapshot := map[string]any{
		"queries_sha256": sum(jsonl.String()),
		"corpus_sha256":  sum(strings.Join(corpusLines, "\n")),
		"corpus_docs":    docsBySource,
		"corpus_bytes":   bytesBySource,
		"queries":        bySubset,
	}
	b, _ := json.MarshalIndent(snapshot, "", " ")
	must(os.WriteFile(filepath.Join(out, "snapshot.json"), b, 0o644))
	fmt.Println(string(b))
}

func walkFiles(root string, f func(rel, full string)) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		f(filepath.ToSlash(rel), p)
		return nil
	})
}

func read(f string) string {
	b, err := os.ReadFile(f)
	if err != nil {
		return ""
	}
	return string(b)
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func firstPresent(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return nil
}

func must(err error) {
	if err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "build:", msg)
	os.Exit(1)
}
