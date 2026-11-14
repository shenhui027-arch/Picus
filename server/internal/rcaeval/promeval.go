package rcaeval

import (
	"fmt"
	"math"
	"sort"
	"strconv"
)

const lookbackMs = 5 * 60 * 1000

var functions = map[string]bool{
	"rate": true, "increase": true, "delta": true, "irate": true,
	"last_over_time": true, "max_over_time": true, "min_over_time": true, "avg_over_time": true, "sum_over_time": true, "count_over_time": true,
	"timestamp": true, "histogram_quantile": true, "absent": true, "clamp_min": true, "clamp_max": true, "abs": true,
	"vector": true, "scalar": true, "time": true,
}

type vSample struct {
	lbls labels
	v    float64
	ts   int64 // the sample's own timestamp, for timestamp()
}

type vec []vSample

type mSeries struct {
	lbls labels
	ts   []int64
	vals []float64
}

type mat []mSeries

type evaluator struct {
	st    *store
	cache map[*selector][]*series
}

func newEvaluator(st *store) *evaluator {
	return &evaluator{st: st, cache: map[*selector][]*series{}}
}

func (ev *evaluator) match(s *selector) []*series {
	if out, ok := ev.cache[s]; ok {
		return out
	}
	candidates := ev.st.series
	for _, m := range s.matchers {
		if m.name == "__name__" && m.op == "=" {
			candidates = ev.st.byName[m.value]
		}
	}
	var out []*series
	for _, sr := range candidates {
		ok := true
		for _, m := range s.matchers {
			if !m.matches(sr.labels.get(m.name)) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, sr)
		}
	}
	ev.cache[s] = out
	return out
}

func typeName(v any) string {
	switch v.(type) {
	case float64:
		return "scalar"
	case vec:
		return "instant vector"
	case mat:
		return "range vector"
	}
	return "unknown"
}

func (ev *evaluator) eval(e pExpr, t int64) (any, error) {
	switch x := e.(type) {
	case *numberLit:
		return x.v, nil
	case *selector:
		tt := t - int64(x.offset*1000)
		if x.rng > 0 {
			from := tt - int64(x.rng*1000)
			var out mat
			for _, sr := range ev.match(x) {
				lo := sort.Search(len(sr.ts), func(i int) bool { return sr.ts[i] > from })
				hi := sort.Search(len(sr.ts), func(i int) bool { return sr.ts[i] > tt })
				if hi > lo {
					out = append(out, mSeries{sr.labels, sr.ts[lo:hi], sr.vals[lo:hi]})
				}
			}
			return out, nil
		}
		var out vec
		for _, sr := range ev.match(x) {
			i := sort.Search(len(sr.ts), func(i int) bool { return sr.ts[i] > tt }) - 1
			if i >= 0 && sr.ts[i] > tt-lookbackMs {
				out = append(out, vSample{sr.labels, sr.vals[i], sr.ts[i]})
			}
		}
		return out, nil
	case *unary:
		v, err := ev.eval(x.e, t)
		if err != nil {
			return nil, err
		}
		switch y := v.(type) {
		case float64:
			return -y, nil
		case vec:
			out := make(vec, len(y))
			for i, s := range y {
				out[i] = vSample{s.lbls.without("__name__"), -s.v, s.ts}
			}
			return out, nil
		}
		return nil, fmt.Errorf("unary minus needs a scalar or an instant vector, got %s", typeName(v))
	case *subquery:
		step := int64(x.step * 1000)
		var out mat
		index := map[string]int{}
		for at := (t - int64(x.rng*1000)) / step * step; at <= t; at += step {
			if at <= t-int64(x.rng*1000) {
				continue
			}
			v, err := ev.instant(x.e, at, "a subquery")
			if err != nil {
				return nil, err
			}
			for _, s := range v {
				key := s.lbls.key()
				i, ok := index[key]
				if !ok {
					i = len(out)
					index[key] = i
					out = append(out, mSeries{lbls: s.lbls})
				}
				out[i].ts = append(out[i].ts, at)
				out[i].vals = append(out[i].vals, s.v)
			}
		}
		return out, nil
	case *funcCall:
		return ev.call(x, t)
	case *aggregation:
		return ev.aggregate(x, t)
	case *binaryExpr:
		return ev.binary(x, t)
	}
	return nil, fmt.Errorf("unsupported expression %T", e)
}

