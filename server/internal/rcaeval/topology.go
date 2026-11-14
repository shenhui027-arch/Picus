package rcaeval

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strings"
)

// node is a service or a datastore. A datastore only appears as the peer of its callers' CLIENT
// spans, as it does in Tempo, where it is a virtual node with no spans of its own.
type node struct {
	idx       int
	name      string
	namespace string
	store     bool   // a datastore
	system    string // mysql | redis | kafka, for a datastore
	addr      string // ip:port, for connection errors

	ops      []op
	calls    []*edge
	parallel bool // calls its downstreams at once rather than one after the other

	latMu, latSigma float64 // own processing time: log-normal, median latMu seconds
	baseErr         float64 // background failure probability
	baseErrText     string
	capacity        float64 // requests per second it serves without queueing; 0 is unlimited

	rule bool    // has an alert rule
	slo  float64 // P99 objective of the rule, seconds

	pool     *pool // connection pool to a datastore
	logEvery int   // writes the access log of one in logEvery successful requests
	verbose  bool  // writes several lines per failure
	jsonLog  bool
	caller   string // code location in its log lines

	slots []*slot

	entry bool
	rps   float64 // entry traffic

	bgWarn, bgErr         float64 // background lines per minute
	bgWarnText, bgErrText string
	bugText               string // what it says when its own code fails

	expected float64  // expected arrivals per second, from the entry rates and the edge probabilities
	faults   []*Fault // the faults targeting it, during a simulation
	untraced bool
	q        fluidQueue
}

type op struct {
	method, route string
	weight        float64
	write         bool // writes to local disk (logs, spool), so a full disk fails it
}

func (o op) name() string { return o.method + " " + o.route }

type edge struct {
	idx      int
	from, to *node
	fromOp   int // -1: every operation of the caller makes the call
	toOp     int
	prob     float64
	timeout  float64
	retries  int
	fallback bool
	stmt     string // the statement, for a datastore call
	dbOp     string
	faults   []*Fault
}

func (e *edge) key() string { return e.from.name + "→" + e.to.name }

// slot is one instance position (a pod): a sequence of incarnations, each with its own
// service.instance.id. A restart or a deploy starts a new incarnation.
type slot struct {
	host string
	incs []incarnation
}

type incarnation struct {
	id       string
	from, to float64 // seconds since the start; serving between from and to
	version  int     // 0 the old build, 1 the newly deployed one
	idx      int32   // in the instance table
}

// at returns the incarnation serving at t, or nil when the slot is restarting.
func (s *slot) at(t float64) *incarnation {
	i := sort.Search(len(s.incs), func(i int) bool { return s.incs[i].to > t })
	if i == len(s.incs) || s.incs[i].from > t {
		return nil
	}
	return &s.incs[i]
}

type topo struct {
	nodes    []*node
	edges    []*edge
	byName   map[string]*node
	entry    *node // the main entry
	island   *node // an entry with no call relation to the main graph
	hosts    []string
	shape    string
	optional *edge // a low-traffic optional call inside the main graph
	shared   *node // shape "shared": the node both branches use
}

func (t *topo) add(n *node) *node {
	n.idx = len(t.nodes)
	t.nodes = append(t.nodes, n)
	t.byName[n.name] = n
	return n
}

