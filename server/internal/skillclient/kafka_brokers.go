package skillclient

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"picus/internal/skilltool"
)

func kafkaAPIVersions(ctx context.Context, admin *kadm.Client, brokers kadm.BrokerDetails, out io.Writer) error {
	versions, err := admin.ApiVersions(ctx)
	if err != nil {
		return err
	}
	for _, v := range versions.Sorted() {
		if v.Err != nil {
			return v.Err
		}
		address, rack := "-", "null"
		for _, broker := range brokers {
			if broker.NodeID == v.NodeID {
				address = kafkaAddress(broker)
				if broker.Rack != nil {
					rack = *broker.Rack
				}
				break
			}
		}
		var apis []string
		v.EachKeySorted(func(key, low, high int16) {
			name := kmsg.NameForKey(key)
			if name == "" {
				name = strconv.Itoa(int(key))
			}
			apis = append(apis, fmt.Sprintf("%s(%d-%d)", name, low, high))
		})
		if err := kafkaLine(out, "%s (id: %d rack: %s) -> %d APIs: %s", address, v.NodeID, rack, len(apis), strings.Join(apis, ", ")); err != nil {
			return err
		}
	}
	return nil
}

func kafkaQuorumUnsupported(err error) bool {
	// franz-go keeps the unknown-request-key error private.
	return errors.Is(err, kerr.UnsupportedVersion) || errors.Is(err, kerr.UnknownTopicOrPartition) ||
		strings.Contains(err.Error(), "request key is unknown")
}

func kafkaQuorum(ctx context.Context, client *kgo.Client, metadata kadm.Metadata) (kmsg.DescribeQuorumResponseTopicPartition, []kmsg.DescribeQuorumResponseNode, error) {
	request := kmsg.NewPtrDescribeQuorumRequest()
	request.Topics = []kmsg.DescribeQuorumRequestTopic{{
		Topic: "__cluster_metadata", Partitions: []kmsg.DescribeQuorumRequestTopicPartition{{Partition: 0}},
	}}
	requester := client.Request
	if !slices.Contains(metadata.Brokers.NodeIDs(), metadata.Controller) {
		// A registered broker can forward the request to a dedicated KRaft controller.
		requester = client.Broker(int(metadata.Brokers[0].NodeID)).Request
	}
	var empty kmsg.DescribeQuorumResponseTopicPartition
	raw, err := requester(ctx, request)
	if err != nil {
		return empty, nil, err
	}
	response, ok := raw.(*kmsg.DescribeQuorumResponse)
	if !ok {
		return empty, nil, Errorf(KindProtocol, "unexpected DescribeQuorum response")
	}
	if err := kerr.ErrorForCode(response.ErrorCode); err != nil {
		return empty, nil, err
	}
	for _, topic := range response.Topics {
		if topic.Topic == "__cluster_metadata" {
			for _, partition := range topic.Partitions {
				if partition.Partition == 0 {
					return partition, response.Nodes, kerr.ErrorForCode(partition.ErrorCode)
				}
			}
		}
	}
	return empty, nil, Errorf(KindProtocol, "DescribeQuorum response has no metadata partition")
}

