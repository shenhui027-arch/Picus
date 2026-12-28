// Package alertmanager talks to the Alertmanager v2 API: it posts the alerts Picus detects itself
// and reads back what Alertmanager did with them. The address and credentials are the Alertmanager
// data source's (datasources), followed by the cluster peers of alerting.alertmanager_peers.
package alertmanager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"picus/internal/config"
	"picus/internal/httpapi"
)

// Sources is the part of datasources.Reader the client needs.
type Sources interface {
	Source(name string) config.Component
}

// ErrNotConfigured is returned by every call while no Alertmanager address is set.
var ErrNotConfigured = errors.New("alertmanager not configured")

// ErrSourceChanged invalidates any misses counted against the previous membership.
var ErrSourceChanged = errors.New("Alertmanager configuration changed during reconciliation")

// Client is safe for concurrent use. It reads the data source on every call, so a change saved in
// the console takes effect at once.
type Client struct {
	sources Sources
	peers   []string
	http    *http.Client
}

// requestTimeout bounds one call to one address.
const (
	requestTimeout   = 10 * time.Second
	maxResponseBytes = 8 << 20
)

func New(sources Sources, peers []string) *Client {
	return &Client{sources: sources, peers: peers, http: httpapi.NewSafeClient(requestTimeout)}
}

// Address is one Alertmanager to call: its base URL (no trailing slash) and Authorization header.
type Address struct {
	URL        string
	AuthHeader string
}

// Addresses lists the data source address first, then each peer with the data source's
// Authorization header; nil when the data source has no URL (peers alone do not count).
func (c *Client) Addresses() []Address {
	source := c.sources.Source("Alertmanager")
	base := strings.TrimRight(source.URL, "/")
	if base == "" {
		return nil
	}
	addresses := make([]Address, 0, 1+len(c.peers))
	addresses = append(addresses, Address{URL: base, AuthHeader: source.AuthHeader})
	for _, peer := range c.peers {
		addresses = append(addresses, Address{URL: strings.TrimRight(peer, "/"), AuthHeader: source.AuthHeader})
	}
	return addresses
}

// RunningConfig 返回第一个应答的成员的运行配置，密钥显示为 <secret>。
func (c *Client) RunningConfig(ctx context.Context) (string, error) {
	addresses := c.Addresses()
	if len(addresses) == 0 {
		return "", ErrNotConfigured
	}
	var errs []error
	for _, address := range addresses {
		var response struct {
			Config struct {
				Original string `json:"original"`
			} `json:"config"`
		}
		if _, err := c.request(ctx, address, http.MethodGet, "/api/v2/status", nil, &response); err != nil {
			errs = append(errs, err)
			continue
		}
		return response.Config.Original, nil
	}
	return "", errors.Join(errs...)
}

// Configured reports whether an Alertmanager address is set.
func (c *Client) Configured() bool { return len(c.Addresses()) > 0 }

// Alert is one alert as POST /api/v2/alerts takes it.
type Alert struct {
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations,omitempty"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	GeneratorURL string            `json:"generatorURL,omitempty"`
}