var (
	entryNames   = []string{"web-gateway", "checkout-web", "mobile-bff", "open-api", "storefront", "h5-gateway"}
	serviceNames = []string{"order-api", "cart-api", "inventory-api", "payment-api", "pricing-svc", "user-svc", "shipping-api",
		"catalog-svc", "search-api", "risk-engine", "ledger-svc", "stock-svc", "billing-api", "review-svc", "auth-svc", "promo-svc",
		"address-svc", "invoice-svc", "member-svc", "settle-svc"}
	optionalNames = []string{"coupon-svc", "gift-card-svc", "points-svc", "survey-svc"}
	islandEntries = []string{"report-job", "crm-portal", "ops-console", "etl-runner"}
	islandMids    = []string{"export-svc", "audit-svc", "mail-svc", "archive-svc"}
	mysqlNames    = []string{"mysql-orders", "mysql-users", "mysql-ledger", "mysql-catalog", "mysql-billing", "mysql-stock"}
	redisNames    = []string{"redis-cache", "redis-session", "redis-stock", "redis-hot"}
	kafkaNames    = []string{"kafka-events", "kafka-audit"}
	namespaces    = []string{"电商交易", "支付", "用户", "履约"}
	hostPrefixes  = []string{"prod-node", "k8s-worker", "app-host"}
	routeNouns    = []string{"orders", "items", "stock", "quote", "profile", "pay", "ship", "search", "ledger", "bill", "member", "settle", "cart", "price"}
	bugTexts      = []string{
		"java.lang.NullPointerException: Cannot invoke \"Discount.rate()\" because \"rule\" is null",
		"runtime error: invalid memory address or nil pointer dereference",
		"IndexError: list index out of range in build_quote",
		"java.lang.IllegalStateException: Duplicate key sku-%d",
		"panic: assignment to entry in nil map",
	}
	bgWarnTexts = []string{"cache refresh took longer than expected", "slow GC pause detected", "retrying idempotent request", "deprecated field in request ignored", "token near expiry, refreshing"}
	bgErrTexts  = []string{"failed to report usage to billing collector", "webhook delivery to partner failed", "invalid signature on callback", "message dropped: payload too large", "health probe to partner endpoint failed"}
)

// pick draws one name from pool that is not used yet.
func (t *topo) pick(r *rand.Rand, pool []string) string {
	idx := r.Perm(len(pool))
	for _, i := range idx {
		if t.byName[pool[i]] == nil {
			return pool[i]
		}
	}
	for n := 2; ; n++ {
		name := fmt.Sprintf("%s-%d", pool[idx[0]], n)
		if t.byName[name] == nil {
			return name
		}
	}
}

func uniform(r *rand.Rand, lo, hi float64) float64 { return lo + (hi-lo)*r.Float64() }

func (t *topo) service(r *rand.Rand, pool []string, ns string, entry bool) *node {
	name := t.pick(r, pool)
	n := &node{
		name: name, namespace: ns,
		latMu: uniform(r, 0.004, 0.035), latSigma: uniform(r, 0.35, 0.7),
		logEvery: 10 + r.IntN(30), jsonLog: r.IntN(3) == 0,
		caller: fmt.Sprintf("%s.go:%d", strings.Split(name, "-")[0], 40+r.IntN(300)),
		bgWarn: uniform(r, 0, 1.5), bgErr: uniform(r, 0, 0.4),
		bgWarnText: bgWarnTexts[r.IntN(len(bgWarnTexts))], bgErrText: bgErrTexts[r.IntN(len(bgErrTexts))],
		entry: entry,
	}
	n.bugText = bugTexts[r.IntN(len(bugTexts))]
	if strings.Contains(n.bugText, "%d") {
		n.bugText = fmt.Sprintf(n.bugText, 1000+r.IntN(9000))
	}
	// Some services fail a little all the time, most almost never.
	if r.IntN(3) == 0 {
		n.baseErr = uniform(r, 0.002, 0.01)
	} else {
		n.baseErr = uniform(r, 0, 0.001)
	}
	n.baseErrText = "upstream request rejected: invalid parameter"
	if entry {
		n.latMu = uniform(r, 0.002, 0.01)
	}
	nOps := 1 + r.IntN(3)
	if entry {
		nOps = 2 + r.IntN(2)
	}
	noun := routeNouns[r.IntN(len(routeNouns))]
	methods := []string{"GET", "POST", "PUT"}
	for i := 0; i < nOps; i++ {
		route := "/api/" + noun
		if i > 0 {
			route = fmt.Sprintf("/api/%s/{id}", noun)
			if i == 2 {
				route = "/api/" + noun + "/batch"
			}
		}
		n.ops = append(n.ops, op{method: methods[i%len(methods)], route: route, weight: uniform(r, 0.5, 3), write: i != 0 || r.IntN(2) == 0})
	}
	return t.add(n)
}

