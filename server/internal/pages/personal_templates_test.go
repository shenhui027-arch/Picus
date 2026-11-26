package pages

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

type personalRow func(...any) error

func (r personalRow) Scan(values ...any) error { return r(values...) }

type personalLookup struct {
	saved map[string]SlotSource
	key   string
}

func (p personalLookup) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	return personalRow(func(values ...any) error {
		if args[0] != int64(12) || args[1] != int64(42) {
			return pgx.ErrNoRows
		}
		*values[0].(*string) = "capacity-forecast"
		if p.key != "" {
			*values[0].(*string) = p.key
		}
		*values[1].(*int) = 1
		*values[2].(*map[string]SlotSource) = p.saved
		return nil
	})
}

func TestLoadPersonalTemplateMigratesKeyAndKeepsBindings(t *testing.T) {
	for _, tc := range []struct {
		old, key, slot string
		version        int
		source         SlotSource
	}{
		{"capacity-waterline", "capacity-forecast", "waterline", 2, prom("series.last")},
		{"before-after", "post-release-verify", "after", 1, platform("value")},
		{"service-error-spike", "service-health", "error_groups", 1, prom("vector.topk")},
		{"latency-degradation", "service-health", "p99", 1, prom("series.last")},
		{"error-latency-dual-axis", "service-health", "latency", 1, platform("series")},
	} {
		t.Run(tc.old, func(t *testing.T) {
			db := personalLookup{key: tc.old, saved: map[string]SlotSource{tc.slot: tc.source}}
			tpl, ok, err := LoadTemplate(context.Background(), db, 12, "personal:42")
			slot, found := templateSlot(tpl, tc.slot)
			if err != nil || !ok || tpl.Key != tc.key || tpl.Version != tc.version || !tpl.AssistantEligible ||
				!found || !slices.Equal(slot.Sources, []SlotSource{tc.source}) {
				t.Fatalf("migrated template: %q v%d, slot %+v, ok=%t, err=%v", tpl.Key, tpl.Version, slot, ok, err)
			}
		})
	}
}

func TestPersonalTemplatePinsLayoutAndBindsNewObservations(t *testing.T) {
	original, ok := templateVersion("capacity-forecast", 1)
	if !ok {
		t.Fatal("missing the published template revision")
	}
	old := map[string]Source{"E1": {Ref: "E1", Kind: "query_promql"}}
	saved := LayoutBindings(original, map[string]TemplateBinding{"forecast": {Ref: "E1", Pick: "series"}}, old)
	wire, err := json.Marshal(saved)
	if err != nil || string(wire) != `{"forecast":{"kind":"query_promql","pick":"series"}}` {
		t.Fatalf("personal template carries data or an old reference: %s (%v)", wire, err)
	}
	ctx := context.Background()
	db := personalLookup{saved: saved}
	if _, ok, err := LoadTemplate(ctx, db, 13, "personal:42"); ok || err != nil {
		t.Fatalf("another owner's template was accessible: %v, %v", ok, err)
	}
	tpl, ok, err := LoadTemplate(ctx, db, 12, "personal:42")
	if err != nil || !ok || tpl.Version != 1 {
		t.Fatalf("cannot load the pinned version: %+v (%v)", tpl, err)
	}
	fresh := Source{Ref: "E9", Kind: "query_promql", MinRole: "viewer",
		Result: json.RawMessage(`{"mode":"range","series":[{"samples":[[1,4],[3,8]]}]}`)}
	_, doc, _, _, _, issues := ExpandTemplateDraft(tpl, Draft{TemplateKey: "personal:42",
		Bindings: map[string]TemplateBinding{"forecast": {Ref: fresh.Ref, Pick: "series"}}}, map[string]Source{fresh.Ref: fresh}, true)
	if len(issues) != 0 || !slices.Equal(References(doc), []string{"E9"}) {
		t.Fatalf("new data did not bind to the saved layout: %+v %v", doc, issues)
	}
	if _, err := Resolve(doc, "en", map[string]Source{fresh.Ref: fresh}); err != nil {
		t.Fatal(err)
	}
}
