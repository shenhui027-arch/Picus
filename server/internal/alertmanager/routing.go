package alertmanager

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/config"
)

// PicusWebhookPath is the alert webhook of Picus: a receiver with a webhook_config whose URL path ends
// in it is a Picus receiver.
const PicusWebhookPath = "/api/v1/incidents/alertmanager"

// Routing is an Alertmanager configuration's route tree, walked the way Alertmanager walks it: the
// configuration is parsed and checked by Alertmanager's own package (config.Load, the checks of amtool
// check-config, file references aside); the walk is ours, since Alertmanager's dispatch package
// pulls in its cluster code and with it MPL-licensed modules.
type Routing struct {
	root *route
	// PicusReceivers is the set of receivers that may be Picus: a webhook whose URL path is Picus's
	// alert webhook, or one whose URL cannot be seen. Alertmanager's /api/v2/status shows every webhook
	// URL as <secret>, and a url_file is not read, so from a running Alertmanager a webhook receiver
	// counts as Picus unless its URL shows otherwise.
	PicusReceivers map[string]struct{}
	// SurePicusReceivers is the stricter set for what must reach Picus alone (shadow alerts): every
	// integration of the receiver is a webhook that is shown to be Picus, by its URL path or, when
	// the URL is hidden, by the token file of Picus's generated configuration or the receiver name
	// picus that the generated configuration and the deployment guide use.
	SurePicusReceivers map[string]struct{}
}

// PicusTokenFile is the base name of the token file in the configuration Picus generates.
const PicusTokenFile = "picus_webhook_token"

// PicusReceiver is the receiver name of the generated configuration and of the deployment guide.
const PicusReceiver = "picus"

// surePicus reports whether a receiver delivers to Picus and nowhere else.
func surePicus(receiver config.Receiver) bool {
	if len(receiver.WebhookConfigs) == 0 {
		return false
	}
	others := receiver
	others.Name, others.WebhookConfigs = "", nil
	if !reflect.ValueOf(others).IsZero() {
		return false
	}
	for _, webhook := range receiver.WebhookConfigs {
		if webhook.URL != nil && webhook.URL.URL != nil && webhook.URL.URL.Host != "" {
			if !strings.HasSuffix(webhook.URL.URL.Path, PicusWebhookPath) {
				return false
			}
			continue
		}
		if receiver.Name == PicusReceiver {
			continue
		}
		auth := webhook.HTTPConfig
		if auth == nil || auth.Authorization == nil || path.Base(auth.Authorization.CredentialsFile) != PicusTokenFile {
			return false
		}
	}
	return true
}

// route is one node of the tree with the settings it ends up with: receiver and timers inherited from
// its parent where it sets none, time intervals its own.
type route struct {
	conf                     *config.Route
	receiver                 string
	groupWait, groupInterval time.Duration
	mute, active             []string
	children                 []*route
}

// Alertmanager's defaults for the root route.
const (
	defaultGroupWait     = 30 * time.Second
	defaultGroupInterval = 5 * time.Minute
)

func newRoute(conf *config.Route, parent *route) *route {
	r := &route{conf: conf, receiver: conf.Receiver, mute: conf.MuteTimeIntervals, active: conf.ActiveTimeIntervals,
		groupWait: defaultGroupWait, groupInterval: defaultGroupInterval}
	if parent != nil {
		if r.receiver == "" {
			r.receiver = parent.receiver
		}
		r.groupWait, r.groupInterval = parent.groupWait, parent.groupInterval
	}
	if conf.GroupWait != nil {
		r.groupWait = time.Duration(*conf.GroupWait)
	}
	if conf.GroupInterval != nil {
		r.groupInterval = time.Duration(*conf.GroupInterval)
	}
	for _, child := range conf.Routes {
		r.children = append(r.children, newRoute(child, r))
	}
	return r
}

// matches reports whether every matcher of the node (match, match_re and matchers alike) holds.
func (r *route) matches(labels map[string]string) bool {
	for name, value := range r.conf.Match {
		if labels[name] != value {
			return false
		}
	}
	for name, re := range r.conf.MatchRE {
		if !re.MatchString(labels[name]) {
			return false
		}
	}
	for _, m := range r.conf.Matchers {
		if !m.Matches(labels[m.Name]) {
			return false
		}
	}
	return true
}

