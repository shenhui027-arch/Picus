package skillclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"picus/internal/skilltool"
)

func kafkaTopics(ctx context.Context, client *kgo.Client, admin *kadm.Client, request *skilltool.KafkaRequest, out io.Writer, limit int) error {
	// The topic argument is an exact name, not a pattern. Do not request topic auto-creation.
	var wanted []string
	if topic := request.Params["topic"]; topic != "" {
		wanted = []string{topic}
	}
	metadata, err := admin.Metadata(ctx, wanted...)
	if err != nil {
		return err
	}
	var topics []kadm.TopicDetail
	var names []string
	for _, topic := range metadata.Topics.Sorted() {
		if request.Params["internal"] == "false" && topic.IsInternal {
			continue
		}
		if topic.Err != nil {
			if request.Type == "list_topics" && errors.Is(topic.Err, kerr.UnknownTopicOrPartition) {
				continue
			}
			return topic.Err
		}
		if request.Type == "list_topics" {
			if err := kafkaLine(out, "%s", topic.Topic); err != nil {
				return err
			}
		} else {
			topics, names = append(topics, topic), append(names, topic.Topic)
		}
	}
	if len(topics) == 0 {
		return nil
	}
	under, unavailable := request.Type == "under_replicated", request.Type == "unavailable_partitions"
	underMin, atMin := request.Type == "under_min_isr", request.Type == "at_min_isr"
	filtered := under || unavailable || underMin || atMin
	var configs kadm.ResourceConfigs
	if !filtered || underMin || atMin {
		configs, err = admin.DescribeTopicConfigs(ctx, names...)
		if err != nil {
			return err
		}
	}
	var elr map[kafkaTopicPartition]kmsg.DescribeTopicPartitionsResponseTopicPartition
	if request.Type == "describe_topic" {
		elr = kafkaELR(ctx, client, topics, limit)
	}
	brokers := metadata.Brokers.NodeIDs()
	for _, topic := range topics {
		minISR := 0
		var overrides []string
		if !filtered || underMin || atMin {
			config, err := configs.On(topic.Topic, nil)
			if err != nil {
				return err
			}
			if config.Err != nil {
				return config.Err
			}
			for _, setting := range config.Configs {
				value, present := kafkaConfigValue(setting)
				if !present {
					continue
				}
				if setting.Key == "min.insync.replicas" {
					minISR, _ = strconv.Atoi(setting.MaybeValue())
				}
				if setting.Source != kmsg.ConfigSourceDefaultConfig {
					overrides = append(overrides, setting.Key+"="+value)
				}
			}
		}
		if (underMin || atMin) && minISR < 1 {
			return Errorf(KindProtocol, "min.insync.replicas is missing for topic %s", topic.Topic)
		}
		if !filtered {
			slices.Sort(overrides)
			if err := kafkaLine(out, "Topic: %s\tTopicId: %s\tPartitionCount: %d\tReplicationFactor: %d\tConfigs: %s",
				topic.Topic, strings.NewReplacer("+", "-", "/", "_", "=", "").Replace(topic.ID.String()),
				len(topic.Partitions), topic.Partitions.NumReplicas(), strings.Join(overrides, ",")); err != nil {
				return err
			}
		}
		for _, p := range topic.Partitions.Sorted() {
			if p.Err != nil && !errors.Is(p.Err, kerr.LeaderNotAvailable) && !errors.Is(p.Err, kerr.ReplicaNotAvailable) {
				return p.Err
			}
			if filtered && !(under && len(p.ISR) < len(p.Replicas) ||
				unavailable && (p.Leader < 0 || !slices.Contains(brokers, p.Leader)) ||
				underMin && len(p.ISR) < minISR || atMin && len(p.ISR) == minISR) {
				continue
			}
			if err := writeKafkaPartition(out, topic.Topic, p, elr[kafkaTopicPartition{topic.Topic, p.Partition}]); err != nil {
				return err
			}
		}
	}
	return nil
}

type kafkaTopicPartition struct {
	topic     string
	partition int32
}

// kafkaELR enriches only the partitions that can fit the bounded describe_topic output.
// Older brokers and failures of this supplemental query leave the optional fields absent.
func kafkaELR(ctx context.Context, client *kgo.Client, topics []kadm.TopicDetail, limit int) map[kafkaTopicPartition]kmsg.DescribeTopicPartitionsResponseTopicPartition {
	request := kmsg.NewPtrDescribeTopicPartitionsRequest()
	ids := make(map[string]kadm.TopicID)
	remaining := limit
	for _, topic := range topics {
		if remaining <= 1 {
			break
		}
		ids[topic.Topic] = topic.ID
		request.Topics = append(request.Topics, kmsg.DescribeTopicPartitionsRequestTopic{Topic: topic.Topic})
		remaining -= len(topic.Partitions) + 1
	}
	if len(request.Topics) == 0 {
		return nil
	}
	result := make(map[kafkaTopicPartition]kmsg.DescribeTopicPartitionsResponseTopicPartition)
	left := limit - 1
	for left > 0 {
		request.ResponsePartitionLimit = int32(left)
		response, err := request.RequestWith(ctx, client)
		if err != nil {
			break
		}
		for _, topic := range response.Topics {
			if topic.Topic == nil || topic.ErrorCode != 0 {
				continue
			}
			if id, ok := ids[*topic.Topic]; !ok || id != topic.TopicID {
				continue
			}
			for _, p := range topic.Partitions {
				if p.ErrorCode == 0 {
					result[kafkaTopicPartition{*topic.Topic, p.Partition}] = p
				}
			}
		}
		next := response.NextCursor
		if next == nil || request.Cursor != nil && (next.Topic < request.Cursor.Topic ||
			next.Topic == request.Cursor.Topic && next.Partition <= request.Cursor.Partition) {
			break
		}
		// A response with no partitions still consumes one unit of the query budget.
		count := 0
		for _, topic := range response.Topics {
			count += len(topic.Partitions)
		}
		left -= max(count, 1)
		request.Cursor = &kmsg.DescribeTopicPartitionsRequestCursor{Topic: next.Topic, Partition: next.Partition}
	}
	return result
}

func joinInts(values []int32) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = strconv.FormatInt(int64(v), 10)
	}
	return strings.Join(parts, ",")
}

func writeKafkaPartition(out io.Writer, topic string, p kadm.PartitionDetail, elr kmsg.DescribeTopicPartitionsResponseTopicPartition) error {
	line := fmt.Sprintf("\tTopic: %s\tPartition: %d\tLeader: %d\tReplicas: %s\tIsr: %s",
		topic, p.Partition, p.Leader, joinInts(p.Replicas), joinInts(p.ISR))
	if len(p.OfflineReplicas) > 0 {
		line += "\tOffline: " + joinInts(p.OfflineReplicas)
	}
	if elr.EligibleLeaderReplicas != nil {
		line += "\tELR: [" + joinInts(elr.EligibleLeaderReplicas) + "]"
	}
	if elr.LastKnownELR != nil {
		line += "\tLastKnownELR: [" + joinInts(elr.LastKnownELR) + "]"
	}
	return kafkaLine(out, "%s", line)
}
