package home

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
)

type navSearchItem struct {
	Kind  string `json:"kind"`
	Path  string `json:"path"`
	Title string `json:"title"`
	Key   string `json:"key,omitempty"`
	incidents.TitleTranslation
}

type navSearchResponse struct {
	Items  []navSearchItem `json:"items"`
	Failed []string        `json:"failed"`
}

func (m *Module) navSearch(w http.ResponseWriter, r *http.Request, user auth.User) {
	query := r.URL.Query()
	limit, ok := httpapi.PositiveInt(query.Get("limit"), 5)
	if !ok || limit > 10 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "nav.limit_invalid", "limit 必须在 1 到 10 之间")
		return
	}
	keyword := strings.TrimSpace(query.Get("q"))
	if !utf8.ValidString(keyword) || utf8.RuneCountInString(keyword) > 100 || strings.ContainsRune(keyword, 0) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "nav.query_invalid", "q 须为有效文本且最多 100 字符")
		return
	}
	body := navSearchResponse{Items: []navSearchItem{}, Failed: []string{}}
	if keyword == "" {
		httpapi.WriteJSON(w, http.StatusOK, body)
		return
	}
	needle := strings.ToLower(keyword)
	for _, route := range navRoutes {
		if user.Can(route.role) && (strings.Contains(strings.ToLower(route.title), needle) ||
			strings.Contains(route.path, needle) || strings.Contains(strings.ToLower(route.keywords), needle)) {
			body.Items = append(body.Items, navSearchItem{Kind: "route", Path: route.path, Title: route.title, Key: route.key})
			if len(body.Items) == limit {
				break
			}
		}
	}

	sources := []struct {
		kind  string
		read  func(context.Context, string, int) ([]navSearchItem, error)
		items []navSearchItem
		ok    bool
	}{
		{kind: "device", read: m.searchDevices},
		{kind: "incident", read: m.searchIncidents},
		{kind: "report", read: m.searchReports},
		{kind: "conversation", read: func(ctx context.Context, keyword string, limit int) ([]navSearchItem, error) {
			return m.searchConversations(ctx, user, keyword, limit)
		}},
	}
	var wg sync.WaitGroup
	for i := range sources {
		source := &sources[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			source.ok = m.read(r.Context(), "search "+source.kind, func(ctx context.Context) error {
				var err error
				source.items, err = source.read(ctx, keyword, limit)
				return err
			})
		}()
	}
	wg.Wait()
	for _, source := range sources {
		if source.ok {
			body.Items = append(body.Items, source.items...)
		} else {
			body.Failed = append(body.Failed, source.kind)
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) searchDevices(ctx context.Context, keyword string, limit int) ([]navSearchItem, error) {
	devices, err := m.deps.Devices.Devices(ctx)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(keyword)
	items := make([]navSearchItem, 0, limit)
	for _, device := range devices {
		id := strconv.FormatInt(device.ID, 10)
		if id == keyword || strings.Contains(strings.ToLower(device.Name), needle) || strings.Contains(strings.ToLower(device.PrimaryIP), needle) {
			items = append(items, navSearchItem{Kind: "device", Path: "/devices/hosts/" + id, Title: device.Name})
			if len(items) == limit {
				break
			}
		}
	}
	return items, nil
}

func (m *Module) searchIncidents(ctx context.Context, keyword string, limit int) ([]navSearchItem, error) {
	rows, _, err := m.deps.Incidents.Search(ctx, incidents.Query{Keyword: keyword}, limit)
	items := make([]navSearchItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, navSearchItem{Kind: "incident", Path: fmt.Sprintf("/incidents/%d", row.ID), Title: row.Title, TitleTranslation: row.TitleTranslation})
	}
	return items, err
}

func (m *Module) searchReports(ctx context.Context, keyword string, limit int) ([]navSearchItem, error) {
	rows, _, err := m.deps.Investigations.SearchReports(ctx, keyword, limit)
	items := make([]navSearchItem, 0, len(rows))
	for _, row := range rows {
		path := fmt.Sprintf("/incidents/%d?report=%d#investigation", row.IncidentID, row.ID)
		items = append(items, navSearchItem{Kind: "report", Path: path, Title: row.Title})
	}
	return items, err
}

func (m *Module) searchConversations(ctx context.Context, user auth.User, keyword string, limit int) ([]navSearchItem, error) {
	rows, _, err := m.deps.Assistant.SearchConversations(ctx, user, keyword, limit)
	items := make([]navSearchItem, 0, len(rows))
	for _, row := range rows {
		title := row.Title
		if title == "" {
			title = "新会话"
		}
		items = append(items, navSearchItem{Kind: "conversation", Path: fmt.Sprintf("/assistant/%d", row.ID), Title: title})
	}
	return items, err
}
