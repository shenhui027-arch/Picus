package devices_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"picus/internal/devices"
	"picus/internal/edgeproto"
)

const (
	machineA = "123456789abcdef0123456789abcdef0"
	machineB = "23456789abcdef0123456789abcdef01"
	bootA    = "12345678-1234-4321-8123-123456789abc"
	bootB    = "23456789-1234-4321-8123-123456789abc"
)

func deviceAgentPath(deviceID, agentID int64) string {
	return "/api/v1/devices/" + itoa(deviceID) + "/agents/" + itoa(agentID)
}

func expectCapabilities(t *testing.T, a devices.Agent, want ...devices.Capability) {
	t.Helper()
	if !slices.Equal(a.Capabilities, want) {
		t.Errorf("agent %d (%s): capabilities = %v, want %v", a.ID, a.Runtime, a.Capabilities, want)
	}
}

func expectBothEdges(t *testing.T, d devices.Device) {
	t.Helper()
	if !slices.Equal(d.EdgeRuntimes, []string{"host", "k8s"}) || len(d.Agents) != 2 ||
		d.Agents[0].Runtime != "host" || d.Agents[1].Runtime != "k8s" {
		t.Fatalf("runtimes = %v, agents = %+v", d.EdgeRuntimes, d.Agents)
	}
	expectCapabilities(t, d.Agents[0], devices.CapabilityHost, devices.CapabilityTerminal, devices.CapabilityAction, devices.CapabilitySkill)
	expectCapabilities(t, d.Agents[1], devices.CapabilityContainers, devices.CapabilityKube)
}

func expectAllCapabilities(t *testing.T, d devices.Device) {
	t.Helper()
	if len(d.Agents) != 1 {
		t.Fatalf("agents = %+v, want one", d.Agents)
	}
	expectCapabilities(t, d.Agents[0], devices.CapabilityHost, devices.CapabilityTerminal, devices.CapabilityAction,
		devices.CapabilitySkill, devices.CapabilityContainers, devices.CapabilityKube)
}

