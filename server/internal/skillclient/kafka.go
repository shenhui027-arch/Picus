package skillclient

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"picus/internal/skilltool"
)

type kafkaDriver struct{}

func init() { Register(kafkaDriver{}) }

func (kafkaDriver) Protocol() string { return skilltool.ProtocolKafka }

func (kafkaDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	component := t.Component
	if component == "" {
		component = skilltool.ProtocolKafka
	}
	if err := checkCall(component, call); err != nil {
		return err
	}
	client, admin, metadata, err := connectKafka(ctx, t)
	if err != nil {
		return err
	}
	defer client.Close()
	request := call.Request.Kafka
	params := request.Params
	out = &kafkaOutput{Writer: out, limit: call.rowLimit()}
	switch request.Type {
	case "list_groups", "describe_group", "group_lag":
		err = kafkaGroups(ctx, client, admin, request, out)
	case "list_topics", "describe_topic", "under_replicated", "unavailable_partitions", "under_min_isr", "at_min_isr":
		err = kafkaTopics(ctx, client, admin, request, out, call.rowLimit())
	case "log_dirs":
		err = kafkaLogDirs(ctx, client, admin, params["broker"], params["topic"], out)
	case "api_versions":
		err = kafkaAPIVersions(ctx, admin, metadata.Brokers, out)
	case "describe_quorum":
		var partition kmsg.DescribeQuorumResponseTopicPartition
		var nodes []kmsg.DescribeQuorumResponseNode
		partition, nodes, err = kafkaQuorum(ctx, client, metadata)
		if err == nil {
			err = writeKafkaQuorum(out, metadata.Cluster, partition, params["view"] == "replication")
			if err == nil {
				err = writeKafkaQuorumEndpoints(out, nodes)
			}
		} else if kafkaQuorumUnsupported(err) {
			err = &Error{Kind: KindServer, Msg: t.Redact(err.Error())}
		}
	case "broker_registrations":
		err = kafkaBrokerRegistrations(ctx, client, out)
	case "finalized_features":
		err = kafkaFinalizedFeatures(ctx, admin, out)
	case "broker_metadata":
		err = writeKafkaBrokers(out, metadata, call.Traits["mode"])
	case "broker_configs", "topic_configs":
		err = kafkaConfigs(ctx, admin, request, out)
	case "end_offsets":
		err = kafkaEndOffsets(ctx, admin, params["topic"], out)
	default:
		return Errorf(KindConfig, "Kafka request type is not supported")
	}
	if err == nil || errors.Is(err, ErrOutputFull) {
		return nil
	}
	return kafkaFailure(ctx, t, err, KindProtocol)
}

func (kafkaDriver) Probe(ctx context.Context, t *Target) (string, error) {
	client, admin, metadata, err := connectKafka(ctx, t)
	if err != nil {
		return "", err
	}
	defer client.Close()
	version := kafkaVersion(ctx, client, admin, metadata)
	return probeSummary(t, fmt.Sprintf("%d 个 broker 有应答", len(metadata.Brokers)), "Kafka", version), nil
}

func (kafkaDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	client, admin, metadata, err := connectKafka(ctx, t)
	if err != nil {
		return Detected{}, err
	}
	defer client.Close()
	return kafkaVersion(ctx, client, admin, metadata), nil
}

var kafkaVersionNumber = regexp.MustCompile("^v([0-9]+(?:\\.[0-9]+)+)$")

func kafkaVersion(ctx context.Context, client *kgo.Client, admin *kadm.Client, metadata kadm.Metadata) Detected {
	found := Detected{Traits: make(map[string]string)}
	// Both probes are fixed, read-only Kafka management requests with the caller's deadline.
	if _, _, err := kafkaQuorum(ctx, client, metadata); err == nil {
		found.Traits["mode"] = "kraft"
	}
	versions, err := admin.ApiVersions(ctx)
	if err != nil {
		return found
	}
	var best skilltool.Version
	sawModern, uncertain, zkController := false, false, false
	for _, broker := range versions.Sorted() {
		response := broker.Raw()
		if broker.Err != nil || response == nil || response.ErrorCode != 0 {
			continue
		}
		// KIP-896 removed these legacy API versions in 4.0. Keep the version
		// unknown if that capability conflicts with a lower version guess.
		var modernProduce, modernFetch bool
		var leaderAndISR, describeQuorum bool
		for _, api := range response.ApiKeys {
			switch kmsg.Key(api.ApiKey) {
			case kmsg.Produce:
				modernProduce = api.MinVersion >= 3
			case kmsg.Fetch:
				modernFetch = api.MinVersion >= 4
			case kmsg.LeaderAndISR:
				leaderAndISR = true
			case kmsg.DescribeQuorum:
				describeQuorum = true
			}
		}
		// LeaderAndISR is a ZooKeeper broker API. In a migration, a ZooKeeper
		// broker can still advertise it while a separate KRaft controller is active.
		if broker.NodeID == metadata.Controller && leaderAndISR && !describeQuorum {
			zkController = true
		}
		modern := modernProduce && modernFetch
		sawModern = sawModern || modern
		match := kafkaVersionNumber.FindStringSubmatch(broker.VersionGuess())
		if match == nil {
			uncertain = true
			continue
		}
		version, ok := skilltool.DetectedVersion("kafka", match[1], nil)
		if !ok || modern && version.Parts[0] < 4 {
			uncertain = true
			continue
		}
		if best.Raw == "" || slices.Compare(version.Parts, best.Parts) > 0 {
			best = version
		}
	}
	if sawModern || best.Matches(">=4") {
		found.Traits["mode"] = "kraft"
	} else if found.Traits["mode"] == "" && zkController {
		found.Traits["mode"] = "zookeeper"
	}
	if !uncertain {
		found.Raw = best.Raw
	}
	return found
}

