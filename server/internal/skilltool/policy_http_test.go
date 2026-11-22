package skilltool

import "testing"

func TestHTTPAllowlistedPaths(t *testing.T) {
	for _, path := range []string{
		"version", "health", "members", "leader", "stores", "store/1", "cluster/status", "config/schedule",
		"config/replicate", "schedulers", "operators", "hotspot/regions/read", "hotspot/regions/write", "hotspot/stores",
		"regions/check/miss-peer", "regions/check/extra-peer", "regions/check/down-peer", "regions/check/pending-peer",
		"regions/check/offline-peer", "regions/check/empty-region", "regions/check/learner-peer",
		"regions/check/oversized-region", "regions/check/undersized-region",
	} {
		if v := CheckBuiltin("tidb-pd", BuiltinHTTPGet, map[string]string{"path": "/pd/api/v1/" + path}); v != nil {
			t.Errorf("%s: %v", path, v)
		}
	}
	for _, path := range []string{"", "pd/api/v1/stores", "/pd/api/v1/config", "/pd/api/v1/store/1/../x",
		"/pd/api/v1/stores?x=1", "/pd/api/v1/stores#x", "/pd/api/v1/store/abc", "/pd/api/v1/store/%31",
		"/pd/api/v1//stores", "/pd/api/v1\\stores", "/pd/api/v1/store/1\n"} {
		if v := CheckBuiltin("tidb-pd", BuiltinHTTPGet, map[string]string{"path": path}); v == nil {
			t.Errorf("allowed %q", path)
		}
	}
	if v := CheckBuiltin("tidb-pd", BuiltinHTTPGet, map[string]string{"path": "/pd/api/v1/stores", "x": "1"}); v == nil {
		t.Fatal("allowed unspecified query key")
	}
	if v := CheckBuiltin("zookeeper", BuiltinFourLetter, map[string]string{"word": "ruok"}); v != nil {
		t.Errorf("ZooKeeper builtin: %v", v)
	}
	if v := CheckBuiltin("tidb-pd", BuiltinFourLetter, map[string]string{"word": "ruok"}); v == nil {
		t.Fatal("allowed ZooKeeper operation on PD")
	}
}

func TestHTTPTemplatePolicyAndRendering(t *testing.T) {
	tool := Tool{Name: "pd_hotspot", Component: "tidb-pd", Description: "Read PD hotspots.",
		Params: []Param{{Name: "kind", Type: TypeEnum, Required: true, Values: []string{"read", "write"}}},
		Builtin: &Builtin{Name: BuiltinHTTPGet, Args: map[string]string{"path": "/pd/api/v1/hotspot/regions/{{kind}}"}},
	}
	if problems := Check(Manifest{Version: ManifestVersion, Tools: []Tool{tool}}); len(problems) != 0 {
		t.Fatal(problems)
	}
	if v := CheckReadOnly(tool); v != nil {
		t.Fatal(v)
	}
	args, err := RenderBuiltin(tool.Builtin.Args, map[string]string{"kind": "write"}, "")
	if err != nil || args["path"] != "/pd/api/v1/hotspot/regions/write" {
		t.Fatalf("rendered %v, error %v", args, err)
	}
	if v := CheckBuiltin(tool.Component, tool.Builtin.Name, args); v != nil {
		t.Fatal(v)
	}
	tool.Params[0].Values = []string{"read", "other"}
	if v := CheckReadOnly(tool); v == nil {
		t.Error("allowed an invalid enum branch")
	}
	tool.Params = []Param{{Name: "id", Type: TypeInt, Required: true, Min: 0, Max: 100}}
	tool.Builtin.Args["path"] = "/pd/api/v1/store/{{id}}"
	if v := CheckReadOnly(tool); v != nil {
		t.Fatal(v)
	}
	tool.Params[0].Min = -1
	if v := CheckReadOnly(tool); v == nil {
		t.Error("allowed negative store ID")
	}
	tool.Builtin.Args["path"] = "{{id}}"
	if v := CheckReadOnly(tool); v == nil {
		t.Error("allowed a whole path placeholder")
	}
}
