package edge

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// Made-up identifiers: no real host is described here.
const testContainerID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

var testSavedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// writeRestartState writes body as the state file of a fresh directory, last modified at testSavedAt.
func writeRestartState(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, restartStateFile)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, testSavedAt, testSavedAt); err != nil {
		t.Fatal(err)
	}
	return dir
}

func warnLog() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})), &buf
}

// checkResets asserts the state_reset gaps, in order, from the file's save time to about now.
func checkResets(t *testing.T, got []edgeproto.RestartGap, before time.Time, forms ...string) {
	t.Helper()
	if len(got) != len(forms) {
		t.Fatalf("resets = %+v, want one state_reset gap for each of %v", got, forms)
	}
	for i, g := range got {
		if g.Form != forms[i] || g.Reason != "state_reset" || !g.From.Equal(testSavedAt) || g.To.Before(before) || g.To.After(time.Now()) {
			t.Fatalf("reset %d = %+v, want %s state_reset from %v to now", i, g, forms[i], testSavedAt)
		}
	}
}

// One section of an otherwise readable file in an incompatible shape is reset alone: the resume
// point, the container counters and the give-up waiting for its recovery stay, the warning names
// the section, and the forms it served get a gap the platform will show.
func TestRestartStateResetsOnlyTheUnreadableSection(t *testing.T) {
	dir := writeRestartState(t, `{"version":1,
		"since":"2026-01-01T00:00:00Z","alive":"2026-01-02T03:04:00Z","acked":"2026-01-02T03:00:00Z",
		"containers":{"`+testContainerID+`":3},
		"units":{"app.service":1767225600},
		"journal_gave_up":{"worker.service":"2026-01-02T02:00:00Z"}}`)
	log, out := warnLog()
	before := time.Now()
	st := loadRestartState(dir, log).get()

	if !st.Since.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) || !st.Alive.Equal(time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)) ||
		!st.Acked.Equal(time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("since/alive/acked = %v %v %v, want them kept", st.Since, st.Alive, st.Acked)
	}
	if st.Containers[testContainerID] != 3 {
		t.Fatalf("containers = %v, want the counter kept", st.Containers)
	}
	if !st.JournalGaveUp["worker.service"].Equal(time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("journal_gave_up = %v, want the give-up kept", st.JournalGaveUp)
	}
	if len(st.Units) != 0 {
		t.Fatalf("units = %v, want the unreadable section reset", st.Units)
	}
	if !strings.Contains(out.String(), "level=WARN") || !strings.Contains(out.String(), "section=units") {
		t.Fatalf("log = %q, want a warning naming the units section", out.String())
	}
	checkResets(t, st.Resets, before, edgeproto.FormSystemd)
}

// A file of another version, or without one (the release candidates), is not migrated: nothing in
// it is used and every form gets a gap.
func TestRestartStateOtherVersionIsAGap(t *testing.T) {
	body := `"since":"2026-01-01T00:00:00Z","alive":"2026-01-02T03:04:00Z","containers":{"` + testContainerID + `":3}}`
	for name, file := range map[string]string{"unknown": `{"version":2,` + body, "missing": `{` + body} {
		t.Run(name, func(t *testing.T) {
			log, out := warnLog()
			before := time.Now()
			st := loadRestartState(writeRestartState(t, file), log).get()
			if !st.Since.IsZero() || !st.Alive.IsZero() || len(st.Containers) != 0 {
				t.Fatalf("state = %+v, want nothing kept from another version", st)
			}
			if st.Version != restartStateVersion {
				t.Fatalf("version = %d, want %d", st.Version, restartStateVersion)
			}
			if !strings.Contains(out.String(), "level=WARN") {
				t.Fatalf("log = %q, want a warning", out.String())
			}
			checkResets(t, st.Resets, before, edgeproto.FormSystemd, edgeproto.FormContainer, edgeproto.FormProcess)
		})
	}
}

// What this Edge writes it reads back unchanged, without a warning or a gap; a missing file is a
// first start, not a gap.
func TestRestartStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	log, out := warnLog()
	store := loadRestartState(dir, log)
	if st := store.get(); len(st.Resets) != 0 || st.Version != restartStateVersion {
		t.Fatalf("first start = %+v, want version %d and no gap", st, restartStateVersion)
	}
	down := time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)
	if err := store.update(func(st *restartState) {
		st.Since, st.Alive, st.Acked = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC), time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
		st.Containers = map[string]int{testContainerID: 3}
		st.ContainerOwners = map[string]string{testContainerID: "/run/test.sock"}
		st.Units = map[string]unitBaseline{"app.service": {Start: 1767225600, Mono: 42, Boot: "boot-a"}}
		st.Recorded = []string{"app.service"}
		st.JournalGaveUp = map[string]time.Time{"worker.service": down}
		st.UnitGaveUp = map[string]edgeproto.RestartRecord{"worker.service": {Form: edgeproto.FormSystemd, Object: "worker.service", DownAt: &down, GaveUp: true}}
		st.Resets = []edgeproto.RestartGap{{Form: edgeproto.FormSystemd, From: down, To: down.Add(time.Hour), Reason: "state_reset"}}
	}); err != nil {
		t.Fatal(err)
	}
	want := store.get()
	got := loadRestartState(dir, log).get()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read back %+v, want %+v", got, want)
	}
	if out.Len() != 0 {
		t.Fatalf("log = %q, want no warning", out.String())
	}
}