func TestEnrollBothEdgesOfOneMachineMakesOneDevice(t *testing.T) {
	for _, pair := range [][2]string{{"host", "k8s"}, {"k8s", "host"}} {
		t.Run(pair[0]+"-first", func(t *testing.T) {
			e := setup(t, t.TempDir())
			first := e.enrollAs("node", pair[0], machineA, bootA)
			second := e.enrollAs("node", pair[1], machineA, bootA)
			list := e.listDevices()
			if first.ID != second.ID || len(list) != 1 || list[0].ID != first.ID {
				t.Fatalf("enrollment IDs %d and %d, device count %d", first.ID, second.ID, len(list))
			}
			expectBothEdges(t, list[0])
			if n := e.count(`SELECT count(*) FROM device_events WHERE device_id = $1 AND kind = 'agent_joined'
				AND agent_id IN (SELECT id FROM edge_agents WHERE device_id = $1)`, first.ID); n != 2 {
				t.Errorf("agent_joined events = %d, want one per enrollment", n)
			}
			if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'device.enroll' AND target LIKE $1`,
				"%joined device/"+itoa(first.ID)); n != 1 {
				t.Errorf("join audit rows = %d, want 1", n)
			}
			for _, path := range []string{"/api/v1/devices", "/api/v1/devices/" + itoa(first.ID)} {
				status, body := e.do(http.MethodGet, path, e.viewerCookie, nil)
				raw := string(body)
				if status != http.StatusOK || strings.Contains(raw, "boot_id") || strings.Contains(raw, machineA) ||
					!strings.Contains(raw, `"machine_id":"12345678"`) {
					t.Errorf("identity exposure in %s: %d %s", path, status, body)
				}
			}
		})
	}
}

func TestEnrollWithoutMachineIDStaysSeparate(t *testing.T) {
	e := setup(t, t.TempDir())
	host := e.enrollAs("node", "host", "", bootA)
	k8s := e.enrollAs("node", "k8s", "", bootA)
	if n := len(e.listDevices()); host.ID == k8s.ID || n != 2 {
		t.Fatalf("enrollment IDs %d and %d, device count %d", host.ID, k8s.ID, n)
	}
}

func reportMachine(t *testing.T, conn *websocket.Conn, mode, machineID, bootID string) {
	t.Helper()
	f := facts("node")
	f.EdgeRuntime, f.MachineID, f.BootID = mode, machineID, bootID
	send(t, conn, edgeproto.TypeFacts, "", f)
}

func TestEnrollClonedMachinesAreFlagged(t *testing.T) {
	e := setup(t, t.TempDir())
	a := e.enrollAs("node", "host", machineA, bootA)
	e.bringOnline(a, "1.0")
	b := e.enrollAs("node", "host", machineA, bootB)
	if a.ID == b.ID || !e.getDevice(a.ID).MachineConflict || !e.getDevice(b.ID).MachineConflict {
		t.Fatalf("clone flags = %+v", e.listDevices())
	}
	conn := e.bringOnline(b, "1.0")
	reportMachine(t, conn, "host", machineB, bootB)
	eventually(t, "both clone flags clear", func() bool {
		return !e.getDevice(a.ID).MachineConflict && !e.getDevice(b.ID).MachineConflict
	})
}

func TestEnrollOfflineCloneOfOtherRuntimeStaysSeparate(t *testing.T) {
	e := setup(t, t.TempDir())
	host := e.enrollAs("node", "host", machineA, bootA)
	mustExec(t, e.pool, "UPDATE edge_agents SET last_seen_at = now() - interval '1 hour' WHERE device_id = $1", host.ID)
	pod := e.enrollAs("node", "k8s", machineA, bootB)
	if host.ID == pod.ID || !e.getDevice(host.ID).MachineConflict || !e.getDevice(pod.ID).MachineConflict {
		t.Fatalf("offline clone was not kept separate and flagged: %+v", e.listDevices())
	}
}

func TestDeviceMachineConflictPeers(t *testing.T) {
	e := setup(t, t.TempDir())
	host := e.enrollAs("host-node", "host", machineA, bootA)
	e.enrollAs("host-node", "k8s", machineA, bootA)
	current := e.getDevice(host.ID)
	expectBothEdges(t, current)
	agent := current.Agents[1]
	status, body := e.do(http.MethodPost, deviceAgentPath(host.ID, agent.ID)+"/split", e.adminCookie, nil)
	var split struct {
		ID int64 `json:"device_id"`
	}
	if status != http.StatusCreated || json.Unmarshal(body, &split) != nil || split.ID == 0 {
		t.Fatalf("split: %d %s", status, body)
	}

	pod := e.enrollAs("cluster-node", "k8s", machineA, bootB)
	e.bringOnline(pod, "1.0")
	samePrefix := machineA[:31] + "1"
	other := e.enrollAs("unrelated", "host", samePrefix, bootA)
	want := map[int64][]devices.MachineConflictPeer{
		host.ID:  {{ID: pod.ID, Name: "cluster-node", Status: "online", EdgeRuntimes: []string{"k8s"}}},
		pod.ID:   {{ID: host.ID, Name: "host-node", Status: "offline", EdgeRuntimes: []string{"host"}}},
		split.ID: {},
		other.ID: {},
	}
	type deviceResponse struct {
		ID    int64           `json:"id"`
		Peers json.RawMessage `json:"machine_conflict_with"`
	}
	check := func(d deviceResponse) {
		t.Helper()
		var peers []devices.MachineConflictPeer
		decoder := json.NewDecoder(strings.NewReader(string(d.Peers)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&peers); err != nil {
			t.Fatalf("device %d machine_conflict_with: %v (%s)", d.ID, err, d.Peers)
		}
		if expected, ok := want[d.ID]; !ok || !reflect.DeepEqual(peers, expected) {
			t.Errorf("device %d machine_conflict_with = %+v, want %+v", d.ID, peers, expected)
		}
	}
	get := func(path string) []byte {
		t.Helper()
		status, body := e.do(http.MethodGet, path, e.viewerCookie, nil)
		raw := string(body)
		if status != http.StatusOK || strings.Contains(raw, `"boot_id"`) ||
			strings.Contains(raw, machineA) || strings.Contains(raw, samePrefix) {
			t.Fatalf("%s: %d %s", path, status, body)
		}
		return body
	}
	var list struct{ Items []deviceResponse }
	if err := json.Unmarshal(get("/api/v1/devices"), &list); err != nil || len(list.Items) != len(want) {
		t.Fatalf("device list: %+v (%v)", list, err)
	}
	for _, item := range list.Items {
		check(item)
		var detail struct{ Device deviceResponse }
		if err := json.Unmarshal(get("/api/v1/devices/"+itoa(item.ID)), &detail); err != nil || detail.Device.ID != item.ID {
			t.Fatalf("device %d detail: %+v (%v)", item.ID, detail, err)
		}
		check(detail.Device)
	}
}

func TestLegacyEdgeIdentityKeepsBothDevicesAndHistory(t *testing.T) {
	for _, c := range []struct{ name, hostBoot string }{
		{"different-boot", bootA},
		{"unknown-boot", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t, t.TempDir())
			host := e.enrollAs("node", "host", machineA, c.hostBoot)
			mustExec(t, e.pool, "UPDATE edge_agents SET last_seen_at = now() - interval '1 hour' WHERE device_id = $1", host.ID)
			pod := e.enrollAs("node", "k8s", "", "")
			agentIDs := []int64{e.getDevice(host.ID).Agents[0].ID, e.getDevice(pod.ID).Agents[0].ID}
			requests := make([]int64, 2)
			for i, id := range []int64{host.ID, pod.ID} {
				if err := e.pool.QueryRow(t.Context(), `INSERT INTO action_requests
					(action, steps, risk, device_id, reason, source, requested_by, status, expires_at)
					VALUES ('terminal', '[]', 'low', $1, '', 'manual', 'operator', 'pending', now())
					RETURNING id`, id).Scan(&requests[i]); err != nil {
					t.Fatal(err)
				}
				request := requests[i]
				t.Cleanup(func() { mustExec(t, e.pool, "DELETE FROM action_requests WHERE id = $1", request) })
			}
			conn := e.bringOnline(pod, "1.0")
			reportMachine(t, conn, "k8s", machineA, bootB)
			send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: time.Now(), CPUPercent: pct(21)}})
			eventually(t, "legacy Edge facts and subsequent heartbeat stored", func() bool {
				return e.count("SELECT count(*) FROM edge_agents WHERE id = $1 AND boot_id = $2 AND metrics IS NOT NULL",
					agentIDs[1], bootB) == 1
			})
			for i, id := range []int64{host.ID, pod.ID} {
				d := e.getDevice(id)
				if !d.MachineConflict || len(d.Agents) != 1 || d.Agents[0].ID != agentIDs[i] {
					t.Errorf("device %d did not retain its Edge and warning: %+v", id, d)
				}
				if n := e.count("SELECT count(*) FROM action_requests WHERE id = $1 AND device_id = $2", requests[i], id); n != 1 {
					t.Errorf("request %d no longer belongs to device %d", requests[i], id)
				}
			}
			if n := e.count("SELECT count(*) FROM audit_log WHERE action = 'device.merge'"); n != 0 {
				t.Errorf("automatic merge audit entries = %d", n)
			}
		})
	}
}

func replyToCall(t *testing.T, conn *websocket.Conn, method string, value any) {
	t.Helper()
	frame := readEnvelope(t, conn)
	var r edgeproto.Request
	if frame.Type != edgeproto.TypeRequest || json.Unmarshal(frame.Payload, &r) != nil || r.Method != method {
		t.Fatalf("expected %s request, got %s %s", method, frame.Type, frame.Payload)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	send(t, conn, edgeproto.TypeResponse, frame.ID, edgeproto.Response{Result: raw})
}

func expectCall(t *testing.T, e *env, d enrolled, conn *websocket.Conn, method string, params any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		raw, err := e.mod.Call(ctx, d.ID, method, params)
		if err == nil && string(raw) != "true" {
			done <- errors.New("unexpected Edge result")
			return
		}
		done <- err
	}()
	replyToCall(t, conn, method, true)
	if err := <-done; err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

func TestDaemonSetOnlyDoesEverything(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enrollAs("node", "k8s", machineA, bootA)
	conn := e.bringOnline(d, "1.0")
	expectAllCapabilities(t, e.getDevice(d.ID))
	expectCall(t, e, d, conn, edgeproto.MethodActionRun, nil)
	openStream(t, e, context.Background(), d, conn)
}

func TestHostEdgeJoiningTakesOverHostLayer(t *testing.T) {
	e := setup(t, t.TempDir())
	k8s := e.enrollAs("node", "k8s", machineA, bootA)
	podConn := e.bringOnline(k8s, "1.0")
	host := e.enrollAs("node", "host", machineA, bootA)
	hostConn := e.bringOnline(host, "1.1")
	expectBothEdges(t, e.getDevice(host.ID))
	expectCall(t, e, host, hostConn, edgeproto.MethodInspectRun, nil)
	expectCall(t, e, host, hostConn, edgeproto.MethodActionRun, nil)
	expectCall(t, e, host, podConn, edgeproto.MethodKubeGet, nil)
	expectCall(t, e, host, podConn, edgeproto.MethodSkillToolRun, edgeproto.SkillToolRunParams{Container: "container"})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type outcome struct {
		raw json.RawMessage
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		raw, err := e.mod.Call(ctx, host.ID, edgeproto.MethodTopologyObserve, nil)
		done <- outcome{raw, err}
	}()
	// Answer from the container owner first so the test also exercises concurrent dispatch.
	replyToCall(t, podConn, edgeproto.MethodTopologyObserve, edgeproto.HostObservation{
		Containers: []edgeproto.Container{{ID: "pod-container"}}, Truncated: map[string]int{"containers": 2},
		Incomplete: map[string]string{"containers": "partial"},
	})
	replyToCall(t, hostConn, edgeproto.MethodTopologyObserve, edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{{Port: 1234}},
		Missing:   map[string]string{"containers": "not_enabled", "arp": "unavailable"},
	})
	answer := <-done
	var obs edgeproto.HostObservation
	if answer.err != nil || json.Unmarshal(answer.raw, &obs) != nil ||
		len(obs.Listeners) != 1 || obs.Listeners[0].Port != 1234 || len(obs.Containers) != 1 || obs.Containers[0].ID != "pod-container" ||
		obs.Missing["containers"] != "" || obs.Missing["arp"] != "unavailable" ||
		obs.Truncated["containers"] != 2 || obs.Incomplete["containers"] != "partial" {
		t.Fatalf("merged observation = %s (%v)", answer.raw, answer.err)
	}
	openStream(t, e, ctx, host, hostConn)
}

func expectRevoked(t *testing.T, e *env, credential string) {
	t.Helper()
	conn, response, err := e.dial(credential)
	if conn != nil {
		_ = conn.CloseNow()
	}
	if err == nil || response == nil || response.StatusCode != http.StatusUnauthorized || response.Header.Get(edgeproto.RevokedHeader) != "1" {
		t.Fatalf("revoked Edge handshake: %v, %v", response, err)
	}
}

func TestRemovingHostEdgeHandsBackToDaemonSet(t *testing.T) {
	e := setup(t, t.TempDir())
	k8s := e.enrollAs("node", "k8s", machineA, bootA)
	podConn := e.bringOnline(k8s, "1.0")
	host := e.enrollAs("node", "host", machineA, bootA)
	hostConn := e.bringOnline(host, "1.1")
	d := e.getDevice(host.ID)
	expectBothEdges(t, d)
	gone := watchClose(hostConn)
	if status, body := e.do(http.MethodDelete, deviceAgentPath(d.ID, d.Agents[0].ID), e.adminCookie, nil); status != http.StatusNoContent {
		t.Fatalf("remove host: %d %s", status, body)
	}
	waitClosed(t, gone, "removed host Edge")
	expectRevoked(t, e, host.Credential)
	d = e.getDevice(host.ID)
	expectAllCapabilities(t, d)
	expectCall(t, e, k8s, podConn, edgeproto.MethodActionRun, nil)
	if status, body := e.do(http.MethodDelete, deviceAgentPath(d.ID, d.Agents[0].ID), e.adminCookie, nil); status != http.StatusConflict || !strings.Contains(string(body), "devices.last_agent") {
		t.Errorf("remove last agent: %d %s", status, body)
	}
}

func TestConfirmDeviceMergeAfterBothEdgesReportNewBoot(t *testing.T) {
	e := setup(t, t.TempDir())
	host := e.enrollAs("node", "host", machineA, bootA)
	_ = e.bringOnline(host, "1.0").CloseNow()
	mustExec(t, e.pool, "UPDATE edge_agents SET last_seen_at = now() - interval '1 hour' WHERE device_id = $1", host.ID)
	k8s := e.enrollAs("node", "k8s", "", "")
	hooks := make(chan [2]int64, 4)
	e.mod.OnMerge(func(_ context.Context, _ pgx.Tx, _ string, from, into int64) error {
		hooks <- [2]int64{from, into}
		return nil
	})
	var request int64
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO action_requests
		(action, steps, risk, device_id, reason, source, requested_by, status, expires_at)
		VALUES ('terminal', '[]', 'low', $1, '', 'manual', 'operator', 'pending', now()) RETURNING id`, k8s.ID).Scan(&request); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mustExec(t, e.pool, "DELETE FROM action_requests WHERE id = $1", request) })
	mustExec(t, e.pool, `INSERT INTO terminal_windows (request_id, device_id, username, user_id, starts_at, expires_at)
		VALUES ($1, $2, 'operator', 1, now(), now())`, request, k8s.ID)
	t.Cleanup(func() { mustExec(t, e.pool, "DELETE FROM terminal_windows WHERE request_id = $1", request) })

	podConn := e.bringOnline(k8s, "1.0")
	reportMachine(t, podConn, "k8s", machineA, bootB)
	eventually(t, "both devices flag the temporary boot mismatch", func() bool {
		return e.getDevice(host.ID).MachineConflict && e.getDevice(k8s.ID).MachineConflict
	})
	path := "/api/v1/devices/" + itoa(host.ID) + "/merge/" + itoa(k8s.ID)
	if status, body := e.do(http.MethodPost, path, e.adminCookie, nil); status != http.StatusConflict {
		t.Fatalf("confirmation with different boot IDs: %d %s", status, body)
	}
	hostConn := e.bringOnline(host, "1.1")
	reportMachine(t, hostConn, "host", machineA, bootB)
	send(t, hostConn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: time.Now(), CPUPercent: pct(21)}})
	eventually(t, "restarted host facts and subsequent heartbeat stored", func() bool {
		return e.count("SELECT count(*) FROM edge_agents WHERE runtime = 'host' AND boot_id = $1 AND metrics IS NOT NULL",
			bootB) == 1
	})
	hostDevice := e.getDevice(host.ID)
	if len(e.listDevices()) != 2 || !hostDevice.MachineConflict || !e.getDevice(k8s.ID).MachineConflict ||
		e.count("SELECT count(*) FROM action_requests WHERE id = $1 AND device_id = $2", request, k8s.ID) != 1 {
		t.Fatal("matching boot IDs must wait for confirmation with history intact")
	}
	peers := hostDevice.MachineConflictWith
	if len(peers) != 1 || peers[0].ID != k8s.ID {
		t.Fatalf("merge candidates after matching boot IDs: %+v", peers)
	}
	path = "/api/v1/devices/" + itoa(hostDevice.ID) + "/merge/" + itoa(peers[0].ID)
	if status, body := e.do(http.MethodPost, path, e.viewerCookie, nil); status != http.StatusForbidden {
		t.Fatalf("viewer confirmation: %d %s", status, body)
	}
	if status, body := e.do(http.MethodPost, path, e.adminCookie, nil); status != http.StatusNoContent {
		t.Fatalf("admin confirmation: %d %s", status, body)
	}
	list := e.listDevices()
	if len(list) != 1 || list[0].ID != host.ID || list[0].MachineConflict || len(list[0].MachineConflictWith) != 0 {
		t.Fatalf("devices after admin confirmation: %+v", list)
	}
	expectBothEdges(t, list[0])
	if n := e.count("SELECT count(*) FROM audit_log WHERE action = 'device.merge' AND actor = $1", adminName); n != 1 {
		t.Errorf("admin merge audit entries = %d", n)
	}
	for _, table := range []string{"action_requests", "terminal_windows"} {
		if n := e.count("SELECT count(*) FROM "+table+" WHERE device_id = $1", host.ID); n != 1 {
			t.Errorf("%s references to survivor = %d, want 1", table, n)
		}
	}
	select {
	case got := <-hooks:
		if want := [2]int64{k8s.ID, host.ID}; got != want {
			t.Errorf("merge hook = %v, want %v", got, want)
		}
	default:
		t.Fatal("merge hook was not called")
	}
	expectCall(t, e, host, hostConn, edgeproto.MethodActionRun, nil)
	expectCall(t, e, host, podConn, edgeproto.MethodKubeGet, nil)
	select {
	case got := <-hooks:
		t.Errorf("merge hook called again with %v", got)
	default:
	}
}