// match is the walk: a node that matches hands the alert to its children in order, stopping after the
// first that matched unless that one says continue; when no child matched, the node itself is where
// the alert goes.
func (r *route) match(labels map[string]string, consulted func(*route)) []*route {
	if consulted != nil {
		consulted(r)
	}
	if !r.matches(labels) {
		return nil
	}
	var all []*route
	for _, child := range r.children {
		hits := child.match(labels, consulted)
		all = append(all, hits...)
		if len(hits) > 0 && !child.conf.Continue {
			break
		}
	}
	if len(all) == 0 {
		all = append(all, r)
	}
	return all
}

// ParseRouting parses and checks an alertmanager.yml (config.Load) and builds its route tree.
func ParseRouting(yaml string) (*Routing, error) {
	cfg, err := config.Load(yaml)
	if err != nil {
		return nil, err
	}
	routing := &Routing{root: newRoute(cfg.Route, nil), PicusReceivers: make(map[string]struct{}), SurePicusReceivers: make(map[string]struct{})}
	for _, receiver := range cfg.Receivers {
		if surePicus(receiver) {
			routing.SurePicusReceivers[receiver.Name] = struct{}{}
		}
		for _, webhook := range receiver.WebhookConfigs {
			hidden := webhook.URL == nil || webhook.URL.URL == nil || webhook.URL.URL.Host == ""
			if hidden || strings.HasSuffix(webhook.URL.URL.Path, PicusWebhookPath) {
				routing.PicusReceivers[receiver.Name] = struct{}{}
				break
			}
		}
	}
	return routing, nil
}

// RouteHit is one route an alert matches: the receiver it notifies and the route's timers.
type RouteHit struct {
	Receiver      string
	Picus         bool // the receiver may be a Picus receiver (PicusReceivers)
	SurePicus     bool // the receiver delivers to Picus and nowhere else (SurePicusReceivers)
	GroupWait     time.Duration
	GroupInterval time.Duration
	// MuteTimeIntervals and ActiveTimeIntervals name the route's time intervals.
	MuteTimeIntervals   []string
	ActiveTimeIntervals []string
}

// matcherLabels lists the label names the node's matchers read.
func (r *route) matcherLabels() []string {
	var names []string
	for name := range r.conf.Match {
		names = append(names, name)
	}
	for name := range r.conf.MatchRE {
		names = append(names, name)
	}
	for _, m := range r.conf.Matchers {
		names = append(names, m.Name)
	}
	return names
}

// Match lists the routes an alert with these labels reaches, depth first, left to right, honouring continue.
func (r *Routing) Match(labels map[string]string) []RouteHit {
	return r.hits(r.root.match(labels, nil))
}

// MatchFixed is Match for every alert that carries these labels plus any others with any values. The
// hits hold for all of them only when no route consulted on the way reads another label; those other
// labels are returned sorted, and the hits prove nothing when there are any.
func (r *Routing) MatchFixed(fixed map[string]string) ([]RouteHit, []string) {
	var varying []string
	routes := r.root.match(fixed, func(node *route) {
		for _, name := range node.matcherLabels() {
			if _, ok := fixed[name]; !ok && !slices.Contains(varying, name) {
				varying = append(varying, name)
			}
		}
	})
	slices.Sort(varying)
	return r.hits(routes), varying
}

func (r *Routing) hits(routes []*route) []RouteHit {
	hits := make([]RouteHit, 0, len(routes))
	for _, route := range routes {
		_, picus := r.PicusReceivers[route.receiver]
		_, sure := r.SurePicusReceivers[route.receiver]
		hits = append(hits, RouteHit{
			Receiver: route.receiver, Picus: picus, SurePicus: sure, GroupWait: route.groupWait, GroupInterval: route.groupInterval,
			MuteTimeIntervals: slices.Clone(route.mute), ActiveTimeIntervals: slices.Clone(route.active),
		})
	}
	return hits
}

// Receivers lists the receivers an alert with these labels is sent to, in Match order; one name per
// matched route, so a receiver reached twice appears twice.
func (r *Routing) Receivers(labels map[string]string) []string {
	hits := r.Match(labels)
	receivers := make([]string, 0, len(hits))
	for _, hit := range hits {
		receivers = append(receivers, hit.Receiver)
	}
	return receivers
}

// Routing reads the configuration Alertmanager runs (GET /api/v2/status, config.original) from the
// first member that answers and parses it.
func (c *Client) Routing(ctx context.Context) (*Routing, error) {
	running, err := c.RunningConfig(ctx)
	if err != nil {
		return nil, err
	}
	return ParseRouting(running)
}

