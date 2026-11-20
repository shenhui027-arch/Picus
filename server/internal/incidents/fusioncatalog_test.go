package incidents

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"picus/internal/catalog"
	"picus/internal/catalog/catalogtest"
)

func TestTryFusionUsesCandidateRules(t *testing.T) {
	beforeEnv := tryEnv.Swap(nil)
	t.Cleanup(func() { tryEnv.Store(beforeEnv) })
	before := currentFusion()
	root := writeFusionSite(t, map[string]string{"x.yaml": "name: host-faults\nhost_rules: [Disk*]\n"})
	value, err := tryFusion(root, []byte(`{
		"a":{"labels":{"alertname":"DiskFull","host":"node-1"}},
		"b":{"labels":{"alertname":"HostDown","host":"node-1"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	got := value.(fusionTryResult)
	if got.Topology != "none" || got.A.Rule != "DiskFull" || !got.A.HostRule ||
		got.A.ObjectKind != ObjectHost || got.A.Object != "node-1" || got.A.Placed {
		t.Fatalf("unexpected host preview: %+v", got)
	}
	if currentFusion() != before || before.hostRule("DiskFull") {
		t.Fatal("try changed the active rules")
	}

	value, err = tryFusion(root, []byte(`{
		"a":{"labels":{"pod":"checkout-1","deployment":"checkout","namespace":"shop"}},
		"b":{"labels":{"pod":"checkout-2","deployment":"checkout","namespace":"shop"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	got = value.(fusionTryResult)
	if !slices.ContainsFunc(got.Reasons, func(r Reason) bool {
		return r.Code == "peer_label" && r.Params["label"] == "deployment"
	}) {
		t.Fatalf("missing peer_label: %+v", got)
	}
	_, err = tryFusion(root, []byte(`{"a":{},"b":{"labels":{}}}`))
	var invalid *catalog.TryInputError
	if !errors.As(err, &invalid) {
		t.Fatalf("missing labels: %v", err)
	}
}

// Every built-in entry carries samples, and they hold for the built-in catalog.
func TestFusionCatalogSamples(t *testing.T) {
	files, err := loadFusionBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	rules, err := mergeFusion(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	catalogtest.RunSamples(t, files, func(e fusionEntry) []fusionSample { return e.Samples }, rules.check)
}

// The built-in catalog gives fusion the lists it always had, in the same order.
func TestFusionCatalogBuiltinLists(t *testing.T) {
	r := currentFusion()
	if !slices.Equal(r.hostRules, []string{"Host*", "Node*"}) ||
		!slices.Equal(r.peerLabels, []string{"replicaset", "replica_set", "statefulset", "deployment"}) ||
		!slices.Equal(r.sharedLabels, []string{"instance", "job", "namespace", "cluster", "env", "environment"}) {
		t.Fatalf("%+v", *r)
	}
}

func writeFusionSite(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, fusionDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Site entries add to a built-in entry of their name, or are entries of their own; each list keeps
// its order and takes new values at its end, once.
func TestFusionCatalogSiteAdditions(t *testing.T) {
	root := writeFusionSite(t, map[string]string{
		"10-host.yaml": `
name: host-faults
host_rules: ["Machine*", "Host*"]
samples:
  - {rule: MachineDown, expect_host_rule: true}
  - {rule: HostDown, expect_host_rule: true}
`,
		"20-rollout.yaml": `
- name: rollouts
  peer_labels: [rollout]
  shared_labels: [region, job]
  samples:
    - {label: rollout, expect_peer: true, expect_shared: false}
`,
	})
	activate, err := buildFusion(root)
	if err != nil {
		t.Fatal(err)
	}
	before := currentFusion()
	activate()
	t.Cleanup(func() { activeFusion.Store(before) })
	r := currentFusion()
	if !slices.Equal(r.hostRules, []string{"Host*", "Node*", "Machine*"}) ||
		!slices.Equal(r.peerLabels, []string{"replicaset", "replica_set", "statefulset", "deployment", "rollout"}) ||
		!slices.Equal(r.sharedLabels, []string{"instance", "job", "namespace", "cluster", "env", "environment", "region"}) {
		t.Fatalf("%+v", *r)
	}
	// Fusion reads the active catalog.
	it := &fusionItem{onHost: true, Labels: map[string]string{"alertname": "MachineDown"}}
	if !(fuser{}).hostFault(it) {
		t.Fatal("a site host rule was not applied")
	}
}

// What is wrong is reported with the file and field path, and nothing changes.
func TestFusionCatalogSiteErrors(t *testing.T) {
	root := writeFusionSite(t, map[string]string{
		"a.yaml": `
- name: bad
  host_rules: ["Host[", ""]
  peer_labels: [" pod"]
  samples:
    - {rule: HostDown}
    - {label: x, rule: y, expect_host_rule: true}
- name: ""
  shared_labels: [x]
- name: empty
`,
	})
	if _, err := buildFusion(root); err == nil {
		t.Fatal("accepted")
	} else {
		for _, want := range []string{"a.yaml:$[0].host_rules[0]", "a.yaml:$[0].host_rules[1]", "a.yaml:$[0].peer_labels[0]",
			"a.yaml:$[0].samples[0]", "a.yaml:$[0].samples[1]", "a.yaml:$[1].name", "a.yaml:$[2] "} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("missing %q in %v", want, err)
			}
		}
	}
	root = writeFusionSite(t, map[string]string{"a.yaml": "name: x\nhost_rules: [\"*\"]\nsamples:\n  - {rule: MySQLDown, expect_host_rule: false}\n"})
	if _, err := buildFusion(root); err == nil || !strings.Contains(err.Error(), "a.yaml:$.samples[0]") {
		t.Fatalf("sample: %v", err)
	}
	root = writeFusionSite(t, map[string]string{"a.yaml": "name: x\nhost_rule: [\"*\"]\n"})
	if _, err := buildFusion(root); err == nil || !strings.Contains(err.Error(), "host_rule") {
		t.Fatalf("unknown field: %v", err)
	}
	// Every domain error is prefixed with its domain by catalog.Check.
	if err := catalog.Check(root); err == nil || !strings.Contains(err.Error(), "告警融合（fusion/）") {
		t.Fatalf("check: %v", err)
	}
}
