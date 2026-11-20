package edge

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

func TestSecParamsMatchCatalog(t *testing.T) {
	seen := make(map[[2]string]bool)
	for _, rule := range hostrules.Builtin() {
		for _, param := range rule.Params {
			seen[[2]string{rule.ID, param.Name}] = true
			got, ok := secParamSpecs[rule.ID][param.Name]
			if !ok {
				t.Errorf("%s.%s is missing from Edge parameter specs", rule.ID, param.Name)
				continue
			}
			want := secParamSpec{param.Default, param.Range[0], param.Range[1]}
			if got != want {
				t.Errorf("%s.%s: Edge spec %+v, catalog spec %+v", rule.ID, param.Name, got, want)
			}
		}
	}
	for id, specs := range secParamSpecs {
		for name := range specs {
			if !seen[[2]string{id, name}] {
				t.Errorf("%s.%s is missing from the rule catalog", id, name)
			}
		}
	}
}

func TestSecParam(t *testing.T) {
	const id, name = hostrules.LoadExceedsCores, "ratio_min"
	cases := []struct {
		name   string
		params edgeproto.CheckParams
		want   float64
	}{
		{name: "missing", want: 2},
		{name: "unknown check and parameter", params: edgeproto.CheckParams{
			"unknown_check": {name: 42},
			id:              {"unknown_param": 42},
		}, want: 2},
		{name: "NaN", params: edgeproto.CheckParams{id: {name: math.NaN()}}, want: 2},
		{name: "positive infinity", params: edgeproto.CheckParams{id: {name: math.Inf(1)}}, want: 2},
		{name: "negative infinity", params: edgeproto.CheckParams{id: {name: math.Inf(-1)}}, want: 2},
		{name: "below minimum", params: edgeproto.CheckParams{id: {name: 0}}, want: 0.5},
		{name: "above maximum", params: edgeproto.CheckParams{id: {name: 101}}, want: 100},
		{name: "within range", params: edgeproto.CheckParams{id: {name: 1.75}}, want: 1.75},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := secParam(edgeproto.SecurityScanParams{CheckParams: tc.params}, id, name); got != tc.want {
				t.Fatalf("secParam = %g, want %g", got, tc.want)
			}
		})
	}
}

func TestSecParamUnknownSpec(t *testing.T) {
	for _, tc := range []struct{ label, id, name string }{
		{"unknown check", "unknown_check", "ratio_min"},
		{"unknown parameter", hostrules.LoadExceedsCores, "unknown_param"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected an unknown parameter spec to panic")
				}
			}()
			secParam(edgeproto.SecurityScanParams{}, tc.id, tc.name)
		})
	}
}

func TestSecParamsZombieProcesses(t *testing.T) {
	const proc = "/sample-proc"
	parent := os.Getpid() + 1
	files := map[string]string{
		fmt.Sprintf("%s/%d/stat", proc, parent): faStat(parent, "worker", 'S', 1, 0, 0, 0),
		fmt.Sprintf("%s/%d/comm", proc, parent): "worker\n",
	}
	for i := range 12 {
		pid := parent + i + 1
		files[fmt.Sprintf("%s/%d/stat", proc, pid)] = faStat(pid, "defunct", 'Z', parent, 0, 0, 0)
		files[fmt.Sprintf("%s/%d/comm", proc, pid)] = "defunct\n"
	}
	// The process check only needs the proc files, so the sample needs no namespace symlinks.
	env := secSample(t, files)
	env.proc = env.path(proc)
	const id = hostrules.ZombieProcesses

	if got := secRun(t, env, id); got.State != edgeproto.SecurityOK || !slices.Equal(secKeys(got), []string{"worker worker"}) || got.Items[0].Attrs["count"] != "12" {
		t.Fatalf("default threshold: %+v", got)
	}
	params := edgeproto.CheckParams{id: {"per_parent_min": 20}}
	if got := secRunWithParams(t, env, id, params); got.State != edgeproto.SecurityOK || len(got.Items) != 0 {
		t.Fatalf("raised per-parent threshold: %+v", got)
	}
	params[id]["total_min"] = 12
	if got := secRunWithParams(t, env, id, params); got.State != edgeproto.SecurityOK || !slices.Equal(secKeys(got), []string{"worker worker"}) {
		t.Fatalf("lowered total threshold: %+v", got)
	}
}