func TestSplitAgentStopsMerging(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enrollAs("node", "host", machineA, bootA)
	k8s := e.enrollAs("node", "k8s", machineA, bootA)
	podConn := e.bringOnline(k8s, "1.0")
	agents := e.getDevice(d.ID).Agents
	status, raw := e.do(http.MethodPost, deviceAgentPath(d.ID, agents[1].ID)+"/split", e.adminCookie, nil)
	var out struct {
		DeviceID int64 `json:"device_id"`
	}
	if status != http.StatusCreated || json.Unmarshal(raw, &out) != nil || out.DeviceID == d.ID || out.DeviceID == 0 {
		t.Fatalf("split: %d %s", status, raw)
	}
	expectAllCapabilities(t, e.getDevice(d.ID))
	expectAllCapabilities(t, e.getDevice(out.DeviceID))
	mergePath := "/api/v1/devices/" + itoa(d.ID) + "/merge/" + itoa(out.DeviceID)
	if status, body := e.do(http.MethodPost, mergePath, e.adminCookie, nil); status != http.StatusConflict {
		t.Fatalf("merge after explicit split: %d %s", status, body)
	}
	reportMachine(t, podConn, "k8s", machineA, bootB)
	// The same connection handles this frame after the facts report.
	send(t, podConn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: time.Now(), CPUPercent: pct(21)}})
	eventually(t, "split agent keeps sending to the new device", func() bool {
		device := e.getDevice(out.DeviceID)
		return device.Metrics != nil && device.Metrics.CPUPercent != nil && *device.Metrics.CPUPercent == 21
	})
	if n := len(e.listDevices()); n != 2 || e.count("SELECT count(*) FROM edge_agents WHERE device_id = $1 AND merge_blocked", out.DeviceID) != 1 {
		t.Errorf("split device remerged: %+v", e.listDevices())
	}
}