// PostAlerts posts the alerts to every address, concurrently. It returns one error per address
// that did not answer 200, in the order of Addresses, each naming the address (redacted of any
// userinfo); nil when all accepted. An empty alerts slice posts nothing. ErrNotConfigured when no
// address is set.
func (c *Client) PostAlerts(ctx context.Context, alerts []Alert) error {
	addresses := c.Addresses()
	if len(addresses) == 0 {
		return ErrNotConfigured
	}
	if len(alerts) == 0 {
		return nil
	}
	body, err := json.Marshal(alerts)
	if err != nil {
		return err
	}

	post := func(address Address) error {
		ctx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, address.URL+"/api/v2/alerts", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if address.AuthHeader != "" {
			req.Header.Set("Authorization", address.AuthHeader)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return nil
	}

	errs := make([]error, len(addresses))
	var wg sync.WaitGroup
	for i, address := range addresses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := post(address); err != nil {
				if urlErr, ok := err.(*url.Error); ok {
					err = urlErr.Err
				}
				errs[i] = fmt.Errorf("%s: %w", redactURL(address.URL), err)
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// AlertState is how Alertmanager holds one alert: State "active", "suppressed" or "unprocessed",
// with the silences and inhibiting alerts that suppress it.
type AlertState struct {
	Fingerprint string            `json:"fingerprint"`
	Labels      map[string]string `json:"labels"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"`
	State       string            `json:"state"`
	SilencedBy  []string          `json:"silencedBy"`
	InhibitedBy []string          `json:"inhibitedBy"`
}

// Matcher is one label matcher of the v2 API.
type Matcher struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	IsRegex bool   `json:"isRegex"`
	IsEqual bool   `json:"isEqual"`
}

type alertResponse struct {
	AlertState
	Status struct {
		State       string   `json:"state"`
		SilencedBy  []string `json:"silencedBy"`
		InhibitedBy []string `json:"inhibitedBy"`
	} `json:"status"`
}

// Alerts lists the alerts Alertmanager holds (active, silenced and inhibited) that match every
// matcher. It queries all members concurrently and merges by fingerprint in address order. An
// alert is suppressed if any member reports it suppressed, and its suppressing IDs are combined.
// It returns a joined error only when every member fails.
func (c *Client) Alerts(ctx context.Context, matchers []Matcher) ([]AlertState, error) {
	responses, errs := c.fetchAlerts(ctx, c.Addresses(), matchers)
	if len(responses) == 0 {
		return nil, ErrNotConfigured
	}
	if !slices.Contains(errs, nil) {
		return nil, errors.Join(errs...)
	}
	return mergeAlerts(responses, errs), nil
}

func mergeAlerts(responses [][]alertResponse, errs []error) []AlertState {
	alerts := make([]AlertState, 0)
	positions := make(map[string]int)
	for i, response := range responses {
		if errs[i] != nil {
			continue
		}
		for _, item := range response {
			position, exists := positions[item.Fingerprint]
			if !exists {
				position = len(alerts)
				positions[item.Fingerprint] = position
				alerts = append(alerts, item.initialState())
			}
			item.mergeStatus(&alerts[position])
		}
	}
	return alerts
}

func (item alertResponse) initialState() AlertState {
	alert := item.AlertState
	alert.State = item.Status.State
	alert.SilencedBy, alert.InhibitedBy = []string{}, []string{}
	return alert
}

func (item alertResponse) mergeStatus(alert *AlertState) {
	if item.Status.State == "suppressed" || len(item.Status.SilencedBy)+len(item.Status.InhibitedBy) > 0 {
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
}

// AlertRound holds the routing state of one alert round. Uncertain means some members lack it.
type AlertRound struct {
	AlertState
	Uncertain   bool
	unprocessed bool
}

// ConfirmsActive requires positive evidence from every member. Merely being present
// (for example, awaiting processing) is enough to prevent a miss, not to undo a recovery.
func (r AlertRound) ConfirmsActive(at time.Time) bool {
	return !r.Uncertain && !r.unprocessed && (r.State == "active" || r.State == "suppressed") &&
		(r.EndsAt.IsZero() || r.EndsAt.After(at))
}

// AlertRounds is the union of all members' alerts by fingerprint and UTC startsAt at millisecond precision.
type AlertRounds map[string]map[time.Time]AlertRound

// Lookup matches the precision of GET /api/v2/alerts, even when StartsAt came from a webhook.
func (r AlertRounds) Lookup(fingerprint string, startsAt time.Time) (AlertRound, bool) {
	round, ok := r[fingerprint][roundStart(startsAt)]
	if !ok {
		// A member listing this fingerprint without a start cannot establish which round it holds.
		if _, unknown := r[fingerprint][time.Time{}]; unknown {
			return AlertRound{Uncertain: true}, true
		}
	}
	return round, ok
}

func roundStart(startsAt time.Time) time.Time {
	return startsAt.UTC().Truncate(time.Millisecond)
}

// ActiveFingerprints lists all alert rounds held by any Alertmanager member.
// Unlike Alerts, it fails if any member fails: a partial list could make a firing alert look resolved.
func (c *Client) ActiveFingerprints(ctx context.Context) (AlertRounds, error) {
	return c.activeFingerprints(ctx, c.Addresses())
}

// ReconciliationSource binds a read to the exact membership used to count consecutive misses.
// The addresses stay private to the reader. Callers only need to compare successive sources.
type ReconciliationSource struct {
	addresses []Address
	Read      func(context.Context) (AlertRounds, error)
}

func (c *Client) ReconciliationSource() ReconciliationSource {
	addresses := c.Addresses()
	return ReconciliationSource{addresses: addresses, Read: func(ctx context.Context) (AlertRounds, error) {
		return c.activeFingerprints(ctx, addresses)
	}}
}

func (s ReconciliationSource) SameMembers(previous ReconciliationSource) bool {
	return slices.Equal(s.addresses, previous.addresses)
}

func (c *Client) activeFingerprints(ctx context.Context, addresses []Address) (AlertRounds, error) {
	if len(addresses) == 0 {
		return nil, ErrNotConfigured
	}
	responses, errs := c.fetchAlerts(ctx, addresses, nil)
	if !slices.Equal(addresses, c.Addresses()) {
		return nil, ErrSourceChanged
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	type key struct {
		fingerprint string
		startsAt    time.Time
	}
	fingerprints := make(AlertRounds)
	confirmedThrough := make(map[key]int)
	for member, response := range responses {
		if response == nil {
			return nil, errors.New("Alertmanager returned a null alert list")
		}
		for _, item := range response {
			if strings.TrimSpace(item.Fingerprint) == "" || (item.Status.State != "active" && item.Status.State != "suppressed" && item.Status.State != "unprocessed") {
				return nil, errors.New("Alertmanager returned an incomplete alert")
			}
			start := roundStart(item.StartsAt)
			rounds := fingerprints[item.Fingerprint]
			if rounds == nil {
				rounds = make(map[time.Time]AlertRound)
				fingerprints[item.Fingerprint] = rounds
			}
			round, exists := rounds[start]
			if !exists {
				round.AlertState = item.initialState()
			}
			// The earliest reported expiry bounds the members' agreement.
			if !item.EndsAt.IsZero() && (round.EndsAt.IsZero() || item.EndsAt.Before(round.EndsAt)) {
				round.EndsAt = item.EndsAt
			}
			round.unprocessed = round.unprocessed || item.Status.State == "unprocessed"
			item.mergeStatus(&round.AlertState)
			// Advance once per member, and only if every preceding member listed this round.
			k := key{item.Fingerprint, start}
			if confirmedThrough[k] == member {
				confirmedThrough[k] = member + 1
			}
			round.Uncertain = confirmedThrough[k] != len(responses)
			rounds[start] = round
		}
	}
	return fingerprints, nil
}

func (c *Client) fetchAlerts(ctx context.Context, addresses []Address, matchers []Matcher) ([][]alertResponse, []error) {
	query := url.Values{
		"active": {"true"}, "silenced": {"true"}, "inhibited": {"true"}, "unprocessed": {"true"},
	}
	addMatcherFilters(query, matchers)
	endpoint := "/api/v2/alerts?" + query.Encode()

	responses := make([][]alertResponse, len(addresses))
	errs := make([]error, len(addresses))
	var wg sync.WaitGroup
	for i, address := range addresses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, err := c.request(ctx, address, http.MethodGet, endpoint, nil, &responses[i])
			if err == nil && status != http.StatusOK {
				err = fmt.Errorf("Alertmanager alert list returned HTTP %d", status)
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	return responses, errs
}

func addMatcherFilters(query url.Values, matchers []Matcher) {
	for _, matcher := range matchers {
		op := "="
		switch {
		case matcher.IsRegex && matcher.IsEqual:
			op = "=~"
		case matcher.IsRegex:
			op = "!~"
		case !matcher.IsEqual:
			op = "!="
		}
		query.Add("filter", matcher.Name+op+strconv.Quote(matcher.Value))
	}
}

// request returns the response status, or zero if the member did not answer.
func (c *Client) request(ctx context.Context, address Address, method, endpoint string, body []byte, result any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	addressError := func(err error) error {
		if urlErr, ok := err.(*url.Error); ok {
			err = urlErr.Err
		}
		return fmt.Errorf("%s: %w", redactURL(address.URL), err)
	}
	req, err := http.NewRequestWithContext(ctx, method, address.URL+endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, addressError(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if address.AuthHeader != "" {
		req.Header.Set("Authorization", address.AuthHeader)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, addressError(err)
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		detail := strings.TrimSpace(string(body))
		if method == http.MethodPost && status == http.StatusBadRequest {
			detail = strings.ToValidUTF8(detail[:min(len(detail), 300)], "")
			return status, fmt.Errorf("%w: %s", ErrRejected, detail)
		}
		return status, addressError(fmt.Errorf("HTTP %d: %s", status, detail))
	}
	if result != nil {
		limit := &io.LimitedReader{R: resp.Body, N: maxResponseBytes + 1}
		decoder := json.NewDecoder(limit)
		if err := decoder.Decode(result); err != nil {
			return status, addressError(err)
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			return status, addressError(errors.New("invalid trailing data in Alertmanager response"))
		}
		if limit.N <= 0 {
			return status, addressError(fmt.Errorf("alertmanager response exceeds %d bytes", maxResponseBytes))
		}
	}
	return status, nil
}

func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}
