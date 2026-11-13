package logeval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type pushStream struct {
	Stream map[string]string `json:"stream"`
	Values [][]any           `json:"values"`
}

// Push writes the lines of a scenario into a real Loki through its push API, with the given extra
// stream labels, so the stand-in can be checked against the real thing. The level goes in as
// structured metadata ("level"), from which Loki derives detected_level.
func Push(ctx context.Context, baseURL string, lines []Line, labels map[string]string) error {
	ordered := append([]Line(nil), lines...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].NS < ordered[j].NS })
	url := strings.TrimRight(baseURL, "/") + "/loki/api/v1/push"
	client := &http.Client{Timeout: 30 * time.Second}
	started := time.Now()
	var sent int64
	const bytesPerSecond = 3_000_000
	for begin := 0; begin < len(ordered); begin += 4000 {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := begin + 4000
		if end > len(ordered) {
			end = len(ordered)
		}
		byService := make(map[string]*pushStream)
		for _, line := range ordered[begin:end] {
			stream := byService[line.Service]
			if stream == nil {
				streamLabels := copyLabels(labels)
				streamLabels["service_name"] = line.Service
				stream = &pushStream{Stream: streamLabels}
				byService[line.Service] = stream
			}
			value := []any{strconv.FormatInt(line.NS, 10), line.Text}
			if line.Level != "" {
				value = append(value, map[string]string{"level": line.Level})
			}
			stream.Values = append(stream.Values, value)
		}
		services := make([]string, 0, len(byService))
		for service := range byService {
			services = append(services, service)
		}
		sort.Strings(services)
		streams := make([]pushStream, 0, len(services))
		for _, service := range services {
			streams = append(streams, *byService[service])
		}
		payload, err := json.Marshal(struct {
			Streams []pushStream `json:"streams"`
		}{Streams: streams})
		if err != nil {
			return fmt.Errorf("loki push encode: %w", err)
		}
		for attempt := 0; ; attempt++ {
			// Charge retries too; prepayment also bounds the first batch's average send rate.
			sent += int64(len(payload))
			budget := time.Duration(float64(sent) / bytesPerSecond * float64(time.Second))
			if err := pushWait(ctx, time.Until(started.Add(budget))); err != nil {
				return err
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
			if err != nil {
				return fmt.Errorf("loki push request: %w", err)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("loki push: %w", err)
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 300))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				if readErr != nil {
					return fmt.Errorf("loki push response: %w", readErr)
				}
				break
			}
			if resp.StatusCode != http.StatusTooManyRequests || attempt == 8 {
				return fmt.Errorf("loki push HTTP %d: %s", resp.StatusCode, body)
			}
			if err := pushWait(ctx, time.Duration(attempt+1)*1500*time.Millisecond); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func pushWait(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