func TestSampleDoesNotFollowEdgeToAnotherMachineOrBoot(t *testing.T) {
	e := setup(t, t.TempDir())
	host := e.enrollAs("node", "host", machineA, bootA)
	conn := e.bringOnline(host, "1.0")
	sample := func() {
		t.Helper()
		at := *e.getDevice(host.ID).LastSeenAt
		send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{
			At: at, CPUPercent: pct(10), MemoryPercent: pct(20), DiskPercent: pct(30),
		}})
		eventually(t, "current healthy sample", func() bool { return e.getDevice(host.ID).Health == "ok" })
	}
	report := func(machine, boot string, keep bool) {
		t.Helper()
		reportMachine(t, conn, "host", machine, boot)
		send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{})
		// The reply on this tunnel follows both the facts and the empty heartbeat.
		expectCall(t, e, host, conn, edgeproto.MethodPing, nil)
		got := e.getDevice(host.ID)
		if got.Status != "online" {
			t.Fatal("identity change disconnected the device")
		}
		if keep {
			if got.Health != "ok" || got.CurrentMetrics() == nil {
				t.Fatalf("an unchanged or unreadable identity erased the sample: %+v", got)
			}
		} else if got.Health != "unknown" || got.MetricsStatus != "missing" || got.Metrics != nil ||
			e.count("SELECT count(*) FROM edge_agents WHERE device_id = $1 AND metrics IS NOT NULL", host.ID) != 0 {
			t.Fatalf("new machine or boot inherited its predecessor's sample: %+v", got)
		}
	}
	sample()
	report(machineA, bootA, true)
	report("", "", true)
	report(machineA, bootA, true)
	report(machineB, bootB, false)
	sample()
	report(machineB, bootA, false) // Same machine, new boot.
	sample()
	report("", "", true)
	report(machineA, bootA, false) // The ID changed across a gap in identity reporting.
}

