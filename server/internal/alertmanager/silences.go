package alertmanager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

// ErrSilenceNotFound is returned by ExpireSilence for an id Alertmanager does not know.
var ErrSilenceNotFound = errors.New("silence not found")

// Silence is one silence as GET /api/v2/silences returns it, flattened.
type Silence struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"` // active, pending or expired
	Matchers  []Matcher `json:"matchers"`
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	CreatedBy string    `json:"createdBy"`
	Comment   string    `json:"comment"`
}

// NewSilence is a silence to create.
type NewSilence struct {
	Matchers  []Matcher `json:"matchers"`
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	CreatedBy string    `json:"createdBy"`
	Comment   string    `json:"comment"`
}

// Silences lists every silence Alertmanager keeps (active, pending and recently expired). It asks
// all members concurrently and keeps the most recently updated copy of each silence.
// It returns a joined error only when every member fails.
func (c *Client) Silences(ctx context.Context) ([]Silence, error) {
	addresses := c.Addresses()
	if len(addresses) == 0 {
		return nil, ErrNotConfigured
	}
	responses := make([][]struct {
		Silence
		Status struct {
			State string `json:"state"`
		} `json:"status"`
	}, len(addresses))
	errs := make([]error, len(addresses))
	var wg sync.WaitGroup
	for i, address := range addresses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = c.request(ctx, address, http.MethodGet, "/api/v2/silences", nil, &responses[i])
		}()
	}
	wg.Wait()

	if !slices.Contains(errs, nil) {
		return nil, errors.Join(errs...)
	}
	silences := make([]Silence, 0)
	positions := make(map[string]int)
	for i, response := range responses {
		if errs[i] != nil {
			continue
		}
		for _, item := range response {
			silence := item.Silence
			silence.Status = item.Status.State
			if position, exists := positions[silence.ID]; exists {
				if silence.UpdatedAt.After(silences[position].UpdatedAt) {
					silences[position] = silence
				}
				continue
			}
			positions[silence.ID] = len(silences)
			silences = append(silences, silence)
		}
	}
	return silences, nil
}

// CreateSilence tries addresses in order, moving on after a transport error or a 5xx response.
// It returns the response's silenceID, or wraps ErrRejected with up to 300 bytes of a 400 response.
func (c *Client) CreateSilence(ctx context.Context, s NewSilence) (string, error) {
	return c.createSilence(ctx, s, c.Addresses())
}

// CreateSilenceOnce is for durable approvals. A lost response is ambiguous:
// another POST, even to a different member, could create a second silence.
func (c *Client) CreateSilenceOnce(ctx context.Context, s NewSilence) (string, error) {
	addresses := c.Addresses()
	return c.createSilence(ctx, s, addresses[:min(1, len(addresses))])
}

func (c *Client) createSilence(ctx context.Context, s NewSilence, addresses []Address) (string, error) {
	if len(addresses) == 0 {
		return "", ErrNotConfigured
	}
	body, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	var errs []error
	for _, address := range addresses {
		var result struct {
			ID string `json:"silenceID"`
		}
		status, err := c.request(ctx, address, http.MethodPost, "/api/v2/silences", body, &result)
		if status == 0 || status >= http.StatusInternalServerError {
			errs = append(errs, err)
			continue
		}
		if err != nil {
			return "", err
		}
		if result.ID == "" {
			return "", fmt.Errorf("%s: missing silenceID", redactURL(address.URL))
		}
		return result.ID, nil
	}
	return "", errors.Join(errs...)
}

// ErrRejected wraps the text of a request Alertmanager refused as invalid (HTTP 400).
var ErrRejected = errors.New("alertmanager rejected the request")

// ExpireSilence ends the silence on the first member that can: a member answering 404 may only be
// behind in the cluster's gossip, so the next one is asked, as after a transport error or a 5xx. It
// returns ErrSilenceNotFound only when every member answers 404; when some answer 404 and others cannot
// be reached, the error of the unreachable ones (the silence may well exist).
func (c *Client) ExpireSilence(ctx context.Context, id string) error {
	addresses := c.Addresses()
	if len(addresses) == 0 {
		return ErrNotConfigured
	}
	endpoint := "/api/v2/silence/" + url.PathEscape(id)
	var t tally
	for _, address := range addresses {
		status, err := c.request(ctx, address, http.MethodDelete, endpoint, nil, nil)
		t.add(status, err, true)
		switch {
		case err == nil:
			return nil // the cluster passes the end on to the other members
		case status != 0 && status != http.StatusNotFound && status < http.StatusInternalServerError:
			return err
		}
	}
	if t.notFound == t.Members {
		return ErrSilenceNotFound
	}
	return errors.Join(t.errs...)
}
