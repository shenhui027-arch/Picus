package genui

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Max is the strict declared bound. Last is the final reachable tick, which
// can be lower than Max and admits the same floating-point noise as any tick.
type WhatIfGrid struct {
	Min, Max, Step, Last float64
}

func NewWhatIfGrid(ctrl map[string]any) (WhatIfGrid, bool) {
	lo, minOK := ctrl["min"].(float64)
	hi, maxOK := ctrl["max"].(float64)
	if !minOK || !maxOK || !isFiniteNumber(hi-lo) || hi <= lo {
		return WhatIfGrid{}, false
	}
	step, specified := ctrl["step"].(float64)
	if !specified {
		if _, exists := ctrl["step"]; exists {
			return WhatIfGrid{}, false
		}
		step = 1
		if hi-lo < 10 || lo != math.Trunc(lo) || hi != math.Trunc(hi) {
			// A decimal tick gives 100–999 intervals and keeps common integer
			// defaults reachable even for short ranges such as [1, 10].
			_, exponent, _ := strings.Cut(strconv.FormatFloat(hi-lo, 'e', -1, 64), "e")
			exp, _ := strconv.Atoi(exponent)
			step, _ = strconv.ParseFloat("1e"+strconv.Itoa(exp-2), 64)
		}
	}
	if !isFiniteNumber(step) || step <= 0 || lo+step == lo || hi-step == hi {
		return WhatIfGrid{}, false
	}
	grid := WhatIfGrid{Min: lo, Max: hi, Step: step}
	grid.Last = grid.tick(hi, false)
	return grid, true
}

// The input is decimal JSON. Work in decimal units, so e.g. .3/.1 is exactly
// three ticks. The control count and IEEE-754 exponents bound this arithmetic.
func (g WhatIfGrid) tick(value float64, nearest bool) float64 {
	decimal := func(v float64) *big.Rat {
		r, _ := new(big.Rat).SetString(strconv.FormatFloat(v, 'g', -1, 64))
		return r
	}
	lo, step := decimal(g.Min), decimal(g.Step)
	n := new(big.Rat).Sub(decimal(value), lo)
	n.Quo(n, step)
	if nearest {
		n.Add(n, big.NewRat(1, 2))
	}
	ticks := new(big.Int).Quo(n.Num(), n.Denom())
	n.SetInt(ticks)
	n.Mul(n, step).Add(n, lo)
	result, _ := n.Float64()
	return result
}

// Snap is for stored defaults. New inputs and user overrides must also pass
// Aligned, which only tolerates binary floating-point noise on a decimal tick.
func (g WhatIfGrid) Snap(value float64) float64 {
	return g.tick(min(g.Last, max(g.Min, value)), true)
}

func (g WhatIfGrid) Aligned(value float64) bool {
	if !isFiniteNumber(value) || value < g.Min || value > g.Max {
		return false
	}
	tick := g.Snap(value)
	return math.Abs(value-tick) <= min(g.Step/8, 4*0x1p-52*max(math.Abs(value), math.Abs(tick)))
}