func TestDifferentBootCannotSupplyHostSample(t *testing.T) {
	e := setup(t, t.TempDir())
	host := e.enrollAs("node", "host", machineA, bootA)
	pod := e.enrollAs("node", "k8s", machineA, bootA)
	hostConn, podConn := e.bringOnline(host, "1.0"), e.bringOnline(pod, "1.0")
	sendPodSample := func() {
		t.Helper()
		send(t, podConn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{
			At: *e.getDevice(host.ID).LastSeenAt, CPUPercent: pct(95),
		}})
		expectCall(t, e, host, podConn, edgeproto.MethodKubeGet, nil)
	}
	sendPodSample()
	if got := e.getDevice(host.ID); got.Health != "warn" {
		t.Fatalf("same-boot backup sample unavailable: %+v", got)
	}
	reportMachine(t, hostConn, "host", machineA, bootB)
	expectCall(t, e, host, hostConn, edgeproto.MethodPing, nil)
	sendPodSample()
	if got := e.getDevice(host.ID); got.Health != "unknown" || got.Metrics != nil ||
		e.count("SELECT count(*) FROM edge_agents WHERE device_id = $1 AND runtime = 'k8s' AND metrics IS NOT NULL", host.ID) != 1 {
		t.Fatalf("different-boot sample misattributed or discarded: %+v", got)
	}
	reportMachine(t, podConn, "k8s", machineA, bootB)
	sendPodSample()
	if got := e.getDevice(host.ID); got.Health != "warn" {
		t.Fatalf("matching backup did not resume: %+v", got)
	}
}

