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

func kafkaGroups(ctx context.Context, client *kgo.Client, admin *kadm.Client, request *skilltool.KafkaRequest, out io.Writer) error {
	group := request.Params["group"]
	if request.Type == "group_lag" && group != "*" {
		return kafkaGroup(ctx, admin, request, group, out)
	}
	listed, err := listKafkaGroups(ctx, client, request.Params["group_type"], request.Params["state"])
	if group != "*" && request.Type == "describe_group" && errors.Is(err, kerr.ClusterAuthorizationFailed) {
		return kafkaGroup(ctx, admin, request, group, out)
	}
	if err != nil {
		return err
	}
	if request.Type == "list_groups" {
		for _, group := range listed {
			if err := kafkaLine(out, "%s type=%s state=%s", group.Group, kafkaOptional(group.GroupType), kafkaOptional(group.GroupState)); err != nil {
				return err
			}
		}
		return nil
	}
	var groups []string
	types := make(map[string]string, len(listed))
	for _, item := range listed {
		groups = append(groups, item.Group)
		types[item.Group] = item.GroupType
	}
	if group != "*" {
		groups = []string{group}
	}
	return writeKafkaGroups(out, groups, func(group string) error {
		if request.Type == "describe_group" && types[group] == "consumer" {
			return describeKafkaConsumerGroup(ctx, client, request, group, out)
		}
		return kafkaGroup(ctx, admin, request, group, out)
	})
}

func listKafkaGroups(ctx context.Context, client *kgo.Client, groupType, state string) ([]kmsg.ListGroupsResponseGroup, error) {
	request := kmsg.NewPtrListGroupsRequest()
	if groupType != "" {
		request.TypesFilter = []string{groupType}
	}
	if state != "" {
		request.StatesFilter = []string{state}
	}
	var groups []kmsg.ListGroupsResponseGroup
	for _, shard := range client.RequestSharded(ctx, request) {
		if shard.Err != nil {
			return nil, shard.Err
		}
		response := shard.Resp.(*kmsg.ListGroupsResponse)
		if err := kerr.ErrorForCode(response.ErrorCode); err != nil {
			return nil, err
		}
		if groupType != "" && response.Version < 5 || state != "" && response.Version < 4 {
			return nil, Errorf(KindServer, "broker does not support the selected group filter")
		}
		for _, group := range response.Groups {
			if response.Version < 5 {
				group.GroupType = "classic"
			}
			groups = append(groups, group)
		}
	}
	slices.SortFunc(groups, func(a, b kmsg.ListGroupsResponseGroup) int { return strings.Compare(a.Group, b.Group) })
	return groups, nil
}

func describeKafkaConsumerGroup(ctx context.Context, client *kgo.Client, request *skilltool.KafkaRequest, group string, out io.Writer) error {
	query := kmsg.NewPtrConsumerGroupDescribeRequest()
	query.Groups = []string{group}
	for _, shard := range client.RequestSharded(ctx, query) {
		if shard.Err != nil {
			return shard.Err
		}
		response := shard.Resp.(*kmsg.ConsumerGroupDescribeResponse)
		for _, described := range response.Groups {
			if described.Group != group {
				continue
			}
			err := kerr.ErrorForCode(described.ErrorCode)
			if errors.Is(err, kerr.GroupIDNotFound) {
				break
			}
			if err != nil {
				return err
			}
			return writeKafkaConsumerGroup(out, described, request.Params["members"] == "true", request.Params["verbose"] == "true")
		}
	}
	return kafkaLine(out, "Consumer group '%s' does not exist.", group)
}