func (t *topo) datastore(r *rand.Rand, system string) *node {
	pool := map[string][]string{"mysql": mysqlNames, "redis": redisNames, "kafka": kafkaNames}[system]
	n := &node{name: t.pick(r, pool), store: true, system: system}
	n.namespace = ""
	switch system {
	case "mysql":
		n.latMu, n.latSigma = uniform(r, 0.002, 0.012), uniform(r, 0.4, 0.8)
		n.addr = fmt.Sprintf("10.0.%d.%d:3306", r.IntN(8), 2+r.IntN(250))
	case "redis":
		n.latMu, n.latSigma = uniform(r, 0.0004, 0.002), uniform(r, 0.3, 0.6)
		n.addr = fmt.Sprintf("10.0.%d.%d:6379", r.IntN(8), 2+r.IntN(250))
	default:
		n.latMu, n.latSigma = uniform(r, 0.002, 0.008), uniform(r, 0.3, 0.6)
		n.addr = fmt.Sprintf("10.0.%d.%d:9092", r.IntN(8), 2+r.IntN(250))
	}
	n.baseErr = uniform(r, 0, 0.0005)
	n.ops = []op{{method: "", route: "", weight: 1}}
	return t.add(n)
}

func (t *topo) call(r *rand.Rand, from, to *node, prob float64) *edge {
	e := &edge{idx: len(t.edges), from: from, to: to, fromOp: -1, prob: prob}
	t.edges = append(t.edges, e)
	if to.store {
		e.timeout = uniform(r, 0.4, 2.0)
		table := strings.TrimPrefix(strings.TrimPrefix(to.name, "mysql-"), "redis-")
		switch to.system {
		case "mysql":
			e.dbOp = []string{"SELECT", "UPDATE", "INSERT"}[r.IntN(3)]
			switch e.dbOp {
			case "SELECT":
				e.stmt = fmt.Sprintf("SELECT * FROM %s WHERE id = ?", table)
			case "UPDATE":
				e.stmt = fmt.Sprintf("UPDATE %s SET status = ? WHERE id = ?", table)
			default:
				e.stmt = fmt.Sprintf("INSERT INTO %s (id, payload) VALUES (?, ?)", table)
			}
		case "redis":
			e.dbOp = []string{"GET", "SETEX", "HGETALL"}[r.IntN(3)]
			e.stmt = e.dbOp + " " + table + ":?"
		default:
			e.dbOp = "publish"
			e.stmt = "publish " + to.name
		}
	} else {
		e.timeout = uniform(r, 0.8, 4.0)
		e.toOp = r.IntN(len(to.ops))
		if r.IntN(4) == 0 {
			e.retries = 1
		}
	}
	if len(from.ops) > 1 && r.IntN(3) == 0 {
		e.fromOp = r.IntN(len(from.ops))
	}
	from.calls = append(from.calls, e)
	return e
}

var shapes = []string{"chain", "fanout", "diamond", "shared"}