func TestLatestSampleSurvivesEdgeHandover(t *testing.T) {
	e := setup(t, t.TempDir())
	host := e.enrollAs("node", "host", machineA, bootA)
	pod := e.enrollAs("node", "k8s", machineA, bootA)
	hostConn, podConn := e.bringOnline(host, "1.0"), e.bringOnline(pod, "1.0")
	d := e.getDevice(host.ID)
	at := *d.LastSeenAt
	pulse := func(c *websocket.Conn, when time.Time, cpu float64) {
		t.Helper()
		before := *d.LastSeenAt
		send(t, c, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: when, CPUPercent: pct(cpu)}})
		eventually(t, "edge frame received", func() bool {
			d = e.getDevice(host.ID)
			return d.LastSeenAt.After(before)
		})
	}
	check := func(when time.Time, cpu float64, health string) {
		t.Helper()
		m := d.CurrentMetrics()
		if m == nil || !m.At.Equal(when) || m.CPUPercent == nil || *m.CPUPercent != cpu || d.Health != health {
			t.Fatalf("sample = %+v, health = %s, want %v, CPU %v, %s", m, d.Health, when, cpu, health)
		}
	}
	pulse(hostConn, at.Add(-time.Hour), 12)
	backup := at.Add(-time.Second)
	pulse(podConn, backup, 96)
	check(backup, 96, "warn")
	// A late frame from the primary is newer only within its own stream.
	pulse(hostConn, at.Add(-2*time.Second), 31)
	check(backup, 96, "warn")
	_ = hostConn.CloseNow()
	hostConn = e.bringOnline(host, "2.0")
	d = e.getDevice(host.ID)
	check(backup, 96, "warn")
	pulse(hostConn, at, 25)
	check(at, 25, "unknown")
	// For simultaneous samples, the primary wins regardless of arrival order.
	pulse(podConn, at, 99)
	check(at, 25, "unknown")
}

