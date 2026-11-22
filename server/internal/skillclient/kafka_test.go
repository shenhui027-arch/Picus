package skillclient

import (
	"strings"
	"testing"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestKafkaArgs(t *testing.T) {
	got := parseKafkaArgs([]string{"--bootstrap-server", "localhost:9092", "--describe", "--group=g", "--timeout", "123", "--members"})
	if !got.flags["--describe"] || !got.flags["--members"] || got.options["--group"] != "g" ||
		got.options["--timeout"] != "123" || got.options["--bootstrap-server"] != "" {
		t.Errorf("unexpected flags or options: %+v", got)
	}
}

func TestKafkaFormatting(t *testing.T) {
	var out strings.Builder
	p := kadm.PartitionDetail{Partition: 2, Leader: 1, Replicas: []int32{1, 3}, ISR: []int32{1}, OfflineReplicas: []int32{3}}
	if err := writeKafkaPartition(&out, "topic", p); err != nil ||
		out.String() != "\tTopic: topic\tPartition: 2\tLeader: 1\tReplicas: 1,3\tIsr: 1\tOffline: 3\n" {
		t.Errorf("partition: %q %v", out.String(), err)
	}
	out.Reset()
	directory := kadm.DescribedLogDir{Broker: 1, Dir: "/logs", Topics: kadm.DescribedLogDirTopics{
		"z": {0: {Size: 1024}},
		"a": {1: {Size: 2048}},
	}}
	if err := writeKafkaLogDir(&out, directory); err != nil ||
		out.String() != "broker=1 dir=/logs error=- size=3KiB partitions=2\n  top: a=2KiB z=1KiB\n" {
		t.Errorf("directory: %q %v", out.String(), err)
	}
	out.Reset()
	quorum := kmsg.DescribeQuorumResponseTopicPartition{LeaderID: 1, LeaderEpoch: 3, HighWatermark: 8,
		CurrentVoters: []kmsg.DescribeQuorumResponseTopicPartitionReplicaState{
			{ReplicaID: 1, LogEndOffset: 10, LastCaughtUpTimestamp: 200},
			{ReplicaID: 2, LogEndOffset: 8, LastCaughtUpTimestamp: 100},
		},
	}
	if err := writeKafkaQuorum(&out, "cluster", quorum, false); err != nil ||
		out.String() != "ClusterId: cluster\nLeaderId: 1\nLeaderEpoch: 3\nHighWatermark: 8\nMaxFollowerLag: 2\nMaxFollowerLagTimeMs: 100\nCurrentVoters: [1,2]\nCurrentObservers: []\n" {
		t.Errorf("quorum: %q %v", out.String(), err)
	}
}

