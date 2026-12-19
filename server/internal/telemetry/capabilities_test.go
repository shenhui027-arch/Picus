package telemetry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
)

type fakeDevices []devices.Device

func (f fakeDevices) Devices(context.Context) ([]devices.Device, error) { return f, nil }

type unavailableDevices struct{}

func (unavailableDevices) Devices(context.Context) ([]devices.Device, error) {
	return nil, errors.New("device store unavailable")
}

func TestCapabilitiesReportDevicesUnavailable(t *testing.T) {
	scenario := probeScenario{}
	prom := scenario.server(&requestLog{})
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	m.UseDevices(unavailableDevices{})

	caps := m.RefreshCapabilities(t.Context())
	if caps.DevicesErrorCode != "telemetry.capabilities_devices_unavailable" || caps.ErrorCode != "" {
		t.Fatalf("device error code = %q, probe error code = %q", caps.DevicesErrorCode, caps.ErrorCode)
	}
}

// The probe reports what the source holds per kind of object, which kinds it lacks, and finds each
// device by host name or address, saying so when a device is not in the metrics.
func TestCapabilitiesReportWhatIsThereAndBindDevices(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/query":
			_ = r.ParseForm()
			if strings.HasPrefix(r.Form.Get("query"), "count by (__name__)") {
				_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[
					{"metric":{"__name__":"node_cpu_seconds_total"},"value":[1,"8"]},
					{"metric":{"__name__":"node_uname_info"},"value":[1,"2"]},
					{"metric":{"__name__":"container_cpu_usage_seconds_total"},"value":[1,"30"]}]}}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"__name__":"node_uname_info","nodename":"web-1","instance":"10.0.0.5:9100"},"value":[1,"1"]},
				{"metric":{"__name__":"node_uname_info","nodename":"ip-10-0-0-9","instance":"10.0.0.9:9100"},"value":[1,"1"]}]}}`)
		case "/api/v1/labels":
			labels := `["__name__","instance","job","nodename"]`
			if r.URL.Query().Get("match[]") == "container_cpu_usage_seconds_total" {
				labels = `["__name__","id","image","instance","name","namespace","pod"]`
			}
			_, _ = io.WriteString(w, `{"status":"success","data":`+labels+`}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	m.UseDevices(fakeDevices{
		{ID: 1, Name: "web-1", Facts: edgeproto.HostFacts{Hostname: "web-1.example.com"}},
		{ID: 2, Name: "db", Facts: edgeproto.HostFacts{Hostname: "db", Interfaces: []edgeproto.Interface{{Addrs: []string{"10.0.0.9/24"}}}}},
		{ID: 3, Name: "cache", Facts: edgeproto.HostFacts{Hostname: "cache"}},
	})

	caps := m.RefreshCapabilities(context.Background())
	if caps.Error != "" {
		t.Fatalf("probe failed: %s", caps.Error)
	}
	status := map[string]ObjectCaps{}
	for _, object := range caps.Objects {
		status[object.Object] = object
	}
	if host := status[ObjectHost]; host.Status != "available" || host.Schema != "node_exporter" || host.Labels["host"] != "instance" {
		t.Errorf("host: %+v", host)
	}
	// cAdvisor's series carry a pod label, so pods can be looked at too.
	if pod := status[ObjectPod]; pod.Status != "available" || pod.Labels["pod"] != "pod" {
		t.Errorf("pod: %+v", pod)
	}
	if container := status[ObjectContainer]; container.Labels["container_id"] != "id" || container.Labels["container"] != "name" {
		t.Errorf("container labels: %+v", container.Labels)
	}
	if process := status[ObjectProcess]; process.Status != "absent" {
		t.Errorf("process: %+v", process)
	}
	// cache's name matches no host and every lookup finished, so it is known not to be there.
	want := map[int64]string{1: "bound instance=10.0.0.5:9100/hostname", 2: "bound instance=10.0.0.9:9100/ip", 3: "unmatched"}
	for _, host := range caps.Hosts {
		got := host.State
		if host.Label != "" {
			got += " " + host.Label + "=" + host.Value + "/" + host.MatchedBy
		}
		if got != want[host.DeviceID] {
			t.Errorf("device %d bound as %q, want %q", host.DeviceID, got, want[host.DeviceID])
		}
	}
	if len(caps.Hosts) != 3 {
		t.Errorf("%d bindings, want one per device", len(caps.Hosts))
	}
}