func (ev *evaluator) instant(e pExpr, t int64, what string) (vec, error) {
	v, err := ev.eval(e, t)
	if err != nil {
		return nil, err
	}
	out, ok := v.(vec)
	if !ok {
		return nil, fmt.Errorf("%s: expected instant vector, got %s", what, typeName(v))
	}
	return out, nil
}

func (ev *evaluator) scalarArg(e pExpr, t int64, what string) (float64, error) {
	v, err := ev.eval(e, t)
	if err != nil {
		return 0, err
	}
	out, ok := v.(float64)
	if !ok {
		return 0, fmt.Errorf("%s: expected scalar, got %s", what, typeName(v))
	}
	return out, nil
}

func (ev *evaluator) call(f *funcCall, t int64) (any, error) {
	want := func(n int) error {
		if len(f.args) != n {
			return fmt.Errorf("%s: expected %d argument(s), got %d", f.name, n, len(f.args))
		}
		return nil
	}
	switch f.name {
	case "time":
		if err := want(0); err != nil {
			return nil, err
		}
		return float64(t) / 1000, nil
	case "vector":
		if err := want(1); err != nil {
			return nil, err
		}
		v, err := ev.scalarArg(f.args[0], t, f.name)
		if err != nil {
			return nil, err
		}
		return vec{{labels{}, v, t}}, nil
	case "scalar":
		if err := want(1); err != nil {
			return nil, err
		}
		v, err := ev.instant(f.args[0], t, f.name)
		if err != nil {
			return nil, err
		}
		if len(v) != 1 {
			return math.NaN(), nil
		}
		return v[0].v, nil
	case "rate", "increase", "delta", "irate", "last_over_time", "max_over_time", "min_over_time", "avg_over_time", "sum_over_time", "count_over_time":
		if err := want(1); err != nil {
			return nil, err
		}
		// A range selector, or a subquery (whose points sit on its own grid, with no offset).
		var offset, rng float64
		switch arg := f.args[0].(type) {
		case *selector:
			if arg.rng == 0 {
				return nil, fmt.Errorf("%s: expected a range vector selector such as metric[5m]", f.name)
			}
			offset, rng = arg.offset, arg.rng
		case *subquery:
			rng = arg.rng
		default:
			return nil, fmt.Errorf("%s: expected a range vector selector such as metric[5m]", f.name)
		}
		v, err := ev.eval(f.args[0], t)
		if err != nil {
			return nil, err
		}
		var out vec
		for _, s := range v.(mat) {
			value, ok := overTime(f.name, s, t-int64(offset*1000), rng)
			if !ok {
				continue
			}
			lbls := s.lbls
			if f.name != "last_over_time" {
				lbls = lbls.without("__name__")
			}
			out = append(out, vSample{lbls, value, t})
		}
		return out, nil
	case "timestamp":
		if err := want(1); err != nil {
			return nil, err
		}
		v, err := ev.instant(f.args[0], t, f.name)
		if err != nil {
			return nil, err
		}
		out := make(vec, len(v))
		for i, s := range v {
			out[i] = vSample{s.lbls.without("__name__"), float64(s.ts) / 1000, t}
		}
		return out, nil
	case "abs", "clamp_min", "clamp_max":
		n := 1
		if f.name != "abs" {
			n = 2
		}
		if err := want(n); err != nil {
			return nil, err
		}
		v, err := ev.instant(f.args[0], t, f.name)
		if err != nil {
			return nil, err
		}
		bound := 0.0
		if n == 2 {
			if bound, err = ev.scalarArg(f.args[1], t, f.name); err != nil {
				return nil, err
			}
		}
		out := make(vec, len(v))
		for i, s := range v {
			x := s.v
			switch f.name {
			case "abs":
				x = math.Abs(x)
			case "clamp_min":
				x = math.Max(x, bound)
			default:
				x = math.Min(x, bound)
			}
			out[i] = vSample{s.lbls.without("__name__"), x, t}
		}
		return out, nil
	case "absent":
		if err := want(1); err != nil {
			return nil, err
		}
		v, err := ev.instant(f.args[0], t, f.name)
		if err != nil {
			return nil, err
		}
		if len(v) > 0 {
			return vec{}, nil
		}
		lbls := labels{}
		if sel, ok := f.args[0].(*selector); ok {
			for _, m := range sel.matchers {
				if m.op == "=" && m.name != "__name__" {
					lbls = lbls.with(m.name, m.value)
				}
			}
		}
		return vec{{lbls, 1, t}}, nil
	case "histogram_quantile":
		if err := want(2); err != nil {
			return nil, err
		}
		q, err := ev.scalarArg(f.args[0], t, f.name)
		if err != nil {
			return nil, err
		}
		v, err := ev.instant(f.args[1], t, f.name)
		if err != nil {
			return nil, err
		}
		type group struct {
			lbls   labels
			bounds []float64
			counts []float64
		}
		groups := map[string]*group{}
		var order []string
		for _, s := range v {
			le, err := strconv.ParseFloat(s.lbls.get("le"), 64)
			if err != nil {
				continue // series without a usable le are ignored, as Prometheus does
			}
			lbls := s.lbls.without("le", "__name__")
			key := lbls.key()
			g := groups[key]
			if g == nil {
				g = &group{lbls: lbls}
				groups[key] = g
				order = append(order, key)
			}
			g.bounds = append(g.bounds, le)
			g.counts = append(g.counts, s.v)
		}
		out := vec{}
		for _, key := range order {
			g := groups[key]
			idx := make([]int, len(g.bounds))
			for i := range idx {
				idx[i] = i
			}
			sort.Slice(idx, func(a, b int) bool { return g.bounds[idx[a]] < g.bounds[idx[b]] })
			bounds, counts := make([]float64, len(idx)), make([]float64, len(idx))
			for i, j := range idx {
				bounds[i], counts[i] = g.bounds[j], g.counts[j]
			}
			out = append(out, vSample{g.lbls, bucketQuantile(q, bounds, counts), t})
		}
		return out, nil
	}
	return nil, fmt.Errorf("function %q is not supported by this stand-in", f.name)
}