func writeKafkaConsumerGroup(out io.Writer, group kmsg.ConsumerGroupDescribeResponseGroup, members, verbose bool) error {
	if err := kafkaLine(out, "GROUP %s type=consumer state=%s epoch=%d assignment_epoch=%d assignor=%s members=%d",
		group.Group, group.State, group.Epoch, group.AssignmentEpoch, kafkaOptional(group.AssignorName), len(group.Members)); err != nil || !members {
		return err
	}
	columns := []string{"CONSUMER-ID", "HOST", "CLIENT-ID", "MEMBER-EPOCH", "#PARTITIONS", "#TARGET-PARTITIONS"}
	if verbose {
		columns = append(columns, "ASSIGNMENT", "TARGET-ASSIGNMENT")
	}
	var rows [][]string
	for _, member := range group.Members {
		current, assignment := kafkaConsumerAssignment(member.Assignment, verbose)
		target, targetAssignment := kafkaConsumerAssignment(member.TargetAssignment, verbose)
		row := []string{member.MemberID, member.ClientHost, member.ClientID, strconv.Itoa(int(member.MemberEpoch)),
			strconv.Itoa(current), strconv.Itoa(target)}
		if verbose {
			row = append(row, assignment, targetAssignment)
		}
		rows = append(rows, row)
	}
	return kafkaTable(out, columns, rows)
}

func kafkaConsumerAssignment(assignment kmsg.Assignment, verbose bool) (int, string) {
	count := 0
	var topics []string
	for _, topic := range assignment.TopicPartitions {
		count += len(topic.Partitions)
		if verbose {
			partitions := slices.Clone(topic.Partitions)
			slices.Sort(partitions)
			topics = append(topics, topic.Topic+"("+joinInts(partitions)+")")
		}
	}
	slices.Sort(topics)
	return count, kafkaOptional(strings.Join(topics, ", "))
}

func writeKafkaGroups(out io.Writer, groups []string, run func(string) error) (err error) {
	const maxGroups = 50
	shown := 0
	if len(groups) > maxGroups {
		defer func() {
			if err != nil && !errors.Is(err, ErrOutputFull) {
				return
			}
			dst := kafkaDecoration(out)
			markTruncated(dst)
			if noticeErr := kafkaLine(dst, "还有 %d 个组未列出，指定 group 查看", len(groups)-shown); err == nil {
				err = noticeErr
			}
		}()
	}
	for i, group := range groups[:min(len(groups), maxGroups)] {
		if counted, ok := out.(*kafkaOutput); ok && counted.rows == counted.limit {
			return truncateRows(counted.Writer, counted.limit)
		}
		if i > 0 {
			if err := kafkaLine(kafkaDecoration(out), ""); err != nil {
				return err
			}
		}
		if err := run(group); err != nil {
			return err
		}
		shown++
	}
	return nil
}

func kafkaGroup(ctx context.Context, admin *kadm.Client, request *skilltool.KafkaRequest, group string, out io.Writer) error {
	if request.Type == "describe_group" {
		groups, err := admin.DescribeGroups(ctx, group)
		if err != nil && !errors.Is(err, kerr.GroupIDNotFound) {
			return err
		}
		g, ok := groups[group]
		if !ok || g.State == "Dead" || errors.Is(g.Err, kerr.GroupIDNotFound) {
			return kafkaLine(out, "Consumer group '%s' does not exist.", group)
		}
		if g.Err != nil {
			return g.Err
		}
		if request.Params["members"] == "true" {
			if err := kafkaLine(out, "GROUP %s type=classic state=%s", group, g.State); err != nil {
				return err
			}
			return writeKafkaMembers(out, group, g.Members, request.Params["verbose"] == "true")
		}
		coordinator := fmt.Sprintf("%s (%d)", kafkaAddress(g.Coordinator), g.Coordinator.NodeID)
		return kafkaTable(out, []string{"GROUP", "TYPE", "COORDINATOR (ID)", "ASSIGNMENT-STRATEGY", "STATE", "#MEMBERS"},
			[][]string{{group, "classic", coordinator, kafkaOptional(g.Protocol), g.State, strconv.Itoa(len(g.Members))}})
	}

	groups, err := admin.Lag(ctx, group)
	if err != nil && !errors.Is(err, kerr.GroupIDNotFound) {
		return err
	}
	g, ok := groups[group]
	if !ok || g.State == "Dead" || errors.Is(g.Error(), kerr.GroupIDNotFound) {
		return kafkaLine(out, "Consumer group '%s' does not exist.", group)
	}
	if err := g.Error(); err != nil {
		return err
	}
	return writeKafkaLag(out, g)
}

