package home

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type navRoute struct {
	key, path, title, keywords, role string
}

// 导航计数和命令面板共用入口清单及最低角色。目标页的 API 仍单独鉴权。
var navRoutes = []navRoute{
	{"home", "/", "首页", "首頁 home", "viewer"},
	{"incidents", "/incidents", "告警与事件", "告警與事件 alerts incidents", "viewer"},
	{"reports", "/reports", "报告", "報告 reports", "viewer"},
	{"usage", "/usage", "用量与效能", "用量與效能 usage token billing cost efficacy llm 成本 费用 費用 效能", "viewer"},
	{"assistant", "/assistant", "AI 助手", "assistant chat 对话 對話", "viewer"},
	{"observe", "/observe", "观测", "觀測 observability", "viewer"},
	{"topology", "/topology", "拓扑", "拓撲 topology", "viewer"},
	{"services", "/services", "服务监控", "服務監控 services monitoring", "viewer"},
	{"explore", "/explore", "数据探索", "資料探索 explore metrics logs traces 指标 指標 日志 日誌 调用链 呼叫鏈", "viewer"},
	{"assets", "/assets", "资产与安全", "資產與安全 assets security", "viewer"},
	{"devices", "/devices", "设备与中间件", "裝置與中介軟體 devices hosts middleware 主机 主機", "viewer"},
	{"kube", "/kube", "Kubernetes", "k8s 集群 叢集", "viewer"},
	{"security", "/security", "主机安全", "主機安全 host security", "viewer"},
	{"terminal", "/terminal", "远程终端", "遠端終端 terminal", "operator"},
	{"automation", "/automation", "自动化", "自動化 automation", "viewer"},
	{"workflows", "/workflows", "工作流", "workflows", "viewer"},
	{"inspections", "/inspections", "巡检任务", "巡檢任務 inspections", "viewer"},
	{"approvals", "/approvals", "审批中心", "審批中心 approvals", "viewer"},
	{"skills", "/skills", "技能", "skills", "viewer"},
	{"changeSkills", "/change-skills", "变更技能", "變更技能 change skills changes 变更 變更 草稿", "operator"},
	{"mcp", "/mcp", "MCP", "mcp", "admin"},
	{"knowledge", "/knowledge", "知识中心", "知識中心 knowledge docs 文档 文件 代码仓库 程式碼儲存庫", "viewer"},
	{"settings", "/settings", "设置", "設定 settings", "viewer"},
}

type navCount struct {
	State    string         `json:"state"`
	Counts   map[string]int `json:"counts,omitempty"`
	Now      *time.Time     `json:"now,omitempty"`
	HostsNow *time.Time     `json:"hosts_now,omitempty"`
}

const navCountsTTL = 5 * time.Second

type navCountsEntry struct {
	items map[string]navCount
	at    time.Time
}

type navCountsCache struct {
	mu      sync.Mutex
	entries map[string]navCountsEntry
	flight  singleflight.Group
}

func (c *navCountsCache) get(key string) (map[string]navCount, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || time.Since(entry.at) >= navCountsTTL {
		return nil, false
	}
	return entry.items, true
}

func (c *navCountsCache) put(key string, items map[string]navCount) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]navCountsEntry)
	}
	if len(c.entries) >= 64 {
		for k, v := range c.entries {
			if now.Sub(v.at) >= navCountsTTL {
				delete(c.entries, k)
			}
		}
	}
	c.entries[key] = navCountsEntry{items: items, at: now}
}

