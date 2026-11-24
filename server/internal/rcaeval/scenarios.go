package rcaeval

import (
	"fmt"
	"math"
	"time"
)

// recipes are the scenario classes. Each decides which parameter changes, where and how strongly;
// everything the data shows follows from the simulation. Magnitudes are drawn from ranges whose
// gentle end sits near any reasonable threshold.
var recipes = map[string]recipe{
	"c01": {tier: Regression, kind: "下游数据库报错，沿调用链向上游传播，告警在入口服务", plan: func(p *plan) {
		_, stores := p.critical()
		if len(stores) == 0 {
			p.reject = "no critical datastore"
			return
		}
		db := pick(p.r, stores)
		p.setRootNode(db, "unknown")
		m := p.mag(0.03, 0.45)
		p.root(Fault{Kind: fError, Target: db.id, Mag: m})
		p.note("%s 失败概率 %.0f%%", db.name, m*100)
	}},
	"c02": {kind: "下游数据库只变慢不报错，调用方超时报错，告警在入口服务", plan: func(p *plan) {
		_, stores := p.critical()
		if len(stores) == 0 {
			p.reject = "no critical datastore"
			return
		}
		db := pick(p.r, stores)
		p.setRootNode(db, "unknown")
		db.baseErr = 0
		timeout := 0.25 + 0.5*p.r.Float64()
		for _, e := range p.inEdges(db) {
			e.timeout = timeout * (0.9 + 0.2*p.r.Float64())
		}
		m := p.mag(0.5, 3) * timeout / db.latMu
		p.root(Fault{Kind: fSlow, Target: db.id, Mag: m})
		p.note("%s 耗时 ×%.0f，调用方超时约 %.0fms", db.name, m, timeout*1000)
	}},
	"c03": {kind: "发布后单个中间服务错误回归，告警在它上游的服务", plan: func(p *plan) {
		services, _ := p.critical()
		if len(services) == 0 {
			p.reject = "no critical service"
			return
		}
		svc := pick(p.r, services)
		p.setRootNode(svc, "deploy")
		m := p.mag(0.03, 0.35)
		p.root(Fault{Kind: fDeploy, Effect: "error", Target: svc.id, Mag: m})
		p.note("%s 新版本失败概率 %.0f%%", svc.name, m*100)
	}},
	"c04": {kind: "发布后延迟回归，告警服务自己就是根因", plan: func(p *plan) {
		services, _ := p.critical()
		cands := append([]*node{p.t.entry}, services...)
		svc := pick(p.r, cands)
		svc.rule = true
		svc.latMu = 0.03 + 0.05*p.r.Float64()
		p.setRootNode(svc, "deploy")
		p.alert = "self"
		m := p.mag(1.6, 5)
		p.root(Fault{Kind: fDeploy, Effect: "slow", Target: svc.id, Mag: m})
		p.note("%s 新版本自身耗时 ×%.1f", svc.name, m)
	}},
	"c05": {tier: Regression, kind: "连接池逐步耗尽（有连接池指标），获取连接超时报错", plan: func(p *plan) {
		services, _ := p.critical()
		var cands []*node
		for _, s := range services {
			if s.pool != nil {
				cands = append(cands, s)
			}
		}
		if len(cands) == 0 {
			p.reject = "no critical service with a pool"
			return
		}
		svc := pick(p.r, cands)
		p.setRootNode(svc, "pool")
		p.app[svc.id] = true
		ramp := time.Duration(p.mag(5, 20)*60) * time.Second
		if p.seed == 3 {
			p.step = 30
		}
		p.root(Fault{Kind: fPool, Target: svc.id, Shape: "ramp", Ramp: ramp, Mag: 1})
		p.note("%s 的连接池 %s 在 %.0f 分钟内泄漏到满（%d 个连接）", svc.name, svc.pool.name, ramp.Minutes(), int(svc.pool.size))
	}},
	"c06": {kind: "主机磁盘逐步写满，写盘的请求失败（根因是主机）", plan: func(p *plan) {
		services, _ := p.critical()
		var writers []*node
		for _, s := range append([]*node{p.t.entry}, services...) {
			for _, o := range s.ops {
				if o.write {
					writers = append(writers, s)
					break
				}
			}
		}
		if len(writers) == 0 {
			p.reject = "no writer"
			return
		}
		host := p.crowdHost(writers, 2)
		p.rootHost, p.rootObj, p.rootKind, p.change = host, host, "host", "disk"
		p.hostMetrics = true
		if p.seed == 2 {
			p.step = 30
		}
		ramp := time.Duration(p.mag(8, 20)*60) * time.Second
		p.root(Fault{Kind: fDisk, Target: host, Shape: "ramp", Ramp: ramp, Mag: 1})
		p.note("%s 的 /data 在 %.0f 分钟内写满", host, ramp.Minutes())
	}},
	"c07": {tier: Regression, kind: "内存泄漏，实例反复被杀后重启", plan: func(p *plan) {
		services, _ := p.critical()
		if len(services) == 0 {
			p.reject = "no critical service"
			return
		}
		svc := pick(p.r, services)
		svc.latMu = 0.02 + 0.04*p.r.Float64()
		p.setRootNode(svc, "memory")
		p.app[svc.id] = true
		tto := 4 + 8*(1-p.mag(0, 1)) // minutes until the heap is full
		p.root(Fault{Kind: fMemory, Target: svc.id, Mag: 0.6 / (tto * 60)})
		p.note("%s 堆内存约 %.0f 分钟涨满一次", svc.name, tto)
	}},
	"c08": {kind: "主机 CPU 饱和，同机的多个服务一起变慢（根因是主机）", plan: func(p *plan) {
		services, _ := p.critical()
		if len(services) < 2 {
			p.reject = "fewer than two critical services"
			return
		}
		host := p.crowdHost(services, 2)
		p.rootHost, p.rootObj, p.rootKind, p.change = host, host, "host", "cpu"
		p.hostMetrics = true
		if p.seed == 1 {
			p.step = 30
		}
		for _, s := range services {
			s.latMu = 0.01 + 0.03*p.r.Float64()
		}
		target := p.mag(0.86, 0.99)
		ramp := time.Duration((3+9*p.r.Float64())*60) * time.Second
		p.root(Fault{Kind: fCPU, Target: host, Shape: "ramp", Ramp: ramp, Mag: target - 0.25})
		p.note("%s CPU 在 %.0f 分钟内升到约 %.0f%%", host, ramp.Minutes(), target*100)
	}},
	"c09": {kind: "间歇性故障：一阵一阵地报错", plan: func(p *plan) {
		services, stores := p.critical()
		cands := append(append([]*node{}, services...), stores...)
		if len(cands) == 0 {
			p.reject = "nothing critical"
			return
		}
		n := pick(p.r, cands)
		p.setRootNode(n, "unknown")
		if p.seed == 2 {
			p.resolve = (12 + 6*p.r.Float64()) * 60
		}
		var bursts [][2]time.Time
		for t := p.faultAt; t < p.horizon; {
			d := 20 + 70*p.r.Float64()
			bursts = append(bursts, [2]time.Time{p.at(t), p.at(t + d)})
			t += d + 60 + 240*p.r.Float64()
		}
		m := p.mag(0.15, 0.6)
		p.root(Fault{Kind: fError, Target: n.id, Shape: "intermittent", Bursts: bursts, Mag: m})
		p.note("%s 每阵 20–90 秒、失败概率 %.0f%%", n.name, m*100)
	}},
	"c10": {kind: "多个告警同时触发、只有一个根因，被调查的告警离根因最远", plan: func(p *plan) {
		services, stores := p.critical()
		var deep *node
		if len(stores) > 0 && p.seed != 2 {
			best := -1
			for _, s := range stores {
				if d := p.t.distance(p.t.entry, s); d > best {
					best, deep = d, s
				}
			}
		} else if len(services) > 0 {
			best := -1
			for _, s := range services {
				if d := p.t.distance(p.t.entry, s); d > best {
					best, deep = d, s
				}
			}
		}
		if deep == nil || p.t.distance(p.t.entry, deep) < 2 {
			p.reject = "no deep node"
			return
		}
		for a := range p.t.ancestors(deep) {
			a.rule = true
		}
		p.alert = "far"
		m := p.mag(0.15, 0.6)
		if deep.store {
			p.setRootNode(deep, "unknown")
			p.root(Fault{Kind: fError, Target: deep.id, Mag: m})
		} else {
			p.setRootNode(deep, "deploy")
			p.root(Fault{Kind: fDeploy, Effect: "error", Target: deep.id, Mag: m})
		}
		p.note("%s 失败概率 %.0f%%", deep.name, m*100)
	}},
	"c11": {kind: "中间服务自身不报错、只是变慢，报错的全是它的上游", plan: func(p *plan) {
		services, _ := p.critical()
		if len(services) == 0 {
			p.reject = "no critical service"
			return
		}
		svc := pick(p.r, services)
		svc.baseErr = 0
		svc.latMu = 0.02 + 0.03*p.r.Float64()
		timeout := 0.25 + 0.5*p.r.Float64()
		for _, e := range p.inEdges(svc) {
			e.timeout = timeout
			e.retries = 0
		}
		p.setRootNode(svc, "unknown")
		m := p.mag(0.4, 2) * timeout / svc.latMu
		p.root(Fault{Kind: fSlow, Target: svc.id, Mag: m})
		p.note("%s 自身耗时 ×%.0f，调用方超时 %.0fms", svc.name, m, timeout*1000)
	}},
	"c12": {kind: "共享依赖：两条互不相干的调用链共用一个依赖，同时变差，告警在其中一条链上", plan: func(p *plan) {
		services, stores := p.critical()
		cands := append(append([]*node{}, stores...), services...)
		if len(cands) == 0 {
			p.reject = "nothing critical"
			return
		}
		dep := pick(p.r, cands)
		var im *node
		for _, e := range p.t.island.calls {
			im = e.to
		}
		p.t.call(p.r, im, dep, 1)
		p.setRootNode(dep, "unknown")
		if p.seed == 2 {
			p.alert, p.alertOn = "node", p.t.island
		}
		if dep.store {
			m := p.mag(0.05, 0.5)
			p.root(Fault{Kind: fError, Target: dep.id, Mag: m})
			p.note("共享的 %s 失败概率 %.0f%%", dep.name, m*100)
		} else {
			m := p.mag(0.04, 0.4)
			p.root(Fault{Kind: fError, Target: dep.id, Mag: m})
			p.note("共享的 %s 失败概率 %.0f%%", dep.name, m*100)
		}
	}},
	"c13": {kind: "噪声：与告警服务没有调用关系的服务同时出现幅度更大的无关异常", plan: func(p *plan) {
		services, stores := p.critical()
		cands := append(append([]*node{}, stores...), services...)
		if len(cands) == 0 {
			p.reject = "nothing critical"
			return
		}
		n := pick(p.r, cands)
		p.setRootNode(n, "unknown")
		m := p.mag(0.08, 0.3)
		p.root(Fault{Kind: fError, Target: n.id, Mag: m})
		var im *node
		for _, e := range p.t.island.calls {
			im = e.to
		}
		p.add(Fault{Kind: fError, Target: im.id, Mag: m * (2 + p.r.Float64())}, p.faultAt-60+120*p.r.Float64())
		p.noise = []string{im.name}
		p.note("根因 %s 失败概率 %.0f%%，无关的 %s 更大", n.name, m*100, im.name)
	}},
	"c14": {tier: Regression, kind: "噪声：依赖闭包里低流量可选路径上的无关异常（略早于故障），且某个症状服务的错误日志远多于根因", plan: func(p *plan) {
		services, _ := p.critical()
		if len(services) == 0 {
			p.reject = "no critical service"
			return
		}
		svc := pick(p.r, services)
		p.setRootNode(svc, "unknown")
		m := p.mag(0.08, 0.3)
		p.root(Fault{Kind: fError, Target: svc.id, Mag: m})
		opt := p.t.optional.to
		p.add(Fault{Kind: fError, Target: opt.id, Mag: 0.5 + 0.4*p.r.Float64()}, p.faultAt-60-180*p.r.Float64())
		p.noise = []string{opt.name}
		p.t.entry.verbose = true
		svc.logEvery = 30
		p.note("根因 %s 失败概率 %.0f%%；可选路径 %s 提前出错；%s 每次失败写 4 行", svc.name, m*100, opt.name, p.t.entry.name)
	}},
	"c15": {kind: "数据缺失：根因服务没有 span 指标，调用链和日志还在", plan: func(p *plan) {
		services, _ := p.critical()
		if len(services) == 0 {
			p.reject = "no critical service"
			return
		}
		svc := pick(p.r, services)
		svc.rule = false
		p.setRootNode(svc, "deploy")
		m := p.mag(0.05, 0.4)
		p.root(Fault{Kind: fDeploy, Effect: "error", Target: svc.id, Mag: m})
		p.noMetrics = []string{svc.id}
		p.missing = []string{"指标：" + svc.name + " 没有 span 指标，Prometheus 里没有它的序列"}
		p.note("%s 新版本失败概率 %.0f%%", svc.name, m*100)
	}},
	"c16": {kind: "数据缺失：根因服务没有接入调用链，指标只来自调用方的边，日志还在", plan: func(p *plan) {
		services, _ := p.critical()
		if len(services) == 0 {
			p.reject = "no critical service"
			return
		}
		svc := pick(p.r, services)
		svc.rule = false
		p.setRootNode(svc, "unknown")
		p.untraced = []string{svc.id}
		p.missing = []string{"调用链：" + svc.name + " 没有接入追踪，它的 span 与 span 指标都不存在"}
		if p.seed == 2 {
			m := p.mag(2, 8)
			svc.latMu = 0.03 + 0.03*p.r.Float64()
			for _, e := range p.inEdges(svc) {
				e.timeout = svc.latMu * (2 + 2*p.r.Float64())
			}
			p.root(Fault{Kind: fSlow, Target: svc.id, Mag: m})
			p.note("%s 耗时 ×%.1f", svc.name, m)
		} else {
			m := p.mag(0.05, 0.4)
			p.root(Fault{Kind: fError, Target: svc.id, Mag: m})
			p.note("%s 失败概率 %.0f%%", svc.name, m*100)
		}
	}},
	"c17": {tier: Regression, kind: "数据缺失：Loki 不可用", plan: func(p *plan) {
		services, stores := p.critical()
		p.lokiDown = true
		p.missing = []string{"日志：Loki 不可用，查询返回 503"}
		if len(stores) > 0 && p.seed != 2 {
			db := pick(p.r, stores)
			p.setRootNode(db, "unknown")
			m := p.mag(0.05, 0.45)
			p.root(Fault{Kind: fError, Target: db.id, Mag: m})
			p.note("%s 失败概率 %.0f%%", db.name, m*100)
			return
		}
		if len(services) == 0 {
			p.reject = "nothing critical"
			return
		}
		svc := pick(p.r, services)
		p.setRootNode(svc, "deploy")
		m := p.mag(0.05, 0.35)
		p.root(Fault{Kind: fDeploy, Effect: "error", Target: svc.id, Mag: m})
		p.note("%s 新版本失败概率 %.0f%%", svc.name, m*100)
	}},
	"c18": {tier: Regression, kind: "两个服务之间的网络延迟（根因是边）", plan: func(p *plan) {
		edges := p.criticalEdges()
		if len(edges) == 0 {
			p.reject = "no critical edge"
			return
		}
		e := pick(p.r, edges)
		e.timeout = 0.3 + 0.7*p.r.Float64()
		p.rootEdge, p.rootObj, p.rootKind, p.change = e, e.key(), "edge", "network"
		if p.seed == 2 {
			p.resolve = (8 + 8*p.r.Float64()) * 60
		}
		m := p.mag(0.08, 0.8)
		p.root(Fault{Kind: fNetDelay, Target: e.id(), Mag: m})
		p.note("%s 单程多 %.0fms，超时 %.0fms", e.key(), m*1000, e.timeout*1000)
	}},
	"c19": {kind: "两个服务之间的网络丢包（根因是边）", plan: func(p *plan) {
		edges := p.criticalEdges()
		if len(edges) == 0 {
			p.reject = "no critical edge"
			return
		}
		e := pick(p.r, edges)
		e.timeout = 0.3 + 1.2*p.r.Float64()
		p.rootEdge, p.rootObj, p.rootKind, p.change = e, e.key(), "edge", "network"
		m := p.mag(0.05, 0.4)
		p.root(Fault{Kind: fNetLoss, Target: e.id(), Mag: m})
		p.note("%s 丢包 %.0f%%，超时 %.0fms，重试 %d 次", e.key(), m*100, e.timeout*1000, e.retries)
	}},
	"c20": {kind: "入口突发流量压垮容量有限的下游（根因是该下游，状态变化是流量）", plan: func(p *plan) {
		services, _ := p.critical()
		if len(services) == 0 {
			p.reject = "no critical service"
			return
		}
		p.t.flow()
		svc := pick(p.r, services)
		svc.capacity = svc.expected * (1.5 + 0.7*p.r.Float64())
		p.setRootNode(svc, "traffic")
		m := p.mag(2, 5)
		ramp := time.Duration(30+150*p.r.Float64()) * time.Second
		p.add(Fault{Kind: fTraffic, Target: p.t.entry.id, Shape: "ramp", Ramp: ramp, Mag: m, Root: true}, p.faultAt)
		p.note("%s 流量 ×%.1f，%s 容量约为平时的 %.1f 倍", p.t.entry.name, m, svc.name, svc.capacity/svc.expected)
	}},
	"c21": {kind: "配置错误：某服务只有一个操作失败，其它操作正常（整体错误率被稀释）", plan: func(p *plan) {
		services, _ := p.critical()
		var cands []*node
		for _, s := range services {
			if len(s.ops) >= 2 {
				cands = append(cands, s)
			}
		}
		if len(cands) == 0 {
			p.reject = "no critical service with two operations"
			return
		}
		svc := pick(p.r, cands)
		in := p.inEdges(svc)
		target := in[p.r.IntN(len(in))].toOp
		p.setRootNode(svc, "config")
		m := p.mag(0.3, 1)
		p.root(Fault{Kind: fError, Target: svc.id, Op: svc.ops[target].name(), Mag: m})
		p.note("%s 只有 %s 失败，概率 %.0f%%", svc.name, svc.ops[target].name(), m*100)
	}},
	"c22": {kind: "依赖完全不可用，调用方快速失败", plan: func(p *plan) {
		services, stores := p.critical()
		cands := append(append([]*node{}, stores...), services...)
		if len(cands) == 0 {
			p.reject = "nothing critical"
			return
		}
		n := pick(p.r, cands)
		p.setRootNode(n, "unavailable")
		if p.seed == 3 {
			p.resolve = (6 + 6*p.r.Float64()) * 60
		}
		p.root(Fault{Kind: fUnavailable, Target: n.id, Mag: 1})
		p.note("%s 拒绝连接", n.name)
	}},
	"c23": {kind: "重试风暴反例：根因在下游，因为重试，症状服务一侧的流量与错误显得更剧烈", plan: func(p *plan) {
		services, _ := p.critical()
		if len(services) == 0 {
			p.reject = "no critical service"
			return
		}
		p.t.flow()
		svc := pick(p.r, services)
		svc.baseErr = 0
		svc.latMu = 0.02 + 0.02*p.r.Float64()
		svc.capacity = svc.expected * (1.6 + 0.9*p.r.Float64())
		for _, e := range p.inEdges(svc) {
			e.retries = 2
			e.timeout = svc.latMu * (4 + 4*p.r.Float64())
		}
		p.setRootNode(svc, "unknown")
		m := p.mag(2, 6)
		ramp := time.Duration((3+7*p.r.Float64())*60) * time.Second
		p.root(Fault{Kind: fSlow, Target: svc.id, Shape: "ramp", Ramp: ramp, Mag: m})
		p.note("%s 在 %.0f 分钟内变慢到 ×%.1f，调用方重试 2 次", svc.name, ramp.Minutes(), m)
	}},
	"c24": {kind: "告警严重滞后：渐变故障，告警比故障开始晚 10 分钟以上", window: 46 * time.Minute, plan: func(p *plan) {
		services, _ := p.critical()
		p.minDelay = 600
		switch p.seed {
		case 1:
			var cands []*node
			for _, s := range services {
				if s.pool != nil {
					cands = append(cands, s)
				}
			}
			if len(cands) == 0 {
				p.reject = "no critical service with a pool"
				return
			}
			svc := pick(p.r, cands)
			p.setRootNode(svc, "pool")
			p.app[svc.id] = true
			ramp := time.Duration((18+12*p.r.Float64())*60) * time.Second
			p.root(Fault{Kind: fPool, Target: svc.id, Shape: "ramp", Ramp: ramp, Mag: 1})
			p.note("%s 的连接池 %.0f 分钟内慢慢泄漏", svc.name, ramp.Minutes())
		case 2:
			var writers []*node
			for _, s := range append([]*node{p.t.entry}, services...) {
				for _, o := range s.ops {
					if o.write {
						writers = append(writers, s)
						break
					}
				}
			}
			if len(writers) == 0 {
				p.reject = "no writer"
				return
			}
			host := p.crowdHost(writers, 2)
			p.rootHost, p.rootObj, p.rootKind, p.change = host, host, "host", "disk"
			p.hostMetrics = true
			ramp := time.Duration((18+10*p.r.Float64())*60) * time.Second
			p.root(Fault{Kind: fDisk, Target: host, Shape: "ramp", Ramp: ramp, Mag: 1})
			p.note("%s 的 /data 在 %.0f 分钟内慢慢写满", host, ramp.Minutes())
		default:
			if len(services) < 1 {
				p.reject = "no critical service"
				return
			}
			host := p.crowdHost(services, 2)
			p.rootHost, p.rootObj, p.rootKind, p.change = host, host, "host", "cpu"
			p.hostMetrics = true
			p.step = 60
			ramp := time.Duration((18+10*p.r.Float64())*60) * time.Second
			p.root(Fault{Kind: fCPU, Target: host, Shape: "ramp", Ramp: ramp, Mag: 0.97 - 0.2})
			p.note("%s CPU 在 %.0f 分钟内慢慢升满，指标 60 秒采一次", host, ramp.Minutes())
		}
	}},
	"c25": {kind: "基线反例：无关服务在基线里就有周期性的延迟尖峰（定时任务），故障窗里照常出现", plan: func(p *plan) {
		services, stores := p.critical()
		if len(services) < 2 {
			p.reject = "fewer than two critical services"
			return
		}
		cron := pick(p.r, services)
		var cands []*node
		for _, n := range append(append([]*node{}, services...), stores...) {
			// Neither on the cron service's call path nor calling it, so its spikes are no symptom.
			if n != cron && !p.t.ancestors(cron)[n] && !p.t.ancestors(n)[cron] {
				cands = append(cands, n)
			}
		}
		if len(cands) == 0 {
			p.reject = "no root apart from the cron service"
			return
		}
		root := pick(p.r, cands)
		p.setRootNode(root, "unknown")
		m := p.mag(0.05, 0.3)
		p.root(Fault{Kind: fError, Target: root.id, Mag: m})
		period := time.Duration((8+7*p.r.Float64())*60) * time.Second
		dur := time.Duration(60+90*p.r.Float64()) * time.Second
		p.add(Fault{Kind: fCron, Target: cron.id, Shape: "periodic", Period: period, Ramp: dur, Mag: 3 + 5*p.r.Float64()}, 120*p.r.Float64())
		p.noise = []string{cron.name}
		p.note("根因 %s 失败概率 %.0f%%；%s 每 %.0f 分钟慢一阵", root.name, m*100, cron.name, period.Minutes())
	}},
	"c26": {tier: Regression, kind: "误报：告警服务只是在阈值附近抖动了一下，没有任何对象发生状态变化", plan: func(p *plan) {
		p.falseAlarm = true
		p.note("无故障，入口 P99 目标值恰好设在一次自然波动之下")
	}},
	"c27": {kind: "规律反复发作：同一个根因每隔一段时间发作一次，基线期内已发作多次，这次调查的是最新一次", plan: func(p *plan) {
		n, kind, draw := p.recurringRoot()
		if n == nil {
			return
		}
		period, length, _, earlier := p.periodicEpisodes()
		if earlier == nil {
			return
		}
		// The current episode is still on when the investigation runs, shortly after the alert.
		bursts := append(episodeBursts(p, earlier), [2]time.Time{p.at(p.faultAt), p.at(p.horizon)})
		p.nowSpan = 90
		p.check = func(now float64) string {
			if why := threeEarlierBefore(earlier, now); why != "" {
				return why
			}
			if now-p.faultAt >= period {
				return "the current episode has lasted a whole period by the investigation"
			}
			return ""
		}
		m := draw()
		p.add(Fault{Kind: kind, Target: n.id, Shape: "intermittent", Bursts: bursts, Mag: m, Root: true}, earlier[0][0])
		p.note("%s %s，约每 %.0f 分钟发作一次、每次约 %.1f 分钟，此前已发作 %d 次", n.name, episodeText(kind, m), period/60, length/60, len(earlier))
	}},
	"c30": {kind: "规律反复发作：同一个根因每隔一段时间发作一次，基线期内已发作多次，告警在最新一次发作中触发，但调查时这一次已经结束", plan: func(p *plan) {
		n, kind, draw := p.recurringRoot()
		if n == nil {
			return
		}
		period, length, jitter, earlier := p.periodicEpisodes()
		if earlier == nil {
			return
		}
		// The current episode is drawn like every other one; the alert fires in it and the
		// investigation comes 30 to 60 seconds after it is over.
		d := length * jitter()
		p.resolve = d
		p.settle = [2]float64{31, 60} // Now is truncated to the second: at least 30s after recovery
		bursts := append(episodeBursts(p, earlier), [2]time.Time{p.at(p.faultAt), p.at(p.faultAt + d)})
		p.check = func(now float64) string {
			return threeEarlierBefore(earlier, now)
		}
		m := draw()
		p.add(Fault{Kind: kind, Target: n.id, Shape: "intermittent", Bursts: bursts, Mag: m, Root: true}, earlier[0][0])
		p.note("%s %s，约每 %.0f 分钟发作一次、每次约 %.1f 分钟，此前已发作 %d 次；最新一次持续 %.1f 分钟，已恢复", n.name, episodeText(kind, m), period/60, length/60, len(earlier), d/60)
	}},
	"c28": {kind: "基线期内较早发作过一次、已恢复，现在再次发作（不规律）", plan: func(p *plan) {
		n, kind, draw := p.recurringRoot()
		if n == nil {
			return
		}
		ago := (22 + 24*p.r.Float64()) * 60
		d := (2 + 4*p.r.Float64()) * 60
		es := p.faultAt - ago
		p.earlier = [][2]float64{{es, es + d}}
		p.nowSpan = 240
		p.check = func(now float64) string {
			if since := now - es; since < 25*60 || since > 55*60 {
				return fmt.Sprintf("the earlier episode began %.0f minutes before the investigation, want 25 to 55", since/60)
			}
			return ""
		}
		m1, m2 := draw(), draw()
		if kind == fPool {
			// A pool has one leak: both episodes are bursts of the same fault.
			bursts := [][2]time.Time{{p.at(es), p.at(es + d)}, {p.at(p.faultAt), p.at(p.horizon)}}
			p.add(Fault{Kind: kind, Target: n.id, Shape: "intermittent", Bursts: bursts, Mag: 1, Root: true}, es)
		} else {
			p.add(Fault{Kind: kind, Target: n.id, End: p.at(es + d), Mag: m1, Root: true}, es)
			p.root(Fault{Kind: kind, Target: n.id, Mag: m2})
		}
		p.note("%s 约 %.0f 分钟前%s、持续 %.1f 分钟后恢复；本次%s", n.name, ago/60, episodeText(kind, m1), d/60, episodeText(kind, m2))
	}},
	"c29": {tier: Regression, kind: "误报：告警服务或它调用路径上的依赖平时就周期性抖动（GC、定时任务、批处理），这次只是又一次同样的无害尖峰", plan: func(p *plan) {
		// Odd seeds: the alerting entry itself jitters; even seeds: a service on its critical call path.
		target, where := p.t.entry, "告警服务自身"
		if p.seed%2 == 0 {
			services, _ := p.critical()
			if len(services) == 0 {
				p.reject = "no critical service"
				return
			}
			target, where = pick(p.r, services), "告警服务的下游依赖"
		}
		p.falseAlarm = true
		// The same short slowdown again and again, through the baseline and the investigation:
		// every gap and every length is the typical one disturbed by up to a fifth.
		period := (5 + 10*p.r.Float64()) * 60
		length := 30 + 70*p.r.Float64()
		jitter := func() float64 { return 0.8 + 0.4*p.r.Float64() }
		var bursts [][2]time.Time
		for t := period * p.r.Float64(); t < p.horizon; t += period * jitter() {
			d := math.Max(30, math.Min(100, length*jitter()))
			bursts = append(bursts, [2]time.Time{p.at(t), p.at(t + d)})
			p.spikes = append(p.spikes, [2]float64{t, t + d})
		}
		m := p.mag(2, 5)
		p.add(Fault{Kind: fSlow, Target: target.id, Shape: "intermittent", Bursts: bursts, Mag: m}, 0)
		p.noise = []string{target.name}
		p.nowSpan = 90
		p.note("无故障；%s %s 约每 %.1f 分钟慢一阵（×%.1f、约 %.0f 秒），入口 P99 目标值恰好设在一次尖峰之下", where, target.name, period/60, m, length)
	}},
}