func writeKafkaQuorum(out io.Writer, cluster string, p kmsg.DescribeQuorumResponseTopicPartition, replication bool) error {
	var voters, observers []int32
	var directoryIDs, caughtUpTimestamps []string
	var rows [][]string
	var leaderEnd, leaderTime int64 = -1, -1
	for _, voter := range p.CurrentVoters {
		if voter.ReplicaID == p.LeaderID {
			leaderEnd, leaderTime = voter.LogEndOffset, voter.LastCaughtUpTimestamp
			break
		}
	}
	var maxLag, maxTime int64 = -1, -1
	for i, replicas := range [][]kmsg.DescribeQuorumResponseTopicPartitionReplicaState{p.CurrentVoters, p.Observers} {
		for _, replica := range replicas {
			status := "Follower"
			if i == 1 {
				observers = append(observers, replica.ReplicaID)
				status = "Observer"
			} else {
				voters = append(voters, replica.ReplicaID)
				if replica.ReplicaID == p.LeaderID {
					status = "Leader"
				}
			}
			lag := int64(-1)
			if leaderEnd >= 0 && replica.LogEndOffset >= 0 {
				lag = max(0, leaderEnd-replica.LogEndOffset)
				if status == "Follower" {
					maxLag = max(maxLag, lag)
				}
			}
			if status == "Follower" && leaderTime >= 0 && replica.LastCaughtUpTimestamp >= 0 {
				maxTime = max(maxTime, leaderTime-replica.LastCaughtUpTimestamp)
			}
			if !replication && replica.LastCaughtUpTimestamp >= 0 {
				caughtUpTimestamps = append(caughtUpTimestamps, fmt.Sprintf("%d=%d", replica.ReplicaID, replica.LastCaughtUpTimestamp))
			}
			directoryID := "-"
			if replica.ReplicaDirectoryID != ([16]byte{}) {
				directoryID = base64.RawURLEncoding.EncodeToString(replica.ReplicaDirectoryID[:])
				directoryIDs = append(directoryIDs, fmt.Sprintf("%d=%s", replica.ReplicaID, directoryID))
			}
			if replication {
				rows = append(rows, []string{strconv.Itoa(int(replica.ReplicaID)), kafkaOffset(replica.LogEndOffset), kafkaOffset(lag),
					kafkaOffset(replica.LastFetchTimestamp), kafkaOffset(replica.LastCaughtUpTimestamp), status, directoryID})
			}
		}
	}
	if replication {
		columns := []string{"NodeId", "LogEndOffset", "Lag", "LastFetchTimestamp", "LastCaughtUpTimestamp", "Status"}
		if len(directoryIDs) != 0 {
			columns = append(columns, "DirectoryId")
		} else {
			for i := range rows {
				rows[i] = rows[i][:len(columns)]
			}
		}
		return kafkaTable(out, columns, rows)
	}
	slices.Sort(voters)
	slices.Sort(observers)
	line := fmt.Sprintf("ClusterId: %s\nLeaderId: %d\nLeaderEpoch: %d\nHighWatermark: %d\nMaxFollowerLag: %d\nMaxFollowerLagTimeMs: %d\nCurrentVoters: [%s]\nCurrentObservers: [%s]",
		cluster, p.LeaderID, p.LeaderEpoch, p.HighWatermark, maxLag, maxTime, joinInts(voters), joinInts(observers))
	if len(caughtUpTimestamps) != 0 {
		line += "\nLastCaughtUpTimestamps: [" + strings.Join(caughtUpTimestamps, ", ") + "]"
	}
	if len(directoryIDs) != 0 {
		line += "\nDirectoryIds: [" + strings.Join(directoryIDs, ", ") + "]"
	}
	return kafkaLine(out, "%s", line)
}

func writeKafkaBrokers(out io.Writer, metadata kadm.Metadata, mode string) error {
	columns := []string{"BROKER", "ADDRESS", "RACK"}
	switch mode {
	case "kraft":
		if err := kafkaLine(kafkaDecoration(out), "KRaft 模式下当前 controller 以 quorum_status 的 LeaderId 为准"); err != nil {
			return err
		}
	case "zookeeper":
		if err := kafkaLine(kafkaDecoration(out), "Controller: %d", metadata.Controller); err != nil {
			return err
		}
		columns = append(columns, "CONTROLLER")
	}
	brokers := slices.Clone(metadata.Brokers)
	slices.SortFunc(brokers, func(a, b kadm.BrokerDetail) int { return cmp.Compare(a.NodeID, b.NodeID) })
	var rows [][]string
	for _, broker := range brokers {
		rack := "-"
		if broker.Rack != nil {
			rack = *broker.Rack
		}
		row := []string{strconv.Itoa(int(broker.NodeID)), kafkaAddress(broker), rack}
		if mode == "zookeeper" {
			row = append(row, strconv.FormatBool(broker.NodeID == metadata.Controller))
		}
		rows = append(rows, row)
	}
	return kafkaTable(out, columns, rows)
}

func kafkaConfigValue(config kadm.Config) (string, bool) {
	if config.Sensitive || sensitiveConfigName(config.Key) {
		return "***", true
	}
	if config.Value == nil {
		return "", false
	}
	return MaskConnectionStrings(*config.Value), true
}

