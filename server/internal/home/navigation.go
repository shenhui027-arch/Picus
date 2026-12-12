package home

import (
	"context"
	"net/http"
	"sync"
	"time"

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

func (m *Module) navCounts(w http.ResponseWriter, r *http.Request, user auth.User) {
	items := make(map[string]navCount, len(navRoutes))
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, route := range navRoutes {
		if !user.Can(route.role) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var item navCount
			if !m.read(r.Context(), route.key, func(ctx context.Context) error {
				var err error
				item, err = m.countNavPage(ctx, route.key, user)
				return err
			}) {
				item = navCount{State: StateError}
			}
			mu.Lock()
			items[route.key] = item
			mu.Unlock()
		}()
	}
	wg.Wait()
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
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
		_, total, err = m.deps.Investigations.SearchReports(ctx, "", 0)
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
		err = m.deps.Pool.QueryRow(ctx, `SELECT count(*) FROM inspection_tasks`).Scan(&total)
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
