package logpattern

import (
	"math"
	"sort"
)

// quietServiceLines is the most lines a service may write in the fault window, having written none in
// the baseline, for what it wrote to rank right after severe changes: a component that is normally
// silent (a configuration or feature-flag service, a coordinator) and speaks up during a fault is
// usually reporting a change, a reload, a file written, a role taken, in one or two info lines that
// volume alone would bury under the templates of resumed traffic.
const quietServiceLines = 3

func rankWith(templates []*Template, seconds [2]float64, opts RankOptions) []Ranked {
	var fault, baseline [2]float64
	serviceFault := make(map[string]float64)
	serviceBaseline := make(map[string]float64)
	for _, template := range templates {
		serviceFault[template.Service] += template.Count[Fault]
		serviceBaseline[template.Service] += template.Count[Baseline]
		if template.Count[Baseline] > 0 {
			class := templateClass(template)
			fault[class] += template.Count[Fault]
			baseline[class] += template.Count[Baseline]
		}
	}
	var result []Ranked
	for _, template := range templates {
		f, b := template.Count[Fault], template.Count[Baseline]
		if f == 0 && b == 0 {
			continue
		}
		item := Ranked{Template: template}
		novelty, n := 0.0, f
		if template.Estimated[Fault] {
			n = float64(template.Seen[Fault])
		}
		switch {
		case b == 0:
			item.Change, novelty = ChangeNew, 4
			if opts.BaselineUnread[templateClass(template)] {
				item.Change, novelty = ChangeUnseen, 1.5
			} else if serviceBaseline[template.Service] == 0 && serviceFault[template.Service] <= quietServiceLines {
				item.Quiet = true
			}
		case f == 0:
			if b < 10 {
				continue
			}
			item.Change, novelty, n = ChangeGone, 1.5, b
			if template.Estimated[Baseline] {
				n = float64(template.Seen[Baseline])
			}
			if opts.FaultUnread[templateClass(template)] {
				item.Change, novelty = ChangeUnread, 0.5
			}
		default:
			if seconds[Fault] > 0 && seconds[Baseline] > 0 {
				item.RateRatio = (f / seconds[Fault]) / (b / seconds[Baseline])
			}
			class := templateClass(template)
			restF, restB := fault[class]-f, baseline[class]-b
			odds, z := 0.0, 0.0
			if restF < 1 && restB < 1 {
				odds = item.RateRatio
				if seconds[Baseline] > 0 && seconds[Fault] > 0 {
					k := seconds[Fault] / seconds[Baseline]
					z = (f - b*k) / math.Sqrt(f+b*k*k)
				}
			} else {
				odds = ((f + 0.5) / (restF + 0.5)) / ((b + 0.5) / (restB + 0.5))
				if fault[class] > 0 && baseline[class] > 0 {
					p1, p2 := f/fault[class], b/baseline[class]
					pooled := (f + b) / (fault[class] + baseline[class])
					variance := pooled * (1 - pooled) * (1/fault[class] + 1/baseline[class])
					if variance > 0 {
						z = (p1 - p2) / math.Sqrt(variance)
					}
				}
			}
			if item.RateRatio >= 1.5 && odds >= 3 && f >= 10 && z >= 3 {
				item.Change, novelty = ChangeSurge, math.Min(odds, 12)/3
			} else {
				item.Change, novelty = ChangeSteady, 0.2
			}
		}
		item.Score = levelWeight(template) * novelty * (1 + math.Log10(1+n))
		result = append(result, item)
	}
	sort.SliceStable(result, func(i, j int) bool {
		if a, b := rankTier(result[i]), rankTier(result[j]); a != b {
			return a < b
		}
		if result[i].Score != result[j].Score {
			return result[i].Score > result[j].Score
		}
		if result[i].FirstNS != result[j].FirstNS {
			return result[i].FirstNS < result[j].FirstNS
		}
		return result[i].ID() < result[j].ID()
	})
	return result
}

func rankTier(item Ranked) int {
	if item.SevereLike() && (item.Change == ChangeNew || item.Change == ChangeSurge) {
		return 0
	}
	if item.Quiet {
		return 1
	}
	if item.Change == ChangeSteady {
		return 3
	}
	return 2
}

func templateClass(template *Template) int {
	if template.SevereLike() {
		return 1
	}
	return 0
}

func levelWeight(template *Template) float64 {
	if template.Level == LevelUnknown && template.Suspect {
		return 2
	}
	switch template.Level {
	case LevelFatal:
		return 4
	case LevelError:
		return 3
	case LevelWarn:
		return 2
	case LevelDebug, LevelTrace:
		return 0.5
	default:
		return 1
	}
}
