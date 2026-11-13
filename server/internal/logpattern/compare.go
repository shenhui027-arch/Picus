package logpattern

import (
	"math"
	"sort"
)

func rank(templates []*Template, seconds [2]float64) []Ranked {
	var fault, baseline [2]float64
	for _, template := range templates {
		if template.Count[Baseline] > 0 {
			class := levelClass(template.Level)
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
		switch {
		case b == 0:
			item.Change, novelty = ChangeNew, 4
		case f == 0:
			if b < 10 || template.Estimated[Baseline] {
				continue
			}
			item.Change, novelty, n = ChangeGone, 1.5, b
		default:
			if seconds[Fault] > 0 && seconds[Baseline] > 0 {
				item.RateRatio = (f / seconds[Fault]) / (b / seconds[Baseline])
			}
			class := levelClass(template.Level)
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
		item.Score = levelWeight(template.Level) * novelty * (1 + math.Log10(1+n))
		result = append(result, item)
	}
	sort.SliceStable(result, func(i, j int) bool {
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

func levelClass(level string) int {
	if Severe(level) {
		return 1
	}
	return 0
}

func levelWeight(level string) float64 {
	switch level {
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
