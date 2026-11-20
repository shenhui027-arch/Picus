package discover

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	filecatalog "picus/internal/catalog"
	"picus/internal/topology/catalog"
)

func TestComponentTrial(t *testing.T) {
	d, ok := filecatalog.Lookup(catalog.SiteDir)
	if !ok || d.Try == nil {
		t.Fatal("component trial is unavailable")
	}
	root := t.TempDir()
	for _, tc := range []struct {
		name, input, role, family, subtype, roleName, identity string
		hit, other                                             catalog.Hit
		ambiguous                                              []string
		ports                                                  []trialPort
		score                                                  int
	}{
		{
			name: "main class", input: `{"process":"java","main_class":"kafka.Kafka","ports":[9092,7777]}`,
			role: RoleMiddleware, family: "kafka", subtype: "kafka", identity: "process", score: 2,
			hit:   catalog.Hit{Family: "kafka", Field: "main_class", Value: "kafka.kafka"},
			ports: []trialPort{{Port: 9092, Use: "client", Declared: true}, {Port: 7777}},
		},
		{
			name: "image", input: `{"image":"registry.corp/starrocks/fe-ubuntu:3.3","ports":[9030]}`,
			role: RoleMiddleware, family: "starrocks", subtype: "starrocks_fe", roleName: "FE", identity: "image", score: 3,
			hit:   catalog.Hit{Family: "starrocks", Role: "FE", Field: "image", Value: "starrocks/fe-*"},
			ports: []trialPort{{Port: 9030, Use: "query", Declared: true}},
		},
		{
			name: "executable suffix", input: `{"process":"redis-server-2","ports":[6379]}`,
			role: RoleMiddleware, family: "redis", subtype: "redis", identity: "process", score: 2,
			hit:   catalog.Hit{Family: "redis", Field: "process_with_suffix", Value: "redis-server"},
			ports: []trialPort{{Port: 6379, Use: "client", Declared: true}},
		},
		{
			name: "port alone is not evidence of identity", input: `{"process":"java","ports":[9092]}`,
			other: catalog.Hit{Family: "kafka", Field: "port", Value: "9092"}, ports: []trialPort{{Port: 9092}},
		},
		{
			name: "label", input: `{"labels":{"picus.component":"STARROCKS","picus.role":"be"}}`,
			role: RoleMiddleware, family: "starrocks", subtype: "starrocks_be", roleName: "BE", identity: "label", score: 2,
			hit: catalog.Hit{Family: "starrocks", Role: "BE", Field: "label", Value: "BE"},
		},
		{
			name: "multiple families", input: `{"main_class":"kafka.Kafka","image":"starrocks/fe-ubuntu"}`,
			role: RoleMiddleware, family: "kafka", subtype: "kafka", identity: "process", score: 2,
			other:     catalog.Hit{Family: "starrocks", Role: "FE", Field: "image", Value: "starrocks/fe-*"},
			ambiguous: []string{"family"},
		},
		{
			name: "unknown role label", input: `{"labels":{"picus.component":"starrocks","picus.role":"unknown"}}`,
			role: RoleMiddleware, family: "starrocks", subtype: "starrocks", identity: "label", score: 2,
			hit: catalog.Hit{Family: "starrocks", Field: "label", Value: "starrocks"}, ambiguous: []string{"role", "label_role"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, err := d.Try(root, json.RawMessage(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			got := value.(recognitionTrial)
			if got.Role != tc.role || got.Family != tc.family || got.Subtype != tc.subtype ||
				got.RoleName != tc.roleName || got.Identity != tc.identity || got.Score != tc.score ||
				!slices.Equal(got.Ambiguous, tc.ambiguous) || !slices.Equal(got.Ports, tc.ports) {
				t.Errorf("unexpected trial: %+v", got)
			}
			if tc.hit != (catalog.Hit{}) && !slices.Contains(got.Hits, tc.hit) {
				t.Errorf("hits = %+v, missing %+v", got.Hits, tc.hit)
			}
			if tc.other != (catalog.Hit{}) && !slices.Contains(got.Others, tc.other) {
				t.Errorf("others = %+v, missing %+v", got.Others, tc.other)
			}
		})
	}
	for name, data := range map[string]struct{ input, field string }{
		"empty":     {`{}`, "process"},
		"only port": {`{"ports":[9092]}`, "process"},
		"bad port":  {`{"process":"java","ports":[65536]}`, "ports"},
		"long name": {`{"process":"` + strings.Repeat("中", 171) + `"}`, "process"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := d.Try(root, json.RawMessage(data.input))
			var input *filecatalog.TryInputError
			if !errors.As(err, &input) || input.Field != data.field {
				t.Fatalf("input error = %v, want field %q", err, data.field)
			}
		})
	}
}

func TestComponentTrialUsesCandidateCatalog(t *testing.T) {
	d, ok := filecatalog.Lookup(catalog.SiteDir)
	if !ok || d.Try == nil {
		t.Fatal("component trial is unavailable")
	}
	root := t.TempDir()
	dir := filepath.Join(root, catalog.SiteDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const rule = "trial-cache-server*"
	if err := os.WriteFile(filepath.Join(dir, "10-x.yaml"), []byte(`
family: trial-cache
kind: middleware
match: {process: ["trial-cache-server*"]}
ports: [{port: 12345, use: client}]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	active := catalog.Active()
	value, err := d.Try(root, json.RawMessage(`{"process":"trial-cache-ser","ports":[12345,12345]}`))
	if err != nil {
		t.Fatal(err)
	}
	got := value.(recognitionTrial)
	want := []catalog.Hit{
		{Family: "trial-cache", Field: "port", Value: "12345"},
		{Family: "trial-cache", Field: "process", Value: rule},
	}
	if got.Family != "trial-cache" || got.Role != RoleMiddleware || !slices.Equal(got.Hits, want) {
		t.Fatalf("trial = %+v, want hits %+v", got, want)
	}
	if catalog.Active() != active || catalog.Active().Kind("trial-cache") != "" {
		t.Fatal("trial changed the active catalog")
	}
}