func connectKafka(ctx context.Context, t *Target) (*kgo.Client, *kadm.Client, kadm.Metadata, error) {
	settings, err := kafkaProperties(t)
	if err != nil {
		return nil, nil, kadm.Metadata{}, err
	}
	tlsTarget := Target{TLS: settings.mode, CA: settings.ca}
	cfg, _, err := TLSConfig(&tlsTarget, "", "disable")
	if err != nil {
		return nil, nil, kadm.Metadata{}, err
	}
	if cfg != nil {
		if t.ClientConfig != nil {
			if settings.chainOnly {
				verifyChainOnly(cfg)
			} else {
				cfg.InsecureSkipVerify = false
				cfg.VerifyPeerCertificate = nil
			}
		}
		cfg.MinVersion = max(cfg.MinVersion, settings.minVersion)
		cfg.MaxVersion = settings.maxVersion
		if settings.cert != nil {
			cfg.Certificates = append(cfg.Certificates, *settings.cert)
		}
	}
	options := []kgo.Opt{
		kgo.SeedBrokers(t.Endpoints...), kgo.ClientID("picus-edge"),
		kgo.RequestTimeoutOverhead(5 * time.Second), kgo.RetryTimeout(remaining(ctx, t.Timeout)),
		kgo.RequestRetries(2), kgo.BrokerMaxReadBytes(defaultReadBudget),
		// franz-go validates the fetch limit even for clients that only send admin requests.
		kgo.FetchMaxBytes(defaultReadBudget),
		kgo.Dialer(func(dctx context.Context, network, address string) (net.Conn, error) {
			brokerTLS := cfg
			if cfg != nil {
				brokerTLS = cfg.Clone()
				brokerTLS.ServerName, _, _ = net.SplitHostPort(address)
			}
			return tlsDial(ctx, dctx, t.Dialer, network, address, brokerTLS)
		}),
	}
	if settings.sasl != nil {
		options = append(options, kgo.SASL(settings.sasl))
	}
	client, err := kgo.NewClient(options...)
	if err != nil {
		return nil, nil, kadm.Metadata{}, kafkaFailure(ctx, t, err, KindConfig)
	}
	admin := kadm.NewClient(client)
	admin.SetTimeoutMillis(int32(remaining(ctx, t.Timeout).Milliseconds()))
	metadata, err := admin.BrokerMetadata(ctx)
	if err != nil {
		client.Close()
		return nil, nil, kadm.Metadata{}, kafkaFailure(ctx, t, err, KindConnect)
	}
	// Only the registered cluster can advertise more brokers. Platform arguments never
	// supply a dial address, even when they include a bootstrap option.
	for _, broker := range metadata.Brokers {
		t.Dialer.Learn(kafkaAddress(broker))
	}
	if len(metadata.Brokers) == 0 {
		client.Close()
		return nil, nil, kadm.Metadata{}, Errorf(KindProtocol, "Kafka metadata contains no brokers")
	}
	return client, admin, metadata, nil
}

func kafkaFailure(ctx context.Context, t *Target, err error, fallback Kind) error {
	var auth *kadm.AuthError
	if errors.As(err, &auth) {
		return &Error{Kind: KindAuth, Msg: t.Redact(err.Error())}
	}
	var server *kerr.Error
	if errors.As(err, &server) {
		kind := KindServer
		if errors.Is(server, kerr.SaslAuthenticationFailed) || errors.Is(server, kerr.UnsupportedSaslMechanism) ||
			errors.Is(server, kerr.IllegalSaslState) || errors.Is(server, kerr.GroupAuthorizationFailed) ||
			errors.Is(server, kerr.TopicAuthorizationFailed) || errors.Is(server, kerr.ClusterAuthorizationFailed) {
			kind = KindAuth
		}
		return &Error{Kind: kind, Msg: t.Redact(err.Error())}
	}
	var networkErr *net.OpError
	if errors.As(err, &networkErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		fallback = KindConnect
	}
	if strings.Contains(err.Error(), "invalid large response size") || strings.Contains(err.Error(), "invalid negative response size") {
		fallback = KindProtocol
	}
	if strings.Contains(strings.ToLower(err.Error()), "sasl") && fallback == KindConnect {
		fallback = KindAuth
	}
	return t.failure(ctx, err, fallback)
}

func kafkaAddress(broker kadm.BrokerDetail) string {
	return net.JoinHostPort(broker.Host, strconv.FormatInt(int64(broker.Port), 10))
}

type kafkaOutput struct {
	io.Writer
	rows, limit int
}

func kafkaLine(out io.Writer, format string, args ...any) error {
	if counted, ok := out.(*kafkaOutput); ok {
		if counted.rows == counted.limit {
			return truncateRows(counted.Writer, counted.limit)
		}
		counted.rows++
	}
	return finishOutput(out, []byte(MaskConnectionStrings(fmt.Sprintf(format, args...))+"\n"))
}

func kafkaDecoration(out io.Writer) io.Writer {
	if counted, ok := out.(*kafkaOutput); ok {
		return counted.Writer
	}
	return out
}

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