// overTime evaluates a range function over the samples of one series in (t-rng, t].
func overTime(name string, s mSeries, t int64, rng float64) (float64, bool) {
	n := len(s.vals)
	if n == 0 {
		return 0, false
	}
	switch name {
	case "count_over_time":
		return float64(n), true
	case "last_over_time":
		return s.vals[n-1], true
	case "max_over_time", "min_over_time", "sum_over_time", "avg_over_time":
		acc := s.vals[0]
		sum := 0.0
		for _, v := range s.vals {
			sum += v
			if name == "max_over_time" && v > acc || name == "min_over_time" && v < acc {
				acc = v
			}
		}
		switch name {
		case "sum_over_time":
			return sum, true
		case "avg_over_time":
			return sum / float64(n), true
		}
		return acc, true
	case "irate":
		if n < 2 {
			return 0, false
		}
		last, prev := s.vals[n-1], s.vals[n-2]
		dt := float64(s.ts[n-1]-s.ts[n-2]) / 1000
		if dt <= 0 {
			return 0, false
		}
		inc := last - prev
		if last < prev {
			inc = last // the counter was reset
		}
		return inc / dt, true
	}
	return extrapolated(s, t, rng, name != "delta", name == "rate")
}

// extrapolated is the increase of a counter (or the change of a gauge, for delta) over the window,
// extrapolated towards the window's edges the way Prometheus does: counter resets are added back,
// the extension is capped near the edges, and a counter is not extrapolated below zero.
func extrapolated(s mSeries, t int64, rng float64, counter, perSecond bool) (float64, bool) {
	n := len(s.vals)
	if n < 2 {
		return 0, false
	}
	first, last := s.vals[0], s.vals[n-1]
	result := last - first
	if counter {
		prev := first
		for _, v := range s.vals[1:] {
			if v < prev {
				result += prev
			}
			prev = v
		}
	}
	rangeStart := float64(t)/1000 - rng
	rangeEnd := float64(t) / 1000
	firstT, lastT := float64(s.ts[0])/1000, float64(s.ts[n-1])/1000
	sampled := lastT - firstT
	if sampled <= 0 {
		return 0, false
	}
	toStart, toEnd := firstT-rangeStart, rangeEnd-lastT
	avg := sampled / float64(n-1)
	if counter && result > 0 && first >= 0 {
		if toZero := sampled * (first / result); toZero < toStart {
			toStart = toZero
		}
	}
	threshold := avg * 1.1
	interval := sampled
	if toStart < threshold {
		interval += toStart
	} else {
		interval += avg / 2
	}
	if toEnd < threshold {
		interval += toEnd
	} else {
		interval += avg / 2
	}
	result *= interval / sampled
	if perSecond {
		result /= rng
	}
	return result, true
}