// GroupAlert is one alert of an alert group (GET /api/v2/alerts/groups).
type GroupAlert struct {
	Fingerprint string
	State       string // active, suppressed, unprocessed
	SilencedBy  []string
	InhibitedBy []string
	// MutedBy names the time intervals that mute the alert's group right now (mute_time_intervals,
	// or outside active_time_intervals). Alertmanager older than 0.28 does not report it: nil.
	MutedBy []string
}

// Group is one alert group: the receiver its route notifies and the alerts matching the request.
type Group struct {
	Receiver string
	Labels   map[string]string
	Alerts   []GroupAlert
}

// Groups lists the alert groups holding alerts that match every matcher, muted ones included
// (muted=true, active/silenced/inhibited=true), asking every member concurrently. The groups are
// merged by receiver and group labels; an alert in a merged group is merged by fingerprint as Alerts
// merges (any member suppressed wins; SilencedBy, InhibitedBy and MutedBy are unions). Coverage says
// how many members answered: a group missing from an incomplete answer may be on a member that did
// not. A joined error only when no member answers.
func (c *Client) Groups(ctx context.Context, matchers []Matcher) ([]Group, Coverage, error) {
	addresses := c.Addresses()
	if len(addresses) == 0 {
		return nil, Coverage{}, ErrNotConfigured
	}
	query := url.Values{
		"active": {"true"}, "silenced": {"true"}, "inhibited": {"true"}, "muted": {"true"},
	}
	addMatcherFilters(query, matchers)
	endpoint := "/api/v2/alerts/groups?" + query.Encode()

	responses := make([][]struct {
		Receiver struct {
			Name string `json:"name"`
		} `json:"receiver"`
		Labels map[string]string `json:"labels"`
		Alerts []struct {
			Fingerprint string `json:"fingerprint"`
			Status      struct {
				State       string   `json:"state"`
				SilencedBy  []string `json:"silencedBy"`
				InhibitedBy []string `json:"inhibitedBy"`
				MutedBy     []string `json:"mutedBy"`
			} `json:"status"`
		} `json:"alerts"`
	}, len(addresses))
	errs := make([]error, len(addresses))
	var wg sync.WaitGroup
	for i, address := range addresses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = c.request(ctx, address, http.MethodGet, endpoint, nil, &responses[i])
		}()
	}
	wg.Wait()

	var t tally
	for _, err := range errs {
		t.add(0, err, false)
	}
	if t.Answered == 0 {
		return nil, t.Coverage, errors.Join(t.errs...)
	}
	groups := make([]Group, 0)
	groupPositions := make(map[struct{ receiver, labels string }]int)
	var alertPositions []map[string]int
	for i, response := range responses {
		if errs[i] != nil {
			continue
		}
		for _, reported := range response {
			key := struct{ receiver, labels string }{receiver: reported.Receiver.Name}
			if len(reported.Labels) > 0 {
				labels, _ := json.Marshal(reported.Labels) // String maps have sorted keys and always marshal.
				key.labels = string(labels)
			}
			position, exists := groupPositions[key]
			if !exists {
				position = len(groups)
				groupPositions[key] = position
				groups = append(groups, Group{Receiver: reported.Receiver.Name, Labels: reported.Labels})
				alertPositions = append(alertPositions, make(map[string]int))
			}
			group := &groups[position]
			positions := alertPositions[position]
			for _, item := range reported.Alerts {
				position, exists := positions[item.Fingerprint]
				if !exists {
					position = len(group.Alerts)
					positions[item.Fingerprint] = position
					group.Alerts = append(group.Alerts, GroupAlert{
						Fingerprint: item.Fingerprint,
						State:       item.Status.State,
						SilencedBy:  []string{},
						InhibitedBy: []string{},
					})
				}
				alert := &group.Alerts[position]
				if item.Status.State == "suppressed" {
					alert.State = "suppressed"
				}
				for _, id := range item.Status.SilencedBy {
					if !slices.Contains(alert.SilencedBy, id) {
						alert.SilencedBy = append(alert.SilencedBy, id)
					}
				}
				for _, id := range item.Status.InhibitedBy {
					if !slices.Contains(alert.InhibitedBy, id) {
						alert.InhibitedBy = append(alert.InhibitedBy, id)
					}
				}
				for _, name := range item.Status.MutedBy {
					if !slices.Contains(alert.MutedBy, name) {
						alert.MutedBy = append(alert.MutedBy, name)
					}
				}
			}
		}
	}
	return groups, t.Coverage, nil
}
