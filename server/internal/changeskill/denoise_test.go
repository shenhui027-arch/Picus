package changeskill

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"picus/internal/changes"
)

func TestClassify(t *testing.T) {
	rules := Current()
	for _, tc := range []struct {
		component, line string
		class, program  string
		subcommand      string
		evidence        string
		compound        bool
		masked          bool
		paths           []string
	}{
		{"nginx", "", ClassBrowse, "", "", "", false, false, nil},
		{"nginx", "ls -la /etc/nginx", ClassBrowse, "ls", "", "", false, false, []string{"/etc/nginx"}},
		{"nginx", "cd /etc/nginx", ClassCwd, "cd", "", "", false, false, []string{"/etc/nginx"}},
		{"nginx", "sudo systemctl restart nginx", ClassWrite, "systemctl", "restart", "", false, false, nil},
		{"nginx", "systemctl status nginx", ClassObserve, "systemctl", "status", EvidenceHealth, false, false, nil},
		{"nginx", "/usr/sbin/nginx -t", ClassObserve, "nginx", "-t", EvidenceConfig, false, false, nil},
		{"nginx", "nginx -v", ClassObserve, "nginx", "-v", EvidenceVersion, false, false, nil},
		{"nginx", "nginx -s reload", ClassWrite, "nginx", "-s", "", false, false, nil},
		{"nginx", "rpm -q nginx", ClassObserve, "rpm", "-q", EvidenceVersion, false, false, nil},
		{"nginx", "yum install -y nginx-1.26.3", ClassWrite, "yum", "install", "", false, false, nil},
		{"nginx", "sed -i 's/a/b/' /etc/nginx/nginx.conf", ClassWrite, "sed", "", "", false, false, []string{"/etc/nginx/nginx.conf"}},
		{"nginx", "sed -n 1p /etc/nginx/nginx.conf", ClassObserve, "sed", "", "", false, false, []string{"/etc/nginx/nginx.conf"}},
		{"nginx", "ps aux | grep nginx", ClassObserve, "ps", "", "", true, false, nil},
		{"nginx", "cat a.conf > /etc/nginx/conf.d/a.conf", ClassWrite, "cat", "", "", true, false, []string{"/etc/nginx/conf.d/a.conf"}},
		{"nginx", "echo $(id)", ClassUnknown, "echo", "", "", true, false, nil},
		{"nginx", "systemctl daemon-reload && systemctl restart nginx", ClassWrite, "systemctl", "daemon-reload", "", true, false, nil},
		{"nginx", "sudo -i", ClassIdentity, "sudo", "", "", false, false, nil},
		{"nginx", "sudo su - root", ClassIdentity, "su", "", "", false, false, nil},
		{"nginx", "vim /etc/nginx/nginx.conf", ClassEdit, "vim", "", "", false, false, []string{"/etc/nginx/nginx.conf"}},
		{"nginx", "curl -s -H 'Authorization: Bearer [REDACTED]' http://127.0.0.1/", ClassObserve, "curl", "", "", false, true, nil},
		{"nginx", "curl -X POST http://127.0.0.1/api", ClassWrite, "curl", "", "", false, false, nil},
		{"nginx", "frobnicate --now", ClassUnknown, "frobnicate", "", "", false, false, nil},
		{"redis", "redis-cli -h 127.0.0.1 -p 6379 CONFIG SET maxmemory 1gb", ClassWrite, "redis-cli", "CONFIG SET", "", false, false, nil},
		{"redis", "redis-cli -h 127.0.0.1 info server", ClassObserve, "redis-cli", "info", EvidenceVersion, false, false, nil},
		{"redis", "redis-cli -p 6379 config get maxmemory", ClassObserve, "redis-cli", "config get", "", false, false, nil},
		{"redis", "redis-cli", ClassIdentity, "redis-cli", "", "", false, false, nil},
		{"redis", "redis-server --version", ClassObserve, "redis-server", "--version", EvidenceVersion, false, false, nil},
		{"kafka", "kafka-topics.sh --bootstrap-server 127.0.0.1:9092 --describe", ClassObserve, "kafka-topics.sh", "", EvidenceHealth, false, false, nil},
		{"kafka", "kafka-topics.sh --bootstrap-server 127.0.0.1:9092 --create --topic t", ClassWrite, "kafka-topics.sh", "", "", false, false, nil},
		{"kafka", "kafka-configs.sh --bootstrap-server 127.0.0.1:9092 --alter --add-config retention.ms=1", ClassWrite, "kafka-configs.sh", "", "", false, false, nil},
		{"kafka", "kafka-console-consumer.sh --topic t", ClassIdentity, "kafka-console-consumer.sh", "", "", false, false, nil},
		// The common rules apply whatever the component.
		{"kafka", "rm -rf /tmp/x", ClassWrite, "rm", "", "", false, false, []string{"/tmp/x"}},
	} {
		got := Classify(tc.line, rules, tc.component)
		if got.Class != tc.class || got.Program != tc.program || got.Subcommand != tc.subcommand ||
			got.Evidence != tc.evidence || got.Compound != tc.compound || got.Masked != tc.masked ||
			!slices.Equal(got.Paths, tc.paths) {
			t.Errorf("%s %q = %+v", tc.component, tc.line, got)
		}
	}
}

