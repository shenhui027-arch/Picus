package logeval

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"sort"
	"time"
)

type scenarioWriter struct {
	s        Scenario
	r        *rand.Rand
	previous map[string]int64
}

var logZone = time.FixedZone("UTC+8", 8*60*60)

func build(name string, end time.Time) Scenario {
	seedName := name
	if name == "s18" {
		// Identical surrounding logs isolate whether a one-off cause reaches the model.
		seedName = "s15"
	}
	seed := sha256.Sum256([]byte(seedName))
	g := scenarioWriter{
		s: Scenario{Name: name, Start: end.Add(-30 * time.Minute), FaultAt: end.Add(-10 * time.Minute), End: end},
		r: rand.New(rand.NewPCG(binary.LittleEndian.Uint64(seed[:8]), binary.LittleEndian.Uint64(seed[8:16]))),
	}
	var services []string
	switch name {
	case "s1":
		services = g.errorRate()
	case "s2", "s3", "s4":
		services = g.pythonScenario()
	case "s5":
		services = g.stacks()
	case "s6":
		services = g.chinese()
	case "s7":
		services = g.noLevels()
	case "s8":
		services = g.longSQL()
	case "s9":
		services = g.firstVariable()
	case "s10":
		services = g.noise()
	case "s11":
		services = g.sharedPhrase()
	case "s12":
		services = g.longTailInfo()
	case "s13":
		services = g.accessOnly()
	case "s14":
		services = g.structuredJSON()
	case "s15":
		services = g.noisyRoot(false)
	case "s16":
		g.s.Start, g.s.FaultAt = end.Add(-210*time.Minute), end.Add(-3*time.Hour)
		g.s.End, g.s.Now = end.Add(-160*time.Minute), end
		g.s.ResolvedAt = g.s.FaultAt.Add(15 * time.Minute)
		services = g.pythonScenario()
		// Pin the historical span while leaving healthy traffic after recovery.
		g.gateway(g.s.Start)
		g.inventory(g.s.End)
	case "s17":
		services = g.exitCode()
	case "s18":
		services = g.noisyRoot(true)
	case "s19":
		services = g.quietChange()
	case "s20":
		services = g.roleChange()
	default:
		panic("logeval: unknown scenario " + name)
	}
	// s12 includes shared rare lines in its exact total rather than adding to its budget.
	if name != "s12" {
		g.rare(services)
	}
	// Stable ties preserve physical stack order; s9 deliberately exercises equal timestamps.
	sort.SliceStable(g.s.Lines, func(i, j int) bool { return g.s.Lines[i].NS < g.s.Lines[j].NS })
	last := make(map[string]int64)
	for i := range g.s.Lines {
		line := &g.s.Lines[i]
		if ns, ok := last[line.Service]; ok && line.NS <= ns && name != "s9" {
			line.NS = ns + 1
		}
		last[line.Service] = line.NS
	}
	sort.SliceStable(g.s.Lines, func(i, j int) bool { return g.s.Lines[i].NS < g.s.Lines[j].NS })
	if name == "s16" {
		g.s.End = time.Unix(0, g.s.Lines[len(g.s.Lines)-1].NS).In(end.Location())
	}
	return g.s
}

func (g *scenarioWriter) n(lo, hi int) int { return lo + g.r.IntN(hi-lo+1) }

func (g *scenarioWriter) pick(values ...string) string { return values[g.r.IntN(len(values))] }

func (g *scenarioWriter) host() string {
	return g.pick("web-alpha", "web-bravo", "web-charlie", "web-delta", "web-echo", "web-foxtrot", "web-golf", "web-hotel", "web-india", "web-juliet", "web-kilo", "web-lima")
}

func (g *scenarioWriter) tenant() string {
	return g.pick("acme", "globex", "initech", "umbrella", "hooli", "soylent", "stark", "wayne", "wonka", "oscorp", "aperture", "massive")
}

func (g *scenarioWriter) at(from, to time.Time) time.Time {
	return from.Add(time.Duration(g.r.Int64N(int64(to.Sub(from)))))
}

func (g *scenarioWriter) add(t time.Time, service, short, level, text string) {
	// Only baseline kinds gain word variables, leaving root evidence and Truth identities intact.
	switch g.s.Name + ":" + service + "/" + short {
	case "s2:pay-svc/charge", "s3:pay-svc/charge", "s16:pay-svc/charge", "s5:cart-svc/cart-loaded", "s8:report-svc/report-done", "s9:item-svc/loaded":
		text += " tenant=" + g.tenant()
	case "s2:inventory-svc/reserved", "s3:inventory-svc/reserved", "s16:inventory-svc/reserved", "s5:db-proxy/pool-status", "s8:db-audit/statement-ok", "s9:auth-svc/verified":
		text += " host=" + g.host()
	}
	ns := t.UnixNano()
	if g.s.Name == "s9" && level == "info" {
		if g.previous == nil {
			g.previous = make(map[string]int64)
		}
		if previous, ok := g.previous[service]; ok && g.r.IntN(100) == 0 {
			// Baseline pairs share a stream timestamp without duplicating their messages.
			ns = previous
		}
		g.previous[service] = ns
	}
	g.s.Lines = append(g.s.Lines, Line{NS: ns, Service: service, Level: level, Text: text, Truth: service + "/" + short})
}

func (g *scenarioWriter) burst(count int, from, to time.Time, service, short, level string, text func(time.Time) string) {
	for i := 0; i < count; i++ {
		t := g.at(from, to)
		g.add(t, service, short, level, text(t))
	}
}

func (g *scenarioWriter) meta(kind, note, alert, root, pattern, short string) {
	g.s.Kind, g.s.Note = kind, note
	g.s.AlertService, g.s.RootService, g.s.RootPattern = alert, root, pattern
	g.s.RootTruth = root + "/" + short
}

func stamp(t time.Time) string {
	return t.In(logZone).Format("2006-01-02T15:04:05.000-07:00")
}

func javaStamp(t time.Time) string {
	return t.In(logZone).Format("2006-01-02 15:04:05.000")
}

func goStamp(t time.Time) string {
	return t.In(logZone).Format("2006/01/02 15:04:05")
}

func accessStamp(t time.Time) string {
	return t.In(logZone).Format("02/Jan/2006:15:04:05 -0700")
}

func (g *scenarioWriter) ip() string {
	return fmt.Sprintf("10.%d.%d.%d", g.n(0, 9), g.n(0, 255), g.n(1, 254))
}

func (g *scenarioWriter) hex(n int) string {
	const digits = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = digits[g.r.IntN(len(digits))]
	}
	return string(b)
}

func jsonText(fields map[string]any) string {
	// encoding/json sorts string keys, so JSON field order cannot depend on map iteration.
	b, _ := json.Marshal(fields)
	return string(b)
}