func kafkaConfigs(ctx context.Context, admin *kadm.Client, request *skilltool.KafkaRequest, out io.Writer) error {
	var configs kadm.ResourceConfigs
	var err error
	if request.Type == "topic_configs" {
		configs, err = admin.DescribeTopicConfigs(ctx, request.Params["topic"])
	} else {
		broker, parseErr := strconv.ParseInt(request.Params["broker"], 10, 32)
		if parseErr != nil {
			return Errorf(KindConfig, "Kafka broker_configs requires a broker ID")
		}
		configs, err = admin.DescribeBrokerConfigs(ctx, int32(broker))
	}
	if err != nil {
		return err
	}
	var rows [][]string
	for _, resource := range configs {
		if resource.Err != nil {
			if resource.ErrMessage != "" {
				return fmt.Errorf("%w: %s", resource.Err, resource.ErrMessage)
			}
			return resource.Err
		}
		for _, config := range resource.Configs {
			if value, ok := kafkaConfigValue(config); ok {
				rows = append(rows, []string{resource.Name, config.Key, value, config.Source.String()})
			}
		}
	}
	slices.SortFunc(rows, slices.Compare[[]string, string])
	return kafkaTable(out, []string{"RESOURCE", "CONFIG", "VALUE", "SOURCE"}, rows)
}

func kafkaEndOffsets(ctx context.Context, admin *kadm.Client, topic string, out io.Writer) error {
	offsets, err := admin.ListEndOffsets(ctx, topic)
	if err != nil {
		return err
	}
	if err := offsets.Error(); err != nil {
		return err
	}
	var partitions []int32
	for partition := range offsets[topic] {
		partitions = append(partitions, partition)
	}
	slices.Sort(partitions)
	var rows [][]string
	for _, partition := range partitions {
		offset := offsets[topic][partition]
		rows = append(rows, []string{topic, strconv.Itoa(int(partition)), kafkaOffset(offset.Offset)})
	}
	return kafkaTable(out, []string{"TOPIC", "PARTITION", "LOG-END-OFFSET"}, rows)
}

func writeKafkaQuorumEndpoints(out io.Writer, nodes []kmsg.DescribeQuorumResponseNode) error {
	for _, node := range nodes {
		for _, listener := range node.Listeners {
			address := net.JoinHostPort(listener.Host, strconv.Itoa(int(listener.Port)))
			if err := kafkaLine(out, "NodeId: %d Listener: %s Address: %s", node.NodeID, listener.Name, address); err != nil {
				return err
			}
		}
	}
	return nil
}

func kafkaBrokerRegistrations(ctx context.Context, client *kgo.Client, out io.Writer) error {
	request := kmsg.NewPtrDescribeClusterRequest()
	request.IncludeFencedBrokers = true
	response, err := request.RequestWith(ctx, client)
	if err != nil {
		return err
	}
	if err := kerr.ErrorForCode(response.ErrorCode); err != nil {
		return err
	}
	cols := []string{"BROKER", "ADDRESS", "RACK", "FENCED"}
	slices.SortFunc(response.Brokers, func(a, b kmsg.DescribeClusterResponseBroker) int {
		return cmp.Compare(a.NodeID, b.NodeID)
	})
	var rows [][]string
	for _, broker := range response.Brokers {
		rack, fenced := "-", "-"
		if broker.Rack != nil {
			rack = *broker.Rack
		}
		if response.Version >= 2 {
			fenced = strconv.FormatBool(broker.IsFenced)
		}
		rows = append(rows, []string{strconv.Itoa(int(broker.NodeID)), net.JoinHostPort(broker.Host, strconv.Itoa(int(broker.Port))), rack, fenced})
	}
	return kafkaTable(out, cols, rows)
}

func kafkaFinalizedFeatures(ctx context.Context, admin *kadm.Client, out io.Writer) error {
	versions, err := admin.ApiVersions(ctx)
	if err != nil {
		return err
	}
	for _, broker := range versions.Sorted() {
		if broker.Err != nil {
			return broker.Err
		}
		if raw := broker.Raw(); raw != nil && raw.FinalizedFeaturesEpoch >= 0 {
			for _, feature := range raw.FinalizedFeatures {
				switch feature.Name {
				case "metadata.version", "kraft.version", "group.version", "eligible.leader.replicas.version":
					if err := kafkaLine(out, "broker=%d epoch=%d feature=%s min=%d max=%d", broker.NodeID,
						raw.FinalizedFeaturesEpoch, feature.Name, feature.MinVersionLevel, feature.MaxVersionLevel); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}
