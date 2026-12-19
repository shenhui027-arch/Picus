package telemetry

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// maxPoints is Prometheus' own limit on points per series in a range query.
const maxPoints = 11000

const defaultRangeSpan = time.Hour

// maxRangeSpan bounds how much history one request may scan; wider ranges only produce huge answers.
const maxRangeSpan = 31 * 24 * time.Hour

type timeRange struct{ start, end time.Time }

func (t timeRange) seconds() int { return int(math.Ceil(t.end.Sub(t.start).Seconds())) }

// parseRange reads start/end (Unix seconds). Missing end means now, missing start one hour before end.
func (m *Module) parseRange(r *http.Request) (timeRange, error) {
	end, err := parseUnix(r.URL.Query().Get("end"), "end")
	if err != nil {
		return timeRange{}, err
	}
	if end.IsZero() {
		end = m.now().Truncate(10 * time.Second)
	}
	start, err := parseUnix(r.URL.Query().Get("start"), "start")
	if err != nil {
		return timeRange{}, err
	}
	if start.IsZero() {
		start = end.Add(-defaultRangeSpan)
	}
	if !start.Before(end) {
		return timeRange{}, badRequest("telemetry.invalid_time_range", "开始时间必须早于结束时间")
	}
	if end.Sub(start) > maxRangeSpan {
		return timeRange{}, badRequest("telemetry.range_too_wide", "时间范围不能超过 31 天")
	}
	return timeRange{start, end}, nil
}

// parseUnix returns the zero time for an empty value.
func parseUnix(value, name string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	seconds, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return time.Time{}, badRequest("telemetry.invalid_"+name, name+" 的格式不对，需要 Unix 秒")
	}
	return time.UnixMicro(int64(seconds * 1e6)), nil
}

// defaultStep is max(15, ceil(range/240)) seconds, about 240 points per series.
func defaultStep(rangeSeconds int) int {
	return max(15, (rangeSeconds+239)/240)
}

// parseStep reads step (seconds); an omitted step falls back to defaultStep.
func parseStep(r *http.Request, tr timeRange) (int, error) {
	value := r.URL.Query().Get("step")
	step := defaultStep(tr.seconds())
	if value != "" {
		seconds, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(seconds) || seconds <= 0 || seconds > 86400*365 {
			return 0, badRequest("telemetry.invalid_step", "step 需要是正数（秒）")
		}
		step = int(math.Ceil(seconds))
	}
	if tr.seconds()/step > maxPoints {
		return 0, badRequest("telemetry.step_too_small", "step 太小：这段时间会产生超过 11000 个点，请增大 step 或缩短时间范围")
	}
	return step, nil
}

// expandIntervals fills in Grafana's $__rate_interval and $__interval, which Prometheus does not know.
func expandIntervals(query string, step int) string {
	rate := max(step+15, 60)
	return strings.NewReplacer(
		"$__rate_interval", strconv.Itoa(rate)+"s",
		"$__interval", strconv.Itoa(step)+"s",
	).Replace(query)
}

func requireQuery(r *http.Request) (string, error) {
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		return "", badRequest("telemetry.query_required", "请输入查询语句")
	}
	return query, nil
}

func parseLimit(r *http.Request, def, maximum int) (int, error) {
	value := r.URL.Query().Get("limit")
	if value == "" {
		return def, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 {
		return 0, badRequest("telemetry.invalid_limit", "limit 需要是正整数")
	}
	return min(n, maximum), nil
}