func TestDeviceOnlineWhileAnyEdgeIsConnected(t *testing.T) {
	e := setup(t, t.TempDir())
	grace := 250 * time.Millisecond
	devices.SetOfflineGraceForTest(e.mod, grace)
	d := e.enrollAs("node", "host", machineA, bootA)
	k8s := e.enrollAs("node", "k8s", machineA, bootA)
	hostConn, podConn := e.bringOnline(d, "1.0"), e.bringOnline(k8s, "1.0")
	count := func(kind string) int {
		return e.count("SELECT count(*) FROM device_events WHERE device_id = $1 AND kind = $2", d.ID, kind)
	}
	_ = hostConn.CloseNow()
	eventually(t, "host disconnected", func() bool { return e.getDevice(d.ID).Agents[0].Status == "offline" })
	time.Sleep(2 * grace)
	if device := e.getDevice(d.ID); device.Status != "online" || count("offline") != 0 || count("online") != 1 {
		t.Fatalf("device with one Edge: status %s, online events %d, offline events %d", device.Status, count("online"), count("offline"))
	}
	// Grace expiry of a recent connection must still wait for its last frame.
	send(t, podConn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: time.Now(), CPUPercent: pct(11)}})
	eventually(t, "pod heartbeat stored", func() bool {
		return e.count("SELECT count(*) FROM edge_agents WHERE device_id = $1 AND runtime = 'k8s' AND metrics IS NOT NULL", d.ID) == 1
	})
	_ = podConn.CloseNow()
	eventually(t, "one device offline event", func() bool { return count("offline") == 1 })
}