func (ev *evaluator) aggregate(a *aggregation, t int64) (any, error) {
	v, err := ev.instant(a.expr, t, a.op)
	if err != nil {
		return nil, err
	}
	k := 0.0
	if a.hasParam {
		if k, err = ev.scalarArg(a.param, t, a.op); err != nil {
			return nil, err
		}
	}
	type group struct {
		lbls    labels
		samples []vSample
	}
	groups := map[string]*group{}
	var order []string
	for _, s := range v {
		var lbls labels
		switch {
		case a.without:
			lbls = s.lbls.without(append([]string{"__name__"}, a.by...)...)
		default:
			lbls = s.lbls.only(a.by)
		}
		key := lbls.key()
		g := groups[key]
		if g == nil {
			g = &group{lbls: lbls}
			groups[key] = g
			order = append(order, key)
		}
		g.samples = append(g.samples, s)
	}
	out := vec{}
	for _, key := range order {
		g := groups[key]
		switch a.op {
		case "topk", "bottomk":
			ss := append([]vSample(nil), g.samples...)
			sort.SliceStable(ss, func(i, j int) bool {
				if a.op == "topk" {
					return ss[i].v > ss[j].v || math.IsNaN(ss[j].v) && !math.IsNaN(ss[i].v)
				}
				return ss[i].v < ss[j].v || math.IsNaN(ss[j].v) && !math.IsNaN(ss[i].v)
			})
			n := int(k)
			if n > len(ss) {
				n = len(ss)
			}
			for _, s := range ss[:max(0, n)] {
				out = append(out, vSample{s.lbls, s.v, t})
			}
			continue
		}
		var value float64
		switch a.op {
		case "sum", "avg":
			for _, s := range g.samples {
				value += s.v
			}
			if a.op == "avg" {
				value /= float64(len(g.samples))
			}
		case "max", "min":
			value = math.NaN()
			for _, s := range g.samples {
				if math.IsNaN(value) || a.op == "max" && s.v > value || a.op == "min" && s.v < value {
					value = s.v
				}
			}
		case "count":
			value = float64(len(g.samples))
		case "group":
			value = 1
		}
		out = append(out, vSample{g.lbls, value, t})
	}
	return out, nil
}

func arith(op string, a, b float64) float64 {
	switch op {
	case "+":
		return a + b
	case "-":
		return a - b
	case "*":
		return a * b
	case "/":
		return a / b
	case "%":
		return math.Mod(a, b)
	case "^":
		return math.Pow(a, b)
	}
	return math.NaN()
}

func compare(op string, a, b float64) bool {
	switch op {
	case "==":
		return a == b
	case "!=":
		return a != b
	case "<":
		return a < b
	case ">":
		return a > b
	case "<=":
		return a <= b
	case ">=":
		return a >= b
	}
	return false
}