// Two hosts share a device's short name and neither is its full name: the device is not bound to
// either of them.
func TestHostsSharingAShortNameAreAmbiguous(t *testing.T) {
	hosts := []hostInventory{
		{schema: "node_exporter", label: "instance", entries: []inventoryEntry{
			{value: "10.0.1.1:9100", aliases: []string{"web.prod.example", "10.0.1.1"}},
			{value: "10.0.2.1:9100", aliases: []string{"web.test.example", "10.0.2.1"}},
		}},
	}
	got := bindHosts([]devices.Device{{ID: 1, Name: "web", Facts: edgeproto.HostFacts{Hostname: "web"}}}, hosts, nil, false)
	if len(got) != 1 || got[0].State != "ambiguous" || got[0].Label != "" {
		t.Fatalf("binding: %+v", got)
	}
}

func TestBindHostsPrefersAddressableMatch(t *testing.T) {
	devs := []devices.Device{{ID: 1, Name: "web", Facts: edgeproto.HostFacts{Hostname: "web.example.com"}}}
	hosts := []hostInventory{
		{schema: "node_exporter", entries: []inventoryEntry{{aliases: []string{"web.example.com"}}}},
		{schema: "otel_hostmetrics", label: "host_name", entries: []inventoryEntry{
			{value: "web.example.com", aliases: []string{"web.example.com"}},
		}},
	}
	want := HostBinding{DeviceID: 1, Device: "web", State: "bound", Schema: "otel_hostmetrics",
		Label: "host_name", Value: "web.example.com", MatchedBy: "hostname"}
	if got := bindHosts(devs, hosts, nil, false); len(got) != 1 || got[0] != want {
		t.Fatalf("binding with OTel: %+v, want %+v", got, want)
	}
	want = HostBinding{DeviceID: 1, Device: "web", State: "unknown"}
	if got := bindHosts(devs, hosts[:1], nil, false); len(got) != 1 || got[0] != want {
		t.Errorf("binding with node only: %+v, want %+v", got, want)
	}
}

type fakeAuditRecorder struct {
	err     error
	records []string
}

func (f *fakeAuditRecorder) Audit(_ context.Context, actor, action, target string) error {
	if f.err != nil {
		return f.err
	}
	f.records = append(f.records, actor+":"+action+":"+target)
	return nil
}

func TestCapabilitiesRefreshAuditBlocksOnFailure(t *testing.T) {
	var hits int
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.NotFound(w, r)
	}))
	defer prom.Close()

	m := newModule(prom.URL, "", "")
	rec := &fakeAuditRecorder{err: errors.New("audit down")}
	m.UseAudit(rec)

	admin := auth.User{Username: "admin", Role: "admin"}
	req := httptest.NewRequest(http.MethodPost, apiPrefix+"/capabilities/refresh", nil)
	w := httptest.NewRecorder()
	m.refreshCapabilities(w, req, admin)
	if w.Code != http.StatusInternalServerError || hits != 0 {
		t.Fatalf("audit failure: HTTP %d, upstream hits %d; want 500 and 0 hits", w.Code, hits)
	}

	rec.err = nil
	w2 := httptest.NewRecorder()
	m.refreshCapabilities(w2, req, admin)
	if w2.Code != http.StatusOK || len(rec.records) != 1 || rec.records[0] != "admin:telemetry.capabilities_refresh:telemetry:capabilities" {
		t.Fatalf("audit success: HTTP %d, records %v", w2.Code, rec.records)
	}
}
