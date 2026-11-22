package skillclient

import (
	"reflect"
	"strings"
	"testing"
)

func TestMySQLDefaultsOptions(t *testing.T) {
	target := testTarget("mysql", "database.example:3306")
	target.ClientConfig = []byte("[irrelevant]\ninit-command=no\n[client]\nuser = reader\npassword = \"say\\\"hi\" # comment\n" +
		"host=elsewhere\nport=1234\nsocket=/tmp/wrong\nprotocol=socket\nloose-custom=ignored\n" +
		"ssl_mode=VERIFY_IDENTITY\nssl-ca=/client/ca\n[mysql]\ndatabase=stats\n")
	target.ReadFile = func(name string) ([]byte, error) {
		if name != "/client/ca" {
			t.Fatalf("opened unexpected file %q", name)
		}
		return []byte("ca"), nil
	}
	got, err := mysqlDefaults(target)
	if err != nil {
		t.Fatal(err)
	}
	if got.user != "reader" || got.password != "say\"hi" || got.database != "stats" ||
		got.mode != "verify" || !got.identity || string(got.ca) != "ca" ||
		!reflect.DeepEqual(target.Secrets(), []string{"say\"hi"}) || target.Endpoints[0] != "database.example:3306" {
		t.Fatal("defaults were not applied as expected")
	}
	for _, tc := range []struct{ option, want string }{
		{"ssl-mode=PREFERRED", "skip-verify"},
		{"ssl=1", "skip-verify"},
		{"skip-ssl", "disable"},
		{"ssl=0", "disable"},
		{"ssl-verify-server-cert", "verify"},
	} {
		target.ClientConfig = []byte("[client]\n" + tc.option)
		got, err := mysqlDefaults(target)
		if err != nil || got.mode != tc.want {
			t.Errorf("%s: %s, %v", tc.option, got.mode, err)
		}
	}
}

func TestMySQLDefaultsRefusesUnsupportedOptions(t *testing.T) {
	for _, config := range []string{
		"[client]\ninit-command=bad-value",
		"!include bad-value",
		"[client]\nssl-mode=VERIFY_CA",
		"[client]\nssl-key=bad-value",
	} {
		_, err := mysqlDefaults(&Target{ClientConfig: []byte(config)})
		requireKind(t, err, KindConfig)
		if strings.Contains(err.Error(), "bad-value") {
			t.Fatal("error disclosed a configuration value")
		}
	}
}