func (ev *evaluator) binary(b *binaryExpr, t int64) (any, error) {
	lv, err := ev.eval(b.lhs, t)
	if err != nil {
		return nil, err
	}
	rv, err := ev.eval(b.rhs, t)
	if err != nil {
		return nil, err
	}
	if _, ok := lv.(mat); ok {
		return nil, fmt.Errorf("binary expression must contain only scalar and instant vector types")
	}
	if _, ok := rv.(mat); ok {
		return nil, fmt.Errorf("binary expression must contain only scalar and instant vector types")
	}
	cmp := isComparison(b.op)
	ls, lScalar := lv.(float64)
	rs, rScalar := rv.(float64)
	if isSetOp(b.op) && (lScalar || rScalar) {
		return nil, fmt.Errorf("set operator %q not allowed in binary scalar expression", b.op)
	}
	switch {
	case lScalar && rScalar:
		if cmp {
			if !b.boolMod {
				return nil, fmt.Errorf("comparisons between scalars must use BOOL modifier")
			}
			if compare(b.op, ls, rs) {
				return 1.0, nil
			}
			return 0.0, nil
		}
		return arith(b.op, ls, rs), nil
	case lScalar || rScalar:
		v := lv
		if lScalar {
			v = rv
		}
		out := vec{}
		for _, s := range v.(vec) {
			l, r := s.v, rs
			if lScalar {
				l, r = ls, s.v
			}
			if cmp {
				ok := compare(b.op, l, r)
				switch {
				case b.boolMod:
					out = append(out, vSample{s.lbls.without("__name__"), b2f(ok), t})
				case ok:
					out = append(out, vSample{s.lbls, s.v, t})
				}
				continue
			}
			out = append(out, vSample{s.lbls.without("__name__"), arith(b.op, l, r), t})
		}
		return out, nil
	}
	lvec, rvec := lv.(vec), rv.(vec)
	sig := func(l labels) string {
		if b.on {
			return l.only(b.labels).key()
		}
		return l.without(append([]string{"__name__"}, b.labels...)...).key()
	}
	if isSetOp(b.op) {
		rset := map[string]bool{}
		for _, s := range rvec {
			rset[sig(s.lbls)] = true
		}
		out := vec{}
		switch b.op {
		case "and":
			for _, s := range lvec {
				if rset[sig(s.lbls)] {
					out = append(out, s)
				}
			}
		case "unless":
			for _, s := range lvec {
				if !rset[sig(s.lbls)] {
					out = append(out, s)
				}
			}
		default:
			lset := map[string]bool{}
			for _, s := range lvec {
				lset[sig(s.lbls)] = true
				out = append(out, s)
			}
			for _, s := range rvec {
				if !lset[sig(s.lbls)] {
					out = append(out, s)
				}
			}
		}
		return out, nil
	}
	right := map[string]vSample{}
	for _, s := range rvec {
		key := sig(s.lbls)
		if _, dup := right[key]; dup {
			return nil, fmt.Errorf("found duplicate series for the match group on the right hand-side of the operation; many-to-many matching not allowed: matching labels must be unique on one side")
		}
		right[key] = s
	}
	seen := map[string]bool{}
	out := vec{}
	for _, s := range lvec {
		key := sig(s.lbls)
		r, ok := right[key]
		if !ok {
			continue
		}
		if seen[key] {
			return nil, fmt.Errorf("found duplicate series for the match group on the left hand-side of the operation; many-to-many matching not allowed: matching labels must be unique on one side")
		}
		seen[key] = true
		lbls := s.lbls
		if !cmp || b.boolMod {
			lbls = lbls.without("__name__")
		}
		if b.on {
			lbls = lbls.only(b.labels)
		} else if b.ignoring {
			lbls = lbls.without(b.labels...)
		}
		if cmp {
			ok := compare(b.op, s.v, r.v)
			switch {
			case b.boolMod:
				out = append(out, vSample{lbls, b2f(ok), t})
			case ok:
				out = append(out, vSample{lbls, s.v, t})
			}
			continue
		}
		out = append(out, vSample{lbls, arith(b.op, s.v, r.v), t})
	}
	return out, nil
}

func b2f(ok bool) float64 {
	if ok {
		return 1
	}
	return 0
}