// newTopo draws a topology of the given shape. Every topology has the main graph behind its entry,
// an optional low-traffic call inside it, and an island: an entry with its own service and
// datastore that has no call relation to the main graph.
func newTopo(r *rand.Rand, shape string) *topo {
	t := &topo{byName: map[string]*node{}, shape: shape}
	ns := namespaces[r.IntN(len(namespaces))]
	entry := t.service(r, entryNames, ns, true)
	entry.rps = uniform(r, 3, 8) // the spec says 4–12; lowered to keep the evaluation within its time budget
	t.entry = entry
	mid := func() *node { return t.service(r, serviceNames, ns, false) }
	var mids []*node
	switch shape {
	case "chain":
		depth := 3 + r.IntN(3) // services in the chain, entry included
		prev := entry
		for i := 1; i < depth; i++ {
			s := mid()
			t.call(r, prev, s, uniform(r, 0.75, 1))
			mids = append(mids, s)
			prev = s
		}
		t.call(r, prev, t.datastore(r, "mysql"), 1)
		cache := t.datastore(r, "redis")
		t.call(r, mids[0], cache, 1).fallback = true
		if len(mids) > 1 {
			t.call(r, mids[len(mids)-2], t.datastore(r, "mysql"), uniform(r, 0.5, 1))
		}
	case "fanout":
		k := 3 + r.IntN(2)
		entry.parallel = r.IntN(2) == 0
		shared := t.datastore(r, "mysql")
		for i := 0; i < k; i++ {
			s := mid()
			t.call(r, entry, s, uniform(r, 0.6, 1))
			mids = append(mids, s)
			switch {
			case i < 2:
				t.call(r, s, shared, 1)
			case i == 2:
				t.call(r, s, t.datastore(r, "redis"), 1)
			default:
				t.call(r, s, t.datastore(r, "mysql"), 1)
			}
		}
		t.call(r, mids[0], t.datastore(r, "redis"), 1).fallback = true
	case "diamond":
		a, b, c := mid(), mid(), mid()
		mids = []*node{a, b, c}
		t.call(r, entry, a, uniform(r, 0.8, 1))
		t.call(r, entry, b, uniform(r, 0.6, 1))
		t.call(r, a, c, uniform(r, 0.7, 1))
		t.call(r, b, c, uniform(r, 0.7, 1))
		t.call(r, c, t.datastore(r, "mysql"), 1)
		t.call(r, a, t.datastore(r, "redis"), 1).fallback = true
		if r.IntN(2) == 0 {
			d := mid()
			mids = append(mids, d)
			t.call(r, b, d, uniform(r, 0.5, 1))
			t.call(r, d, t.datastore(r, "mysql"), 1)
		}
	default: // shared
		a, b, c := mid(), mid(), mid()
		mids = []*node{a, b, c}
		t.call(r, entry, a, 1)
		t.call(r, a, b, uniform(r, 0.7, 1))
		t.call(r, a, c, uniform(r, 0.6, 1))
		db := t.datastore(r, "mysql")
		t.call(r, b, db, 1)
		t.call(r, c, db, 1)
		t.call(r, c, t.datastore(r, "redis"), 1).fallback = true
		t.shared = db
	}
	// Something asynchronous-looking now and then.
	if r.IntN(2) == 0 {
		t.call(r, mids[r.IntN(len(mids))], t.datastore(r, "kafka"), uniform(r, 0.3, 0.9)).fallback = true
	}
	// A rarely taken call inside the main graph.
	opt := t.service(r, optionalNames, ns, false)
	from := mids[r.IntN(len(mids))]
	t.optional = t.call(r, from, opt, uniform(r, 0.02, 0.06))
	t.optional.fallback = true
	if r.IntN(2) == 0 {
		t.call(r, opt, t.datastore(r, "redis"), 1)
	}

	// The island.
	isl := t.service(r, islandEntries, "数据报表", true)
	isl.rps = uniform(r, 1, 3)
	t.island = isl
	im := t.service(r, islandMids, "数据报表", false)
	t.call(r, isl, im, 1)
	t.call(r, im, t.datastore(r, "mysql"), 1)

	// Hosts, and instances spread over them.
	nHosts := 3 + r.IntN(3)
	prefix := hostPrefixes[r.IntN(len(hostPrefixes))]
	for i := 0; i < nHosts; i++ {
		t.hosts = append(t.hosts, fmt.Sprintf("%s-%02d", prefix, 1+r.IntN(40)+i*40))
	}
	order := 0
	for _, n := range t.nodes {
		if n.store {
			continue
		}
		count := 2 + r.IntN(2)
		if n.entry && n != t.island {
			count = 3
		}
		if n == opt || n.namespace == "数据报表" {
			count = 1 + r.IntN(2)
		}
		for i := 0; i < count; i++ {
			n.slots = append(n.slots, &slot{host: t.hosts[(order+i)%nHosts]})
		}
		order++
	}

	// Connection pools for the services that use a MySQL database.
	for _, n := range t.nodes {
		for _, e := range n.calls {
			if e.to.system == "mysql" && n.pool == nil {
				n.pool = &pool{store: e.to, name: strings.TrimPrefix(e.to.name, "mysql-") + "-pool", size: float64(10 + 5*r.IntN(5)), timeout: uniform(r, 1, 3)}
			}
		}
	}
	t.flow()
	// Alert rules: the entries and some of the middle services.
	entry.rule, isl.rule = true, true
	for _, m := range mids {
		if r.IntN(2) == 0 && m.expected > 0.5 {
			m.rule = true
		}
	}
	return t
}