func TestClassifyNeverPanics(t *testing.T) {
	rules := Current()
	for _, line := range []string{`'`, `"`, `\`, `$(`, "`", "a | | b", ";;;", "sudo", "sudo -u", "redis-cli -h", "\x00", "a\nb"} {
		_ = Classify(line, rules, "nginx")
	}
}

func TestMatchAction(t *testing.T) {
	rules := Current()
	nginx, ok := rules.Component("nginx")
	if !ok {
		t.Fatal("no nginx entry")
	}
	for line, want := range map[string]string{
		"systemctl restart nginx": "restart",
		"service nginx restart":   "restart",
		"nginx -s reload":         "reload-signal",
		"systemctl reload nginx":  "reload",
		"nginx -s stop":           "",
		"cp /etc/nginx/nginx.conf /etc/nginx/nginx.conf.bak": "backup-config",
		"cp /root/a /root/b":                    "",
		"yum install -y nginx-1.26.3":           "switch-package",
		"sed -i 's/a/b/' /etc/nginx/nginx.conf": "apply-config",
		"vim /etc/nginx/nginx.conf":             "apply-config",
		"vim /root/notes":                       "",
		"rm -rf /etc/nginx/../shadow":           "",
	} {
		mapping, ok := MatchAction(Classify(line, rules, "nginx"), nginx)
		if got := mapping.Name; ok != (want != "") || got != want {
			t.Errorf("%q -> %q (%v), want %q", line, got, ok, want)
		}
	}
}

// timeline is a two-host NGINX upgrade as PR 1 would record it.
func timeline() (DenoiseInput, map[int64]string) {
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	ok, failed := 0, 1
	ev := func(id int64, session int64, device int64, seq int, sec int, command string, exit *int) changes.Event {
		return changes.Event{ID: id, WindowID: session / 100, SessionID: session, DeviceID: device, Seq: seq,
			Kind: changes.KindCommand, StartedAt: t0.Add(time.Duration(sec) * time.Second), Command: command, ExitCode: exit}
	}
	events := []changes.Event{
		ev(1, 101, 11, 1, 1, "ls", &ok),
		ev(2, 101, 11, 2, 2, "cd /etc/nginx", &ok),
		ev(3, 101, 11, 3, 3, "nginx -v", &ok),
		ev(4, 101, 11, 4, 4, "cat /etc/nginx/nginx.conf", &ok),
		ev(5, 101, 11, 5, 5, "cp /etc/nginx/nginx.conf /etc/nginx/nginx.conf.bak", &ok),
		ev(6, 101, 11, 6, 6, "yum install -y nginx-1.26.3", &failed),
		ev(7, 101, 11, 7, 7, "yum install -y nginx-1.26.3", &ok),
		ev(8, 101, 11, 8, 8, "nginx -v", &ok),
		ev(9, 101, 11, 9, 9, "nginx -v", &ok),
		ev(10, 101, 11, 10, 10, "systemctl restart nginx", &ok),
		ev(11, 101, 11, 11, 11, "systemctl status nginx", &ok),
		ev(12, 101, 11, 12, 12, "vim /etc/nginx/nginx.conf", &ok),
		ev(13, 101, 11, 13, 13, "sudo -i", &ok),
		ev(14, 101, 11, 14, 14, "curl -s -H 'Authorization: Bearer [REDACTED]' http://127.0.0.1/", &ok),
		ev(15, 101, 11, 15, 15, "cat /var/log/nginx/error.log | grep -c error", &ok),
		ev(16, 101, 11, 16, 16, "echo ok > /tmp/check.txt", &ok),
		{ID: 17, WindowID: 2, SessionID: 201, DeviceID: 12, Seq: 1, Kind: changes.KindGap, Gap: changes.GapHookUnavailable, StartedAt: t0.Add(20 * time.Second)},
		ev(18, 202, 12, 1, 30, "systemctl restart nginx", &ok),
		ev(19, 202, 12, 2, 31, "systemctl restart nginx", nil),
	}
	starts := map[int64]time.Time{101: t0, 201: t0.Add(20 * time.Second), 202: t0.Add(25 * time.Second)}
	// Where each event must land: step index, "fold:<reason>", "side:<reason>", "repeat:<index>" or "gap".
	want := map[int64]string{
		1: "fold:" + FoldBrowse, 2: "fold:" + FoldCwd, 3: "step:1", 4: "step:2", 5: "step:3",
		6: "side:" + SideFailedAttempt, 7: "step:4", 8: "step:5", 9: "repeat:5", 10: "step:6", 11: "step:7",
		12: "step:8", 13: "step:9", 14: "step:10", 15: "fold:" + FoldObserve, 16: "side:" + SideTempFile,
		17: "gap", 18: "step:11", 19: "step:12",
	}
	return DenoiseInput{Events: events, SessionStarts: starts, Component: "nginx"}, want
}

func TestDenoise(t *testing.T) {
	in, _ := timeline()
	got := Denoise(in, Current())
	type expect struct {
		event    int64
		kind     string
		mapping  string
		action   string
		reasons  []string
		review   bool
		offsetMs int64
	}
	for i, e := range []expect{
		{3, CandidateCheck, "", "", []string{ReasonEvidence}, false, 3000},
		{4, CandidateCheck, "", "", []string{ReasonPrecheck}, false, 4000},
		{5, CandidateWrite, "backup-config", "config.backup", nil, false, 5000},
		{7, CandidateWrite, "switch-package", "package.switch_version", []string{ReasonRetried}, false, 7000},
		{8, CandidateCheck, "", "", []string{ReasonEvidence, ReasonPostcheck}, false, 8000},
		{10, CandidateWrite, "restart", "service.restart", nil, false, 10000},
		{11, CandidateCheck, "", "", []string{ReasonEvidence, ReasonPostcheck}, false, 11000},
		{12, CandidateManual, "apply-config", "config.apply", []string{ReasonEdit}, true, 12000},
		{13, CandidateManual, "", "", []string{ReasonIdentity}, true, 13000},
		{14, CandidateManual, "", "", []string{ReasonMasked}, true, 14000},
		// The second host's restart is not merged with the first host's.
		{18, CandidateWrite, "restart", "service.restart", nil, false, 5000},
		// A write without an exit code is kept for review, not merged as a repeat.
		{19, CandidateWrite, "restart", "service.restart", []string{ReasonNoExitCode}, true, 6000},
	} {
		if i >= len(got.Steps) {
			t.Fatalf("only %d steps: %+v", len(got.Steps), got.Steps)
		}
		s := got.Steps[i]
		if s.Index != i+1 || s.Ref.EventID != e.event || s.Kind != e.kind || s.Mapping != e.mapping ||
			s.Action != e.action || !slices.Equal(s.Reasons, e.reasons) || s.NeedsReview != e.review || s.Ref.OffsetMs != e.offsetMs {
			t.Errorf("step %d = %+v, want %+v", i+1, s, e)
		}
	}
	if len(got.Steps) != 12 {
		t.Errorf("%d steps, want 12", len(got.Steps))
	}
	if s := got.Steps[4]; len(s.Repeats) != 1 || s.Repeats[0].EventID != 9 {
		t.Errorf("repeats of nginx -v: %+v", s.Repeats)
	}
	if s := got.Steps[3]; s.Cwd != "/etc/nginx" {
		t.Errorf("cwd from the folded cd: %q", s.Cwd)
	}
	if len(got.Side) != 2 || got.Side[0].Ref.EventID != 6 || got.Side[0].RetriedBy != 4 || got.Side[1].Reason != SideTempFile {
		t.Errorf("side: %+v", got.Side)
	}
	if len(got.Gaps) != 1 || got.Gaps[0].Gap != changes.GapHookUnavailable || got.Gaps[0].Ref.OffsetMs != 0 {
		t.Errorf("gaps: %+v", got.Gaps)
	}
}

// Every event lands exactly once: the review page shows each record once with what became of it.
func TestDenoiseCoversEveryEvent(t *testing.T) {
	in, want := timeline()
	got := Denoise(in, Current())
	seen := map[int64]string{}
	add := func(id int64, where string) {
		if prev, dup := seen[id]; dup {
			t.Errorf("event %d in %s and %s", id, prev, where)
		}
		seen[id] = where
	}
	for _, s := range got.Steps {
		add(s.Ref.EventID, "step:"+strconv.Itoa(s.Index))
		for _, r := range s.Repeats {
			add(r.EventID, "repeat:"+strconv.Itoa(s.Index))
		}
	}
	for _, f := range got.Folded {
		add(f.Ref.EventID, "fold:"+f.Reason)
	}
	for _, s := range got.Side {
		add(s.Ref.EventID, "side:"+s.Reason)
	}
	for _, g := range got.Gaps {
		add(g.Ref.EventID, "gap")
	}
	for id, where := range want {
		if seen[id] != where {
			t.Errorf("event %d in %q, want %q", id, seen[id], where)
		}
	}
	if len(seen) != len(in.Events) {
		t.Errorf("%d events placed, %d given", len(seen), len(in.Events))
	}
}

// A failed write never retried is the change's failure point: it stays on the main path.
func TestDenoiseKeepsUnretriedFailure(t *testing.T) {
	failed := 1
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	in := DenoiseInput{Component: "nginx", SessionStarts: map[int64]time.Time{1: t0}, Events: []changes.Event{
		{ID: 1, SessionID: 1, DeviceID: 1, Seq: 1, Kind: changes.KindCommand, StartedAt: t0.Add(time.Second), Command: "yum install -y nginx-1.26.3", ExitCode: &failed},
		{ID: 2, SessionID: 1, DeviceID: 1, Seq: 2, Kind: changes.KindCommand, StartedAt: t0.Add(2 * time.Second), Command: "tail -n 50 /var/log/yum.log", ExitCode: new(int)},
	}}
	got := Denoise(in, Current())
	if len(got.Steps) != 2 || got.Steps[0].Kind != CandidateWrite || !slices.Contains(got.Steps[1].Reasons, ReasonFailureCause) || len(got.Side) != 0 {
		t.Errorf("%+v", got)
	}
}

// A check that throws its output away (curl -o /dev/null) is not a write of the change.
func TestDenoiseDiscardedOutputIsNotAWrite(t *testing.T) {
	ok := 0
	t0 := time.Date(2026, 11, 27, 9, 26, 0, 0, time.UTC)
	in := DenoiseInput{Component: "nginx", SessionStarts: map[int64]time.Time{4: t0}, Events: []changes.Event{{
		ID: 7, WindowID: 6, SessionID: 4, DeviceID: 2, Seq: 1, Kind: changes.KindCommand, StartedAt: t0.Add(time.Minute),
		Command: `curl -s -o /dev/null -w '%{http_code}\n' localhost:18080; nginx -v`, ExitCode: &ok,
	}}}
	got := Denoise(in, Current())
	for _, s := range got.Steps {
		if s.Kind == CandidateWrite {
			t.Fatalf("discarded output became a write step: %+v", s)
		}
	}
	if len(got.Side) != 1 || got.Side[0].Reason != SideTempFile {
		t.Fatalf("side = %+v, steps = %+v", got.Side, got.Steps)
	}
}