func (m *Module) loadNavCounts(ctx context.Context, user auth.User) (map[string]navCount, bool) {
	items := make(map[string]navCount, len(navRoutes))
	var wg sync.WaitGroup
	var mu sync.Mutex
	allOK := true
	for _, route := range navRoutes {
		if !user.Can(route.role) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var item navCount
			ok := m.read(ctx, route.key, func(rctx context.Context) error {
				var err error
				item, err = m.countNavPage(rctx, route.key, user)
				return err
			})
			if !ok {
				item = navCount{State: StateError}
			}
			mu.Lock()
			items[route.key] = item
			if !ok {
				allOK = false
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return items, allOK
}

func (m *Module) navCounts(w http.ResponseWriter, r *http.Request, user auth.User) {
	key := fmt.Sprintf("%d:%s:%s", user.ID, user.Role, user.Username)
	if items, ok := m.navCache.get(key); ok {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	ch := m.navCache.flight.DoChan(key, func() (any, error) {
		if items, ok := m.navCache.get(key); ok {
			return items, nil
		}
		items, allOK := m.loadNavCounts(context.WithoutCancel(r.Context()), user)
		if allOK {
			m.navCache.put(key, items)
		}
		return items, nil
	})
	select {
	case res := <-ch:
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": res.Val.(map[string]navCount)})
	case <-r.Context().Done():
		return
	}
}

func (m *Module) countNavPage(ctx context.Context, key string, user auth.User) (navCount, error) {
	item := navCount{State: StateOK}
	var total int
	var err error
	switch key {
	case "incidents":
		total, err := m.deps.Incidents.ActiveGroupCount(ctx)
		item.Counts = map[string]int{"total": total}
		return item, err
	case "reports":
		total, err = m.deps.VisibleReports(ctx, user)
	case "assistant":
		_, total, err = m.deps.Assistant.SearchConversations(ctx, user, "", 0)
	case "approvals":
		_, total, err = m.deps.Actions.Awaiting(ctx, user, 0)
	case "terminal":
		windows, err := m.deps.Terminal.OpenWindows(ctx, user)
		item.Counts = map[string]int{"total": len(windows)}
		return item, err
	case "services":
		if m.deps.Sources.Source("Prometheus").URL == "" {
			return navCount{State: StateAbsent}, nil
		}
		services, err := m.services(ctx)
		var affected, down, components int
		for _, service := range services {
			if service.Status == "untraced" {
				if service.Role == "application" {
					components++
				}
				continue
			}
			total++
			switch service.Status {
			case "degraded":
				affected++
			case "down":
				down++
			}
		}
		item.Counts = map[string]int{"total": total, "affected": affected, "down": down, "components": components}
		return item, err
	case "explore":
		for _, source := range []string{"Prometheus", "Loki", "Tempo"} {
			if m.deps.Sources.Source(source).URL != "" {
				total++
			}
		}
		if total == 0 {
			return navCount{State: StateAbsent}, nil
		}
	case "security":
		total, high, enabled, err := m.deps.Security.OpenFindingCounts(ctx)
		if !enabled && total == 0 && err == nil {
			return navCount{State: StateAbsent}, nil
		}
		item.Counts = map[string]int{"total": total, "high_risk": high}
		return item, err
	case "skills":
		total = m.deps.SkillCount()
	case "changeSkills":
		var draft, published int
		err := m.deps.Pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE status = 'draft'),
			count(*) FILTER (WHERE status = 'published')
			FROM change_skill_revisions`).Scan(&draft, &published)
		item.Counts = map[string]int{"total": draft + published, "draft": draft, "published": published}
		return item, err
	case "usage":
		if user.Can("admin") {
			err = m.deps.Pool.QueryRow(ctx, `SELECT count(*) FROM agent_runs WHERE started_at >= now() - interval '14 days'`).Scan(&total)
		} else {
			err = m.deps.Pool.QueryRow(ctx, `SELECT count(*) FROM agent_runs WHERE user_id = $1 AND started_at >= now() - interval '14 days'`, user.ID).Scan(&total)
		}
	case "devices":
		var hosts int
		var hostsNow time.Time
		if err := m.deps.Pool.QueryRow(ctx, `SELECT count(*), now() FROM devices`).Scan(&hosts, &hostsNow); err != nil {
			return navCount{}, err
		}
		middleware, now, err := m.deps.Topology.MiddlewareCount(ctx)
		if err != nil {
			return navCount{}, err
		}
		item.Counts = map[string]int{"total": hosts + middleware, "hosts": hosts, "middleware": middleware}
		item.Now = &now
		item.HostsNow = &hostsNow
		return item, nil
	// 这些清单按已登记条目计数，直接在库内聚合，省去加载详情、凭据或探测远端。
	case "topology":
		err = m.deps.Pool.QueryRow(ctx, `SELECT count(*) FROM topology_nodes`).Scan(&total)
	case "kube":
		err = m.deps.Pool.QueryRow(ctx, `SELECT count(*) FROM kube_clusters`).Scan(&total)
		if total == 0 && err == nil {
			return navCount{State: StateAbsent}, nil
		}
	case "workflows":
		err = m.deps.Pool.QueryRow(ctx, `SELECT count(*) FROM workflows`).Scan(&total)
	case "inspections":
		err = m.deps.Pool.QueryRow(ctx, `SELECT count(*) FROM inspection_tasks WHERE archived_at IS NULL`).Scan(&total)
	case "mcp":
		err = m.deps.Pool.QueryRow(ctx, `SELECT count(*) FROM mcp_servers`).Scan(&total)
	case "knowledge":
		var documents, repositories int
		err := m.deps.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM knowledge_documents),
			(SELECT count(*) FROM knowledge_repos)`).Scan(&documents, &repositories)
		item.Counts = map[string]int{"documents": documents, "repositories": repositories}
		return item, err
	default:
		return item, nil
	}
	item.Counts = map[string]int{"total": total}
	return item, err
}
