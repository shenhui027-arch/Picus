package changeskill

import (
	"encoding/json"
	"testing"

	"picus/internal/actioncatalog"
)

// A draft's content digest is computed when it is saved and again when it is published, from the
// plan read back from the database: the JSON round trip must not change what is rendered.
func TestRenderSurvivesPlanRoundTrip(t *testing.T) {
	in := recordedPlanInput(t, "nginx",
		"yum localinstall -y --disablerepo='*' /var/lib/picus-edge/packages/nginx-1.26.1-2.el7.ngx.x86_64.rpm",
		"sed -i 's/^worker_processes .*/worker_processes  2;/' /etc/nginx/nginx.conf",
		"nginx -t",
		"systemctl restart nginx",
		"nginx -v",
	)
	plan := BuildPlan(in)
	for _, s := range plan.Steps {
		if s.Action == "config.apply" {
			plan.ConfigEdits = map[string]ConfigEdit{s.ID: {File: "nginx.conf", Format: actioncatalog.FormatNginx, Fields: `{"worker_processes":"2"}`}}
		}
	}
	v := ValidatePlan(ValidateInput{Plan: plan, Entry: in.Entry, Evidence: in.Evidence, SourceOutcome: "success", FromVersion: in.FromVersion, ToVersion: in.ToVersion})
	prov := Provenance{RevisionID: 3, Revision: 1, Steps: map[string][]int64{}, Gaps: map[string]int{}, OpenQuestions: v.Plan.OpenQuestions}
	saved, err := Render(v.Plan, prov)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(v.Plan)
	if err != nil {
		t.Fatal(err)
	}
	var back Plan
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	prov.OpenQuestions = back.OpenQuestions
	published, err := Render(back, prov)
	if err != nil {
		t.Fatal(err)
	}
	if Digest(saved) != Digest(published) {
		for name, data := range saved {
			if string(published[name]) != string(data) {
				t.Errorf("%s differs after the round trip:\n--- saved\n%s\n--- published\n%s", name, data, published[name])
			}
		}
	}
}
