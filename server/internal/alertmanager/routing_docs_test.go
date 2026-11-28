package alertmanager

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// docExample returns the yaml block after <!-- alertmanager-example: name --> in docs/部署.md, with its
// placeholders filled the way an installation fills them.
func docExample(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/部署.md")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile("(?s)<!-- alertmanager-example: " + regexp.QuoteMeta(name) + " -->\\s*```yaml\\n(.*?)```")
	m := re.FindSubmatch(raw)
	if m == nil {
		t.Fatalf("docs/部署.md has no alertmanager-example %q", name)
	}
	return strings.NewReplacer("<Picus 地址>", "picus:8080", "<security.alert_webhook_token>", "token").Replace(string(m[1]))
}

// Each example in the deployment guide routes as the guide says it does, by Alertmanager's own route
// walk: what matters is where alerts go, not only that the YAML loads.
func TestDocumentedRoutesDeliverWhereTheGuideSays(t *testing.T) {
	cases := []struct {
		example string
		labels  map[string]string
		want    []string
	}{
		{"full", map[string]string{"alertname": "DiskFull", "severity": "warning"}, []string{"picus"}},
		{"full", map[string]string{"alertname": "ssh_root_login", "severity": "critical", "source": "picus"}, []string{"picus"}},
		{"conclusions_only", map[string]string{"alertname": "DiskFull", "severity": "warning"}, []string{"picus", "ops-email"}},
		{"conclusions_only", map[string]string{"alertname": "HighErrorRate", "severity": "critical"}, []string{"picus", "ops-oncall-im"}},
		{"conclusions_only", map[string]string{"alertname": "ssh_root_login", "source": "picus", "severity": "error"}, []string{"picus", "ops-email"}},
		{"conclusions_only", map[string]string{"alertname": "AnomalyHostLoadPerCore", "severity": "critical", "picus_shadow": "true"}, []string{"picus"}},
	}
	for _, c := range cases {
		routing, err := ParseRouting(docExample(t, c.example))
		if err != nil {
			t.Fatalf("%s: %v", c.example, err)
		}
		got := routing.Receivers(c.labels)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s %v: receivers %v, want %v (each once)", c.example, c.labels, got, c.want)
		}
		picus := 0
		for _, hit := range routing.Match(c.labels) {
			if hit.Picus {
				picus++
			}
			if c.labels["picus_shadow"] == "true" && !hit.SurePicus {
				t.Errorf("%s %v: shadow alert reaches %s, which is not surely Picus", c.example, c.labels, hit.Receiver)
			}
		}
		if c.labels["picus_shadow"] == "true" {
			if _, varying := routing.MatchFixed(c.labels); len(varying) > 0 {
				t.Errorf("%s: shadow routing reads %v, so it does not hold for every shadow alert", c.example, varying)
			}
		}
		if picus != 1 {
			t.Errorf("%s %v: reaches Picus %d times, want once", c.example, c.labels, picus)
		}
	}
}

// The example #247 reported: without the closing catch-all, an alert that only matches the Picus
// copy never reaches the default receiver. The route walk must see that.
func TestContinueDoesNotFallBackToTheRootReceiver(t *testing.T) {
	broken := strings.Replace(docExample(t, "conclusions_only"), "    - receiver: ops-email\n", "", 1)
	routing, err := ParseRouting(broken)
	if err != nil {
		t.Fatal(err)
	}
	if got := routing.Receivers(map[string]string{"alertname": "DiskFull"}); !slices.Equal(got, []string{"picus"}) {
		t.Fatalf("receivers %v: the route walk does not behave like Alertmanager's", got)
	}
}

// What a running Alertmanager reports at /api/v2/status hides every webhook URL: such a receiver may be
// Picus, so a route to it is not taken for "no route to Picus".
func TestHiddenWebhookURLsMayBePicus(t *testing.T) {
	routing, err := ParseRouting(`
route:
  receiver: picus
receivers:
  - name: picus
    webhook_configs: [{url: <secret>}]
`)
	if err != nil {
		t.Fatal(err)
	}
	if hits := routing.Match(map[string]string{"alertname": "x"}); len(hits) != 1 || !hits[0].Picus {
		t.Fatalf("hits %+v", hits)
	}
}

// Shadow alerts must reach Picus alone, so a hidden URL is Picus only with Picus's token file, and a
// receiver with any other integration is not.
func TestSurePicusReceivers(t *testing.T) {
	routing, err := ParseRouting(`
route:
  receiver: picus
  routes:
    - {receiver: picus, continue: true}
    - {receiver: echo, continue: true}
    - {receiver: visible, continue: true}
    - {receiver: mixed}
receivers:
  - name: picus
    webhook_configs:
      - url: <secret>
        http_config: {authorization: {type: Bearer, credentials_file: /etc/alertmanager/picus_webhook_token}}
  - name: echo
    webhook_configs: [{url: <secret>}]
  - name: visible
    webhook_configs: [{url: http://picus:8080/api/v1/incidents/alertmanager}]
  - name: mixed
    webhook_configs: [{url: http://picus:8080/api/v1/incidents/alertmanager}]
    email_configs: [{to: ops@example.com, from: am@example.com, smarthost: mail.example.com:25}]
`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, hit := range routing.Match(map[string]string{"alertname": "x"}) {
		got[hit.Receiver] = hit.SurePicus
	}
	want := map[string]bool{"picus": true, "echo": false, "visible": true, "mixed": false}
	if !maps.Equal(got, want) {
		t.Fatalf("sure Picus = %v, want %v", got, want)
	}
}