// periodicEpisodes lays out the earlier episodes of a regularly recurring root, backwards from the
// current one at faultAt: a typical period of 6 to 20 minutes and length of 2 to 5, every gap and
// every length disturbed by up to a quarter. Fewer than three earlier episodes reject the attempt
// (earlier is nil then).
func (p *plan) periodicEpisodes() (period, length float64, jitter func() float64, earlier [][2]float64) {
	period = (6 + 14*p.r.Float64()) * 60
	length = (2 + 3*p.r.Float64()) * 60
	jitter = func() float64 { return 0.75 + 0.5*p.r.Float64() }
	for s := p.faultAt; ; {
		gap := period * jitter()
		s -= gap
		if s < 30 {
			break
		}
		// On for at most half the gap, so the baseline is mostly the healthy state and the
		// episodes stay apart.
		d := math.Min(length*jitter(), gap/2)
		earlier = append([][2]float64{{s, s + d}}, earlier...)
	}
	if len(earlier) < 3 {
		p.reject = "fewer than three earlier episodes"
		return period, length, jitter, nil
	}
	p.earlier = earlier
	return
}

func episodeBursts(p *plan, earlier [][2]float64) [][2]time.Time {
	bursts := make([][2]time.Time, 0, len(earlier)+1)
	for _, e := range earlier {
		bursts = append(bursts, [2]time.Time{p.at(e[0]), p.at(e[1])})
	}
	return bursts
}

