package restarts

import (
	"strconv"
	"time"
)

// Forms of what restarted.
const (
	FormSystemd   = "systemd"
	FormContainer = "container"
	FormProcess   = "process"
	FormPod       = "pod"
)

// Sources of a record: the Edge's (edgeproto.RestartPassive, RestartHook, RestartBackfill) and
// SourceKube for what the server derived from a cluster.
const SourceKube = "kube"

// Record is one restart of one object. A time nobody knows is nil.
type Record struct {
	ID        int64  `json:"id"`
	ObjectKey string `json:"object_key"`
	Form      string `json:"form"`
	DeviceID  *int64 `json:"device_id"`
	ClusterID *int64 `json:"cluster_id"`
	Name      string `json:"name"`
	NodeID    *int64 `json:"node_id"`
	// Attrs: image, runtime (containers); ports; namespace, pod, container, workload_kind,
	// workload_name (pods); host (the device's or the cluster's name, for people).
	Attrs  map[string]any `json:"attrs"`
	DownAt *time.Time     `json:"down_at"`
	UpAt   *time.Time     `json:"up_at"`
	// DowntimeMS is UpAt - DownAt when both are known.
	DowntimeMS *int64 `json:"downtime_ms"`
	ExitCode   *int   `json:"exit_code"`
	Signal     string `json:"signal"`
	Reason     string `json:"reason"`
	Trigger    string `json:"trigger"`
	Restarts   *int   `json:"restarts"`
	Missed     int    `json:"missed"`
	GaveUp     bool   `json:"gave_up"`
	Source     string `json:"source"`
	Precision  string `json:"precision"`
	// Abnormal: it went down by itself (including a clean exit restarted automatically), or was given up on.
	Abnormal     bool      `json:"abnormal"`
	IncidentID   *int64    `json:"incident_id"`
	IncidentKind string    `json:"incident_kind"` // "", "single", "loop"
	CreatedAt    time.Time `json:"created_at"`
}

// At is when the restart happened, for ordering and windows: the up time, else the down time.
func (r Record) At() time.Time {
	if r.UpAt != nil {
		return *r.UpAt
	}
	return *r.DownAt
}

// abnormal says whether a record calls for an incident: given up, or down by itself (trigger not
// manual and a reason other than a stop or a clean exit without an automatic restart).
func abnormal(r Record) bool {
	return r.GaveUp || r.Trigger != "manual" && r.Reason != "stopped" && (r.Reason != "success" || r.Trigger == "auto")
}

// podKey identifies a pod container within its cluster.
func podKey(clusterID int64, namespace, pod, container string) string {
	return FormPod + "/" + strconv.FormatInt(clusterID, 10) + "/" + namespace + "/" + pod + "/" + container
}

// Hosts, as observers, gaps and cursors name them.
func deviceHost(id int64) string  { return "device:" + strconv.FormatInt(id, 10) }
func clusterHost(id int64) string { return "kube:" + strconv.FormatInt(id, 10) }

// ObjectRef names objects whose restarts are wanted; exactly one field is set.
type ObjectRef struct {
	Key       string `json:"key,omitempty"`        // one object (Record.ObjectKey)
	NodeID    int64  `json:"node_id,omitempty"`    // the objects linked to a topology node
	DeviceID  int64  `json:"device_id,omitempty"`  // every systemd unit, container and process of a host
	ClusterID int64  `json:"cluster_id,omitempty"` // every pod container of a cluster
}

// Observer is whether one form can be observed on one host.
type Observer struct {
	Host       string `json:"host"`
	Form       string `json:"form"`
	Observable bool   `json:"observable"`
	// Mode is "journal" or "properties" for systemd when reported, and empty for other forms.
	Mode string `json:"mode"`
	// Reason is an edgeproto.Observer* code, "edge_outdated", a cluster's read failure code, or
	// "list_truncated" when a pod list is incomplete.
	Reason          string     `json:"reason"`
	Detail          string     `json:"detail"`
	Hooks           bool       `json:"hooks"`
	FirstObservedAt *time.Time `json:"first_observed_at"`
	CheckedAt       time.Time  `json:"checked_at"`
}

// Coverage says whether a window was watched for some objects: "observed" (every host and form
// that matters was watched the whole window), "partial", "unobservable" (none was), or "unknown"
// (the objects lead to no host).
type Coverage struct {
	State   string         `json:"state"`
	Missing []CoverageGap  `json:"missing"`
	Forms   []FormCoverage `json:"forms"`
	// Through is the earliest known catch-up time among the required forms. Records
	// after it may still be in flight even when State is observed.
	Through *time.Time `json:"through,omitempty"`
}

// FormCoverage describes one host and form. Intervals are limited to the query window;
// FirstObservedAt and Through are the underlying observer and progress timestamps.
type FormCoverage struct {
	Host            string             `json:"host"`
	HostName        string             `json:"host_name"`
	Form            string             `json:"form"`
	State           string             `json:"state"`
	FirstObservedAt *time.Time         `json:"first_observed_at"`
	Through         *time.Time         `json:"through"`
	Intervals       []CoverageInterval `json:"intervals"`
}

// CoverageInterval is a half-open interval [From, To) with observation coverage.
type CoverageInterval struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// CoverageGap is one host and form not watched for (part of) the window.
type CoverageGap struct {
	Host     string `json:"host"`
	HostName string `json:"host_name"`
	Form     string `json:"form"`
	// Reason: the observer's reason code; "gap:<reason>" for a stretch the Edge or server reported
	// (edge_down, journal_rotated, stream_failed, buffer_lost, state_reset, pull_failed); "retention"
	// before the retained history; "not_observed_yet" when the window starts before the form was first
	// observable; "not_pulled" when the host was not read after the
	// window ended (an offline Edge, a cluster that cannot be read).
	Reason string     `json:"reason"`
	Detail string     `json:"detail,omitempty"`
	From   *time.Time `json:"from,omitempty"`
	To     *time.Time `json:"to,omitempty"`
}

// Coverage states.
const (
	CoverageObserved     = "observed"
	CoveragePartial      = "partial"
	CoverageUnobservable = "unobservable"
	CoverageUnknown      = "unknown"
)

// ObjectSummary is how often one object restarted in a window.
type ObjectSummary struct {
	ObjectKey string `json:"object_key"`
	Form      string `json:"form"`
	Name      string `json:"name"`
	DeviceID  *int64 `json:"device_id"`
	ClusterID *int64 `json:"cluster_id"`
	NodeID    *int64 `json:"node_id"`
	Count     int    `json:"count"`
	Abnormal  int    `json:"abnormal"`
	Last      Record `json:"last"`
}

// Summary is the restarts of every object in a window, the most recent first.
type Summary struct {
	From     time.Time       `json:"from"`
	To       time.Time       `json:"to"`
	Total    int             `json:"total"`
	Abnormal int             `json:"abnormal"`
	Objects  []ObjectSummary `json:"objects"`
}