func writeKafkaLag(out io.Writer, group kadm.DescribedGroupLag) error {
	partitions := group.Lag.Sorted()
	total := kafkaOffset(group.Lag.Total())
	if slices.ContainsFunc(partitions, func(partition kadm.GroupMemberLag) bool { return partition.Lag < 0 }) {
		total = "-"
	}
	if err := kafkaLine(out, "GROUP %s state=%s members=%d total_lag=%s", group.Group, group.State, len(group.Members), total); err != nil {
		return err
	}
	var rows [][]string
	for _, p := range partitions {
		consumer, host, client := "-", "-", "-"
		if p.Member != nil {
			consumer, host, client = p.Member.MemberID, p.Member.ClientHost, p.Member.ClientID
		}
		rows = append(rows, []string{p.Topic, strconv.Itoa(int(p.Partition)), kafkaOffset(p.Commit.At),
			kafkaOffset(p.End.Offset), kafkaOffset(p.Lag), consumer, host, client})
	}
	return kafkaTable(out, []string{"TOPIC", "PARTITION", "CURRENT-OFFSET", "LOG-END-OFFSET", "LAG", "CONSUMER-ID", "HOST", "CLIENT-ID"}, rows)
}

func writeKafkaMembers(out io.Writer, group string, members []kadm.DescribedGroupMember, verbose bool) error {
	columns := []string{"GROUP", "CONSUMER-ID", "HOST", "CLIENT-ID", "#PARTITIONS"}
	if verbose {
		columns = append(columns, "ASSIGNMENT")
	}
	var rows [][]string
	for _, member := range members {
		n := 0
		var assigned []string
		if assignment, ok := member.Assigned.AsConsumer(); ok {
			for _, topic := range assignment.Topics {
				n += len(topic.Partitions)
				if verbose {
					sorted := slices.Clone(topic.Partitions)
					slices.Sort(sorted)
					assigned = append(assigned, topic.Topic+"("+joinInts(sorted)+")")
				}
			}
		}
		row := []string{group, member.MemberID, member.ClientHost, member.ClientID, strconv.Itoa(n)}
		if verbose {
			slices.Sort(assigned)
			row = append(row, kafkaOptional(strings.Join(assigned, ", ")))
		}
		rows = append(rows, row)
	}
	return kafkaTable(out, columns, rows)
}

func kafkaOffset(offset int64) string {
	if offset < 0 {
		return "-"
	}
	return strconv.FormatInt(offset, 10)
}

func kafkaOptional(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func kafkaTable(out io.Writer, cols []string, rows [][]string) error {
	var capped *kafkaOutput
	if counted, ok := out.(*kafkaOutput); ok && len(rows) > counted.limit-counted.rows {
		capped = counted
		rows = rows[:counted.limit-counted.rows]
		if len(rows) == 0 {
			return truncateRows(capped.Writer, capped.limit)
		}
	}
	widths := make([]int, len(cols))
	for _, row := range append([][]string{cols}, rows...) {
		for i, value := range row {
			widths[i] = max(widths[i], len([]rune(value)))
		}
	}
	for index, row := range append([][]string{cols}, rows...) {
		var line strings.Builder
		for i, value := range row {
			if i == len(row)-1 {
				line.WriteString(value)
			} else {
				line.WriteString(pad(value, widths[i]+2, false))
			}
		}
		writer := out
		if index == 0 {
			writer = kafkaDecoration(out)
		}
		if err := kafkaLine(writer, "%s", line.String()); err != nil {
			return err
		}
	}
	if capped != nil {
		return truncateRows(capped.Writer, capped.limit)
	}
	return nil
}