func threeEarlierBefore(earlier [][2]float64, now float64) string {
	k := 0
	for _, e := range earlier {
		if e[0] >= now-70*60 {
			k++
		}
	}
	if k < 3 {
		return "fewer than three earlier episodes in the 70 minutes before the investigation"
	}
	return ""
}

// recurringRoot picks the root of a fault that comes back, below the entry, and what goes wrong
// with it: it fails a share of its requests, it gets slower, or (a service with a pool) it runs out
// of connections. draw gives a magnitude; each episode may draw its own.
func (p *plan) recurringRoot() (n *node, kind string, draw func() float64) {
	services, stores := p.critical()
	var pooled []*node
	for _, s := range services {
		if s.pool != nil {
			pooled = append(pooled, s)
		}
	}
	kinds := []string{fError, fSlow}
	if len(pooled) > 0 {
		kinds = append(kinds, fPool)
	}
	kind = pick(p.r, kinds)
	cands := append(append([]*node{}, services...), stores...)
	if kind == fPool {
		cands = pooled
	}
	if len(cands) == 0 {
		p.reject = "nothing critical"
		return nil, "", nil
	}
	n = pick(p.r, cands)
	switch kind {
	case fError:
		p.setRootNode(n, "unknown")
		draw = func() float64 { return p.mag(0.03, 0.4) }
	case fSlow:
		p.setRootNode(n, "unknown")
		timeout := 0.25 + 0.5*p.r.Float64()
		for _, e := range p.inEdges(n) {
			e.timeout = timeout * (0.9 + 0.2*p.r.Float64())
		}
		draw = func() float64 { return math.Max(1.5, p.mag(0.4, 3)*timeout/n.latMu) }
	default:
		p.setRootNode(n, "pool")
		p.app[n.id] = true
		draw = func() float64 { return 1 }
	}
	p.recurring = true
	return n, kind, draw
}

func episodeText(kind string, m float64) string {
	switch kind {
	case fError:
		return fmt.Sprintf("失败概率 %.0f%%", m*100)
	case fSlow:
		return fmt.Sprintf("耗时 ×%.0f", m)
	}
	return "连接池耗尽"
}
