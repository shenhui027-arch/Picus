package skillclient

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

func kafkaLogDirs(ctx context.Context, client *kgo.Client, admin *kadm.Client, brokers, names string, out io.Writer) error {
	var filter kadm.TopicsSet
	if names != "" {
		topics := strings.Split(names, ",")
		metadata, err := admin.Metadata(ctx, topics...)
		if err != nil {
			return err
		}
		for _, topic := range metadata.Topics.Sorted() {
			if topic.Err != nil {
				return topic.Err
			}
			filter.Add(topic.Topic, topic.Partitions.Numbers()...)
		}
		if len(filter) == 0 {
			return nil
		}
	}
	request := kmsg.NewPtrDescribeLogDirsRequest()
	for topic, partitions := range filter {
		request.Topics = append(request.Topics, kmsg.DescribeLogDirsRequestTopic{
			Topic: topic, Partitions: slices.Sorted(maps.Keys(partitions)),
		})
	}
	var shards []kgo.ResponseShard
	if brokers == "" {
		shards = client.RequestSharded(ctx, request)
	} else {
		for value := range strings.SplitSeq(brokers, ",") {
			id, err := strconv.ParseInt(value, 10, 32)
			if err != nil || id < 0 {
				return Errorf(KindConfig, "Kafka log_dirs requires broker IDs")
			}
			raw, err := client.Broker(int(id)).RetriableRequest(ctx, request)
			if err != nil {
				return err
			}
			shards = append(shards, kgo.ResponseShard{Meta: kgo.BrokerMetadata{NodeID: int32(id)}, Resp: raw})
		}
	}
	dirs := make(kadm.DescribedAllLogDirs)
	volumes := make(map[int32]map[string]kafkaVolume)
	for _, shard := range shards {
		if shard.Err != nil {
			return shard.Err
		}
		response := shard.Resp.(*kmsg.DescribeLogDirsResponse)
		if err := kerr.ErrorForCode(response.ErrorCode); err != nil {
			return err
		}
		broker := shard.Meta.NodeID
		dirs[broker] = make(kadm.DescribedLogDirs)
		volumes[broker] = make(map[string]kafkaVolume)
		for _, dir := range response.Dirs {
			item := kadm.DescribedLogDir{Broker: broker, Dir: dir.Dir, Err: kerr.ErrorForCode(dir.ErrorCode),
				Topics: make(kadm.DescribedLogDirTopics)}
			for _, topic := range dir.Topics {
				partitions := make(map[int32]kadm.DescribedLogDirPartition)
				for _, partition := range topic.Partitions {
					partitions[partition.Partition] = kadm.DescribedLogDirPartition{
						Broker: broker, Dir: dir.Dir, Topic: topic.Topic, Partition: partition.Partition,
						Size: partition.Size, OffsetLag: partition.OffsetLag, IsFuture: partition.IsFuture,
					}
				}
				item.Topics[topic.Topic] = partitions
			}
			dirs[broker][dir.Dir] = item
			if response.Version >= 4 && item.Err == nil {
				volumes[broker][dir.Dir] = kafkaVolume{kafkaOffset(dir.TotalBytes), kafkaOffset(dir.UsableBytes)}
			}
		}
	}
	var rows [][]string
	showVolume := false
	for _, dir := range dirs.Sorted() {
		volume, ok := volumes[dir.Broker][dir.Dir]
		if !ok {
			volume = kafkaVolume{"-", "-"}
		}
		if filter != nil {
			if dir.Err != nil {
				return dir.Err
			}
			for _, p := range dir.Topics.Sorted() {
				rows = append(rows, []string{strconv.Itoa(int(p.Broker)), p.Dir, p.Topic, strconv.Itoa(int(p.Partition)),
					strconv.FormatInt(p.Size, 10), kafkaOffset(p.OffsetLag), strconv.FormatBool(p.IsFuture), volume.total, volume.usable})
			}
			showVolume = showVolume || volume.available()
			continue
		}
		if err := writeKafkaLogDir(out, dir, volume); err != nil {
			return err
		}
	}
	if len(rows) != 0 {
		columns := []string{"BROKER", "DIR", "TOPIC", "PARTITION", "SIZE", "OFFSET-LAG", "IS-FUTURE"}
		if showVolume {
			columns = append(columns, "TOTAL-BYTES", "USABLE-BYTES")
		} else {
			for i := range rows {
				rows[i] = rows[i][:len(columns)]
			}
		}
		return kafkaTable(out, columns, rows)
	}
	return nil
}

type kafkaVolume struct {
	total, usable string
}

func (v kafkaVolume) available() bool {
	return v.total != "-" || v.usable != "-"
}

func writeKafkaLogDir(out io.Writer, dir kadm.DescribedLogDir, volume kafkaVolume) error {
	if dir.Err != nil {
		return kafkaLine(out, "broker=%d dir=%s error=%s size=- partitions=-", dir.Broker, dir.Dir, oneLine(dir.Err.Error()))
	}
	partitionCount := 0
	sizes := make(map[string]int64)
	for topic, partitions := range dir.Topics {
		partitionCount += len(partitions)
		for _, p := range partitions {
			sizes[topic] += p.Size
		}
	}
	line := fmt.Sprintf("broker=%d dir=%s error=- size=%s partitions=%d",
		dir.Broker, dir.Dir, humanBytes(dir.Size()), partitionCount)
	if volume.available() {
		line += " total_bytes=" + volume.total + " usable_bytes=" + volume.usable
	}
	if err := kafkaLine(out, "%s", line); err != nil {
		return err
	}
	var topics []string
	for topic := range sizes {
		topics = append(topics, topic)
	}
	slices.SortFunc(topics, func(a, b string) int {
		if sizes[a] == sizes[b] {
			return strings.Compare(a, b)
		}
		if sizes[a] > sizes[b] {
			return -1
		}
		return 1
	})
	var top []string
	for _, topic := range topics[:min(10, len(topics))] {
		top = append(top, topic+"="+humanBytes(sizes[topic]))
	}
	if len(top) > 0 {
		return kafkaLine(out, "  top: %s", strings.Join(top, " "))
	}
	return nil
}

func humanBytes(size int64) string {
	if size < 1024 {
		return fmt.Sprintf("%dB", size)
	}
	scaled := float64(size) / 1024
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	i := 0
	for scaled >= 1024 && i+1 < len(units) {
		i++
		scaled /= 1024
	}
	return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.1f", scaled), "0"), ".") + units[i]
}