func TestSecParamsSSHBruteForce(t *testing.T) {
	const failure = "Nov 19 10:20:00 web sshd[20]: Failed password for root from 203.0.113.7 port 41000 ssh2\n"
	const id = hostrules.SSHBruteForce
	sample := func(failures int) *secEnv {
		return secSample(t, map[string]string{"/var/log/auth.log": strings.Repeat(failure, failures)})
	}
	if got := secRun(t, sample(19), id); got.State != edgeproto.SecurityOK || len(got.Items) != 0 {
		t.Fatalf("below default threshold: %+v", got)
	}
	if got := secRun(t, sample(20), id); got.State != edgeproto.SecurityOK || !slices.Equal(secKeys(got), []string{"203.0.113.7"}) || got.Items[0].Attrs["failed"] != "20" {
		t.Fatalf("at default threshold: %+v", got)
	}
	params := edgeproto.CheckParams{id: {"failed_min": 3}}
	if got := secRunWithParams(t, sample(3), id, params); got.State != edgeproto.SecurityOK || !slices.Equal(secKeys(got), []string{"203.0.113.7"}) || got.Items[0].Attrs["failed"] != "3" {
		t.Fatalf("lowered threshold: %+v", got)
	}
}

func TestSecParamsSSHLoginAfterFailures(t *testing.T) {
	const failure = "Nov 19 10:20:00 web sshd[20]: Failed password for root from 203.0.113.7 port 41000 ssh2\n"
	const accepted = "Nov 19 10:20:00 web sshd[20]: Accepted password for root from 203.0.113.7 port 41001 ssh2\n"
	const id = hostrules.SSHLoginAfterFailures
	sample := func(before, after int) *secEnv {
		log := strings.Repeat(failure, before) + accepted + strings.Repeat(failure, after)
		return secSample(t, map[string]string{"/var/log/auth.log": log})
	}
	if got := secRun(t, sample(9, 0), id); got.State != edgeproto.SecurityOK || len(got.Items) != 0 {
		t.Fatalf("below default threshold: %+v", got)
	}
	if got := secRun(t, sample(10, 0), id); got.State != edgeproto.SecurityOK || !slices.Equal(secKeys(got), []string{"203.0.113.7"}) || got.Items[0].Attrs["failed_before"] != "10" {
		t.Fatalf("at default threshold: %+v", got)
	}
	if got := secRun(t, sample(2, 20), id); got.State != edgeproto.SecurityOK || len(got.Items) != 0 {
		t.Fatalf("later failures must not count toward the threshold: %+v", got)
	}
	params := edgeproto.CheckParams{id: {"failed_min": 2}}
	got := secRunWithParams(t, sample(2, 20), id, params)
	if got.State != edgeproto.SecurityOK || !slices.Equal(secKeys(got), []string{"203.0.113.7"}) {
		t.Fatalf("lowered threshold: %+v", got)
	}
	if a := got.Items[0].Attrs; a["failed"] != "22" || a["failed_before"] != "2" {
		t.Fatalf("attrs: %v", a)
	}
}

func TestSecParamsLoadExceedsCores(t *testing.T) {
	const id = hostrules.LoadExceedsCores
	cases := []struct {
		name, load string
		params     edgeproto.CheckParams
		want       []string
	}{
		{name: "default", load: "3.00"},
		{name: "lower threshold", load: "3.00", params: edgeproto.CheckParams{id: {"ratio_min": 1.5}}, want: []string{"load"}},
		{name: "below clamped threshold", load: "198.00", params: edgeproto.CheckParams{id: {"ratio_min": 10000}}},
		{name: "at clamped threshold", load: "200.00", params: edgeproto.CheckParams{id: {"ratio_min": 10000}}, want: []string{"load"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const proc = "/sample-proc"
			env := secSample(t, map[string]string{
				proc + "/loadavg": tc.load + " 1.00 1.00 1/300 1234\n",
				proc + "/cpuinfo": "processor: 0\nprocessor: 1\n",
			})
			env.proc = env.path(proc)
			got := secRunWithParams(t, env, id, tc.params)
			if got.State != edgeproto.SecurityOK || !slices.Equal(secKeys(got), tc.want) {
				t.Fatalf("load check: %+v, want keys %q", got, tc.want)
			}
		})
	}
}

func TestSecParamsHelloFeature(t *testing.T) {
	if !slices.Contains(helloFeatures(DefaultMethods()), edgeproto.FeatureSecurityParams) {
		t.Fatal("hello does not name the security.params feature")
	}
}