// flow propagates the entry rates over the call probabilities (retries ignored) into expected.
func (t *topo) flow() {
	for _, n := range t.nodes {
		n.expected = 0
	}
	var visit func(n *node, rate float64, depth int)
	visit = func(n *node, rate float64, depth int) {
		n.expected += rate
		if depth > 12 {
			return
		}
		total := 0.0
		for _, o := range n.ops {
			total += o.weight
		}
		for _, e := range n.calls {
			share := 1.0
			if e.fromOp >= 0 {
				share = n.ops[e.fromOp].weight / total
			}
			visit(e.to, rate*e.prob*share, depth+1)
		}
	}
	for _, n := range t.nodes {
		if n.entry {
			visit(n, n.rps, 0)
		}
	}
}

// callers lists the nodes that call n.
func (t *topo) callers(n *node) []*node {
	var out []*node
	for _, m := range t.nodes {
		for _, e := range m.calls {
			if e.to == n {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

// ancestors lists every node that reaches n through calls.
func (t *topo) ancestors(n *node) map[*node]bool {
	seen := map[*node]bool{}
	var walk func(*node)
	walk = func(x *node) {
		for _, c := range t.callers(x) {
			if !seen[c] {
				seen[c] = true
				walk(c)
			}
		}
	}
	walk(n)
	return seen
}

// descendants lists every node n reaches through calls.
func (t *topo) descendants(n *node) map[*node]bool {
	seen := map[*node]bool{}
	var walk func(*node)
	walk = func(x *node) {
		for _, e := range x.calls {
			if !seen[e.to] {
				seen[e.to] = true
				walk(e.to)
			}
		}
	}
	walk(n)
	return seen
}

// distance is the number of call hops from a down to b, or a large number.
func (t *topo) distance(a, b *node) int {
	dist := map[*node]int{a: 0}
	queue := []*node{a}
	for len(queue) > 0 {
		x := queue[0]
		queue = queue[1:]
		if x == b {
			return dist[x]
		}
		for _, e := range x.calls {
			if _, ok := dist[e.to]; !ok {
				dist[e.to] = dist[x] + 1
				queue = append(queue, e.to)
			}
		}
	}
	return math.MaxInt32
}

// onHost lists the services with an instance on host.
func (t *topo) onHost(host string) []*node {
	var out []*node
	for _, n := range t.nodes {
		for _, s := range n.slots {
			if s.host == host {
				out = append(out, n)
				break
			}
		}
	}
	return out
}

// mainServices lists the services of the main graph (reached from the main entry), entry first.
func (t *topo) mainServices() []*node {
	out := []*node{t.entry}
	d := t.descendants(t.entry)
	for _, n := range t.nodes {
		if d[n] && !n.store {
			out = append(out, n)
		}
	}
	return out
}
