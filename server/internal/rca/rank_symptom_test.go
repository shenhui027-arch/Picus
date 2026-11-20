package rca

import (
	"strings"
	"testing"
	"time"
)

func TestRankSymptomDownstreamNameOrder(t *testing.T) {
	fault := Window{Start: t0, End: t0.Add(10 * time.Minute)}
	metric := func(name string, kind MetricKind, offset time.Duration) MetricOnset {
		start := fault.Start.Add(offset)
		return MetricOnset{Metric: name, Kind: kind, Onset: Onset{
			Status: StatusAnomalous, Direction: "up", Shape: ShapeStep, Score: 20,
			Start: start, End: start.Add(15 * time.Second), DetectedAt: start.Add(2 * time.Minute),
		}}
	}
	terminalError := func(name string) ErrorStat {
		return ErrorStat{Location: Location{Service: name}, Traces: 10, Share: 0.5, NormalShare: 0.125, NormalKnown: true}
	}
	type downstream struct {
		errorRate bool
		latency   bool
		start     time.Duration
		terminal  bool
	}
	errorOnly := downstream{errorRate: true}
	latencyOnly := downstream{latency: true, start: time.Minute}
	full := downstream{errorRate: true, latency: true}
	fullTerminal := downstream{errorRate: true, latency: true, start: time.Minute, terminal: true}
	partialTerminal := downstream{errorRate: true, terminal: true}

	type outcome struct {
		excluded, candidate        bool
		soft, partial, independent int
	}
	const nameTie = -1
	cases := []struct {
		name        string
		below       [2]downstream
		independent bool
		want        outcome
		cause       int
	}{
		{
			name:  "partial and full with terminal error",
			below: [2]downstream{errorOnly, fullTerminal},
			want:  outcome{excluded: true},
			cause: 1,
		},
		{
			name:  "terminal error outranks earlier full match",
			below: [2]downstream{full, fullTerminal},
			want:  outcome{excluded: true},
			cause: 1,
		},
		{
			name:  "full matches without terminal errors",
			below: [2]downstream{full, full},
			want:  outcome{candidate: true, soft: 1},
			cause: nameTie,
		},
		{
			name:  "partial matches explain different symptoms",
			below: [2]downstream{latencyOnly, errorOnly},
			want:  outcome{candidate: true, partial: 1},
			cause: 1,
		},
		{
			name:        "upstream has independent evidence",
			below:       [2]downstream{errorOnly, fullTerminal},
			independent: true,
			want:        outcome{candidate: true, independent: 1},
			cause:       1,
		},
		{
			name:  "terminal error supports only a partial match",
			below: [2]downstream{partialTerminal, full},
			want:  outcome{candidate: true, soft: 1},
			cause: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, upstream := range []string{"m-up", "0-up", "zzz-up"} {
				for _, names := range [][2]string{{"aaa", "zzz"}, {"zzz", "aaa"}} {
					t.Run(upstream+"/"+names[0]+"-"+names[1], func(t *testing.T) {
						up := ObjectSignals{Name: upstream, Kind: KindService, Onsets: []MetricOnset{
							metric("error_rate", MetricErrorRate, 2*time.Minute),
							metric("p99", MetricLatency, 2*time.Minute),
						}}
						// An observed, low-contrast error keeps Errors non-nil through edge merging.
						up.Errors = []ErrorStat{{Location: Location{Service: upstream}, Traces: 1, Share: 0.125, NormalShare: 0.0625, NormalKnown: true}}
						if tc.independent {
							up.Errors = []ErrorStat{terminalError(upstream)}
						}
						in := Input{
							Alert: "api", AlertAt: fault.Start.Add(5 * time.Minute), AlertHistory: -1, Fault: fault,
							Objects: []ObjectSignals{
								{Name: "api", Kind: KindService, Onsets: []MetricOnset{metric("error_rate", MetricErrorRate, 3*time.Minute)}},
								up,
							},
							Edges: []CallEdge{{Client: "api", Server: upstream}},
						}
						for i, spec := range tc.below {
							name := names[i]
							below := ObjectSignals{Name: name, Kind: KindService}
							if spec.errorRate {
								below.Onsets = append(below.Onsets, metric("error_rate", MetricErrorRate, spec.start))
							}
							if spec.latency {
								below.Onsets = append(below.Onsets, metric("p99", MetricLatency, spec.start))
							}
							if spec.terminal {
								below.Errors = []ErrorStat{terminalError(name)}
							}
							in.Objects = append(in.Objects, below)
							in.Edges = append(in.Edges, CallEdge{Client: upstream, Server: name})
						}

						result := Rank(in)
						var got outcome
						var reason string
						for _, excluded := range result.Excluded {
							if excluded.Object == upstream && excluded.Rule == "symptom" {
								got.excluded = true
								reason = excluded.Reason
							}
						}
						for _, candidate := range result.Candidates {
							if candidate.Object != upstream {
								continue
							}
							got.candidate = true
							for _, evidence := range candidate.Against {
								if evidence.Signal != "topology" {
									continue
								}
								switch {
								case strings.Contains(evidence.Text, "可能是传播的症状"):
									got.soft++
								case strings.Contains(evidence.Text, "只能解释部分症状"):
									got.partial++
								case strings.Contains(evidence.Text, "本对象还有独立证据"):
									got.independent++
								default:
									continue
								}
								reason = evidence.Text
							}
						}
						if got != tc.want {
							t.Fatalf("upstream outcome %+v, want %+v; symptom evidence %q", got, tc.want, reason)
						}

						wantCause := min(names[0], names[1])
						if tc.cause != nameTie {
							wantCause = names[tc.cause]
						}
						if !strings.HasPrefix(reason, "下游 "+wantCause+" ") {
							t.Errorf("symptom evidence %q, want downstream %q", reason, wantCause)
						}
					})
				}
			}
		})
	}
}
