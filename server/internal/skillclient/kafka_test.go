package skillclient

import (
	"strings"
	"testing"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestKafkaConfigRedaction(t *testing.T) {
	value := "test-value"
	for _, tc := range []struct {
		config kadm.Config
		want   string
	}{
		{kadm.Config{Key: "unrecognized", Sensitive: true}, "***"},
		{kadm.Config{Key: "SSL.KEYSTORE.PASSWORD", Value: &value}, "***"},
		{kadm.Config{Key: "client.secret", Value: &value}, "***"},
		{kadm.Config{Key: "listener.name.sasl.jaas.config", Value: &value}, "***"},
		{kadm.Config{Key: "ssl.key.location", Value: &value}, "***"},
		{kadm.Config{Key: "cleanup.policy", Value: &value}, value},
	} {
		if got, ok := kafkaConfigValue(tc.config); !ok || got != tc.want {
			t.Errorf("%s: got %q (%v), want %q", tc.config.Key, got, ok, tc.want)
		}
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

