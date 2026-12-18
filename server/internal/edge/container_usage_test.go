package edge

import (
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func TestContainerUsage(t *testing.T) {
	id := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)
	dir := "system.slice/docker-" + id + ".scope"
	proc := newFakeProc(hostNS)
	proc.add(fakeProcess{pid: 23, ns: hostNS, cgroup: "0::/" + dir + "/worker\n"})
	proc.add(fakeProcess{pid: 24, ns: hostNS, cgroup: "0::/docker/" + other + "\n"})
	groups := newFakeProc(hostNS)
	groups.files[dir+"/cpu.stat"] = "usage_usec 2000000\nuser_usec 1000000\n"
	groups.files[dir+"/memory.current"] = "4096\n"
	groups.files["docker/"+other+"/memory.current"] = "9999"
	c := &collector{proc: proc, scan: scanProcesses(t.Context(), proc), obs: &edgeproto.HostObservation{}}
	var sampler containerSampler
	t0 := time.Unix(10000, 0)
	start := t0.Add(-time.Hour)
	observe := func(d time.Duration, spare int) edgeproto.Container {
		c.obs.Containers = []edgeproto.Container{{ID: id, State: "running", StartedAt: &start}, {ID: other, State: "exited"}}
		sampler.sample(t.Context(), c, groups, spare, t0.Add(d))
		if c.obs.Containers[1].SampledAt != nil || groups.reads["docker/"+other+"/memory.current"] != 0 {
			t.Fatal("sampled a stopped container")
		}
		return c.obs.Containers[0]
	}
	if first := observe(0, 512); first.CPUCores != nil || first.MemoryBytes == nil || *first.MemoryBytes != 4096 || first.SampledAt == nil || !first.SampledAt.Equal(t0) {
		t.Fatalf("initial sample: %+v", first)
	}
	groups.files[dir+"/cpu.stat"] = "usage_usec 92000000\n"
	groups.deny[dir+"/memory.current"] = true
	if second := observe(time.Minute, 512); second.CPUCores == nil || *second.CPUCores != 1.5 || second.MemoryBytes != nil {
		t.Fatalf("unexpected average or invented memory: %+v", second)
	}
	if idle := observe(2*time.Minute, 512); idle.CPUCores == nil || *idle.CPUCores != 0 {
		t.Fatal("a measured zero must be reported")
	}
	start = t0.Add(2 * time.Minute)
	if restarted := observe(3*time.Minute, 512); restarted.SampledAt != nil || restarted.CPUCores != nil {
		t.Fatal("joined samples across a restart")
	}
	groups.files[dir+"/cpu.stat"] = "usage_usec 2\n"
	if reset := observe(4*time.Minute, 512); reset.CPUCores != nil {
		t.Fatal("used a reset counter")
	}
	reads := groups.reads[dir+"/cpu.stat"]
	if capped := observe(5*time.Minute, containerSampleBudget-1); capped.SampledAt != nil || groups.reads[dir+"/cpu.stat"] != reads {
		t.Fatal("sampled without room in the frame")
	}
	proc.files["23/cgroup"] = "0::/docker/" + other + "\n"
	if reused := observe(6*time.Minute, 512); reused.SampledAt != nil || groups.reads["docker/"+other+"/memory.current"] != 0 {
		t.Fatal("sampled a reused PID")
	}
}

func TestCgroupUsageV1(t *testing.T) {
	id := strings.Repeat("f", 64)
	dir := "kubepods.slice/cri-containerd-" + id + ".scope"
	groups := newFakeProc(hostNS)
	groups.files["cpu,cpuacct/"+dir+"/cpuacct.usage"] = "123000000\n"
	groups.files["memory/"+dir+"/memory.usage_in_bytes"] = "8388608\n"
	cpu, memory := cgroupUsage(groups, "4:cpu,cpuacct:/"+dir+"\n3:memory:/"+dir+"\n", id)
	if cpu == nil || *cpu != 123000000 || memory == nil || *memory != 8388608 {
		t.Fatalf("v1: cpu=%v memory=%v", cpu, memory)
	}
	for _, bad := range []string{"/../" + dir, "/" + dir + "-suffix", "/kubepods.slice", "/"} {
		if _, mem := cgroupUsage(groups, "3:memory:"+bad, id); mem != nil {
			t.Fatalf("read unrelated cgroup %s", bad)
		}
	}
}