func TestSameRuntimeReplacementRequiresApproval(t *testing.T) {
	e := setup(t, t.TempDir())
	old := e.enrollAs("node", "host", machineA, bootA)
	oldConn := e.bringOnline(old, "1.0")
	for _, approve := range []bool{false, true} {
		replacement := e.enrollAs("node", "host", machineA, bootA)
		if replacement.ID != old.ID {
			t.Fatal("replacement was not shown on its device")
		}
		conn := e.bringOnline(replacement, "2.0")
		d := e.getDevice(old.ID)
		if len(d.Agents) != 2 || d.Agents[0].PendingReplacement || !d.Agents[1].PendingReplacement || d.EdgeVersion != "1.0" {
			t.Fatalf("pending replacement displaced the active agent: %+v", d)
		}
		expectCapabilities(t, d.Agents[1])
		// Even a newer sample is private to the replacement until an administrator accepts it.
		send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{
			At: *d.Agents[1].LastSeenAt, CPUPercent: pct(99),
		}})
		eventually(t, "pending sample stored", func() bool {
			return e.count("SELECT count(*) FROM edge_agents WHERE id = $1 AND metrics IS NOT NULL", d.Agents[1].ID) == 1
		})
		send(t, oldConn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{
			At: d.Agents[1].LastSeenAt.Add(-time.Second), CPUPercent: pct(25),
		}})
		eventually(t, "active edge still owns visible sample", func() bool {
			m := e.getDevice(old.ID).CurrentMetrics()
			return m != nil && m.At.Equal(d.Agents[1].LastSeenAt.Add(-time.Second)) && m.CPUPercent != nil && *m.CPUPercent == 25
		})
		expectCall(t, e, old, oldConn, edgeproto.MethodActionRun, nil)
		path := deviceAgentPath(d.ID, d.Agents[1].ID)
		if !approve {
			if status, body := e.do(http.MethodDelete, path, e.adminCookie, nil); status != http.StatusNoContent {
				t.Fatalf("reject replacement: %d %s", status, body)
			}
			expectRevoked(t, e, replacement.Credential)
			continue
		}
		if status, body := e.do(http.MethodPost, path+"/approve", e.viewerCookie, nil); status != http.StatusForbidden {
			t.Fatalf("viewer approval: %d %s", status, body)
		}
		gone := watchClose(oldConn)
		if status, body := e.do(http.MethodPost, path+"/approve", e.adminCookie, nil); status != http.StatusNoContent {
			t.Fatalf("approve replacement: %d %s", status, body)
		}
		waitClosed(t, gone, "replaced Edge")
		expectRevoked(t, e, old.Credential)
		expectAllCapabilities(t, e.getDevice(old.ID))
		if got := e.getDevice(old.ID); got.Health != "warn" || got.Metrics == nil || !got.Metrics.At.Equal(*d.Agents[1].LastSeenAt) {
			t.Fatalf("replacement sample missing after approval: %+v", got)
		}
		expectCall(t, e, old, conn, edgeproto.MethodActionRun, nil)
	}
	for _, action := range []string{"device.agent.reject", "device.agent.approve"} {
		if n := e.count("SELECT count(*) FROM audit_log WHERE actor = $1 AND action = $2", adminName, action); n != 1 {
			t.Errorf("%s audit rows = %d, want 1", action, n)
		}
	}
}
