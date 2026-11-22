package skillclient

import (
	"errors"
	"strconv"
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
	if err := writeKafkaPartition(&out, "topic", p, kmsg.DescribeTopicPartitionsResponseTopicPartition{}); err != nil ||
		out.String() != "\tTopic: topic\tPartition: 2\tLeader: 1\tReplicas: 1,3\tIsr: 1\tOffline: 3\n" {
		t.Errorf("partition: %q %v", out.String(), err)
	}
	out.Reset()
	directory := kadm.DescribedLogDir{Broker: 1, Dir: "/logs", Topics: kadm.DescribedLogDirTopics{
		"z": {0: {Size: 1024}},
		"a": {1: {Size: 2048}},
	}}
	if err := writeKafkaLogDir(&out, directory, kafkaVolume{"-", "-"}); err != nil ||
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
		out.String() != "ClusterId: cluster\nLeaderId: 1\nLeaderEpoch: 3\nHighWatermark: 8\nMaxFollowerLag: 2\nMaxFollowerLagTimeMs: 100\nCurrentVoters: [1,2]\nCurrentObservers: []\nLastCaughtUpTimestamps: [1=200, 2=100]\n" {
		t.Errorf("quorum: %q %v", out.String(), err)
	}
}

func TestKafkaWildcardGroupsStopsAt50(t *testing.T) {
	groups := make([]string, 53)
	for i := range groups {
		groups[i] = "group-" + strconv.Itoa(i)
	}
	var out markedOutput
	counted := &kafkaOutput{Writer: &out, limit: 200}
	calls := 0
	err := writeKafkaGroups(counted, groups, func(group string) error {
		calls++
		return kafkaLine(counted, "%s", group)
	})
	if err != nil || calls != 50 || !out.truncated || !strings.Contains(out.String(), "还有 3 个组未列出，指定 group 查看") ||
		strings.Contains(out.String(), "group-50") {
		t.Fatalf("groups: %d calls, truncated=%v, err=%v, output=%q", calls, out.truncated, err, out.String())
	}
}

func TestKafkaTableRowLimit(t *testing.T) {
	var out markedOutput
	counted := &kafkaOutput{Writer: &out, limit: 2}
	err := kafkaTable(counted, []string{"PARTITION"}, [][]string{{"0"}, {"1"}, {"2"}})
	if !errors.Is(err, ErrOutputFull) || !out.truncated ||
		out.String() != "PARTITION\n0\n1\n…（已截断，只显示前 2 行）\n" {
		t.Fatalf("truncated=%v, err=%v, output=%q", out.truncated, err, out.String())
	}
}

func TestKafkaConsumerGroupDescribeFormatting(t *testing.T) {
	group := kmsg.ConsumerGroupDescribeResponseGroup{
		Group: "workers", State: "Reconciling", Epoch: 4, AssignmentEpoch: 3, AssignorName: "uniform",
		Members: []kmsg.ConsumerGroupDescribeResponseGroupMember{{
			MemberID: "member-1", MemberEpoch: 3, ClientHost: "/127.0.0.1", ClientID: "client-1",
			Assignment:       kmsg.Assignment{TopicPartitions: []kmsg.AssignmentTopicPartition{{Topic: "jobs", Partitions: []int32{3, 1}}}},
			TargetAssignment: kmsg.Assignment{TopicPartitions: []kmsg.AssignmentTopicPartition{{Topic: "jobs", Partitions: []int32{2}}}},
		}},
	}
	var out strings.Builder
	if err := writeKafkaConsumerGroup(&out, group, true, true); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"GROUP workers type=consumer state=Reconciling epoch=4 assignment_epoch=3 assignor=uniform members=1",
		"MEMBER-EPOCH", "TARGET-ASSIGNMENT", "member-1", "jobs(1,3)", "jobs(2)"} {
		if !strings.Contains(out.String(), part) {
			t.Errorf("missing %q in %s", part, out.String())
		}
	}
}
