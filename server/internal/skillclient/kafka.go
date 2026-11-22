package skillclient

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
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
		err = kafkaGroups(ctx, admin, request, out)
	case "list_topics", "describe_topic", "under_replicated", "unavailable_partitions", "under_min_isr", "at_min_isr":
		err = kafkaTopics(ctx, admin, request, out)
	case "log_dirs":
		err = kafkaLogDirs(ctx, admin, params["broker"], params["topic"], out)
	case "api_versions":
		err = kafkaAPIVersions(ctx, admin, metadata.Brokers, out)
	case "describe_quorum":
		var partition kmsg.DescribeQuorumResponseTopicPartition
		partition, err = kafkaQuorum(ctx, client, metadata)
		if err == nil {
			err = writeKafkaQuorum(out, metadata.Cluster, partition, params["view"] == "replication")
		} else if kafkaQuorumUnsupported(err) {
			err = &Error{Kind: KindServer, Msg: t.Redact(err.Error())}
		}
	case "broker_metadata":
		err = writeKafkaBrokers(out, metadata)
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
	version, _ := kafkaVersion(ctx, t, client, admin, metadata)
	return probeSummary(t, fmt.Sprintf("%d 个 broker 有应答，控制器 %d", len(metadata.Brokers), metadata.Controller), "Kafka", version), nil
}

func (kafkaDriver) Version(ctx context.Context, t *Target) (string, error) {
	client, admin, metadata, err := connectKafka(ctx, t)
	if err != nil {
		return "", err
	}
	defer client.Close()
	return kafkaVersion(ctx, t, client, admin, metadata)
}

var kafkaVersionNumber = regexp.MustCompile(`\bv([0-9]+(?:\.[0-9]+)+)\b`)

func kafkaVersion(ctx context.Context, t *Target, client *kgo.Client, admin *kadm.Client, metadata kadm.Metadata) (string, error) {
	versions, err := admin.ApiVersions(ctx)
	if err != nil {
		return "", kafkaFailure(ctx, t, err, KindProtocol)
	}
	mode := "kraft"
	if _, err := kafkaQuorum(ctx, client, metadata); err != nil {
		if !kafkaQuorumUnsupported(err) {
			return "", kafkaFailure(ctx, t, err, KindProtocol)
		}
		mode = "zookeeper"
	}
	var best skilltool.Version
	var failed error
	for _, broker := range versions.Sorted() {
		if broker.Err != nil || broker.Raw() == nil {
			failed = broker.Err
			continue
		}
		guess := broker.VersionGuess()
		if strings.HasPrefix(guess, "not even ") {
			continue
		}
		match := kafkaVersionNumber.FindStringSubmatch(guess)
		if match == nil {
			continue
		}
		raw := match[1] + " " + mode
		if version, ok := skilltool.ParseVersion("kafka", raw); ok &&
			(best.Raw == "" || slices.Compare(version.Parts, best.Parts) > 0) {
			best = version
		}
	}
	if best.Raw == "" && failed != nil {
		return "", kafkaFailure(ctx, t, failed, KindProtocol)
	}
	return best.Raw, nil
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
			errors.Is(server, kerr.IllegalSaslState) {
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

func kafkaGroups(ctx context.Context, admin *kadm.Client, request *skilltool.KafkaRequest, out io.Writer) error {
	group := request.Params["group"]
	var groups []string
	if request.Type == "list_groups" || group == "*" {
		listed, err := admin.ListGroups(ctx)
		if err != nil {
			return err
		}
		for _, g := range listed.Sorted() {
			if request.Type == "list_groups" {
				if err := kafkaLine(out, "%s", g.Group); err != nil {
					return err
				}
			} else {
				groups = append(groups, g.Group)
			}
		}
	} else {
		groups = []string{group}
	}
	return writeKafkaGroups(out, groups, func(group string) error {
		return kafkaGroup(ctx, admin, request, group, out)
	})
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
			return writeKafkaMembers(out, group, g.Members, request.Params["verbose"] == "true")
		}
		coordinator := fmt.Sprintf("%s (%d)", kafkaAddress(g.Coordinator), g.Coordinator.NodeID)
		return kafkaTable(out, []string{"GROUP", "COORDINATOR (ID)", "ASSIGNMENT-STRATEGY", "STATE", "#MEMBERS"},
			[][]string{{group, coordinator, kafkaOptional(g.Protocol), g.State, strconv.Itoa(len(g.Members))}})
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

func kafkaTopics(ctx context.Context, admin *kadm.Client, request *skilltool.KafkaRequest, out io.Writer) error {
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
			if err := writeKafkaPartition(out, topic.Topic, p); err != nil {
				return err
			}
		}
	}
	return nil
}

func joinInts(values []int32) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = strconv.FormatInt(int64(v), 10)
	}
	return strings.Join(parts, ",")
}

func writeKafkaPartition(out io.Writer, topic string, p kadm.PartitionDetail) error {
	line := fmt.Sprintf("\tTopic: %s\tPartition: %d\tLeader: %d\tReplicas: %s\tIsr: %s",
		topic, p.Partition, p.Leader, joinInts(p.Replicas), joinInts(p.ISR))
	if len(p.OfflineReplicas) > 0 {
		line += "\tOffline: " + joinInts(p.OfflineReplicas)
	}
	return kafkaLine(out, "%s", line)
}

func kafkaLogDirs(ctx context.Context, admin *kadm.Client, brokers, names string, out io.Writer) error {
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
	var dirs kadm.DescribedAllLogDirs
	if brokers != "" {
		dirs = make(kadm.DescribedAllLogDirs)
		for value := range strings.SplitSeq(brokers, ",") {
			id, err := strconv.ParseInt(value, 10, 32)
			if err != nil || id < 0 {
				return Errorf(KindConfig, "Kafka log_dirs requires broker IDs")
			}
			list, err := admin.DescribeBrokerLogDirs(ctx, int32(id), filter)
			if err != nil {
				return err
			}
			dirs[int32(id)] = list
		}
	} else {
		var err error
		dirs, err = admin.DescribeAllLogDirs(ctx, filter)
		if err != nil {
			return err
		}
	}
	var rows [][]string
	for _, dir := range dirs.Sorted() {
		if filter != nil {
			if dir.Err != nil {
				return dir.Err
			}
			for _, p := range dir.Topics.Sorted() {
				rows = append(rows, []string{strconv.Itoa(int(p.Broker)), p.Dir, p.Topic, strconv.Itoa(int(p.Partition)),
					strconv.FormatInt(p.Size, 10), kafkaOffset(p.OffsetLag), strconv.FormatBool(p.IsFuture)})
			}
			continue
		}
		if err := writeKafkaLogDir(out, dir); err != nil {
			return err
		}
	}
	if len(rows) != 0 {
		return kafkaTable(out, []string{"BROKER", "DIR", "TOPIC", "PARTITION", "SIZE", "OFFSET-LAG", "IS-FUTURE"}, rows)
	}
	return nil
}

func writeKafkaLogDir(out io.Writer, dir kadm.DescribedLogDir) error {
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
	if err := kafkaLine(out, "broker=%d dir=%s error=%s size=%s partitions=%d",
		dir.Broker, dir.Dir, "-", humanBytes(dir.Size()), partitionCount); err != nil {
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

func kafkaQuorum(ctx context.Context, client *kgo.Client, metadata kadm.Metadata) (kmsg.DescribeQuorumResponseTopicPartition, error) {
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
		return empty, err
	}
	response, ok := raw.(*kmsg.DescribeQuorumResponse)
	if !ok {
		return empty, Errorf(KindProtocol, "unexpected DescribeQuorum response")
	}
	if err := kerr.ErrorForCode(response.ErrorCode); err != nil {
		return empty, err
	}
	for _, topic := range response.Topics {
		if topic.Topic == "__cluster_metadata" {
			for _, partition := range topic.Partitions {
				if partition.Partition == 0 {
					return partition, kerr.ErrorForCode(partition.ErrorCode)
				}
			}
		}
	}
	return empty, Errorf(KindProtocol, "DescribeQuorum response has no metadata partition")
}

func writeKafkaQuorum(out io.Writer, cluster string, p kmsg.DescribeQuorumResponseTopicPartition, replication bool) error {
	var voters, observers []int32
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
			if replication {
				rows = append(rows, []string{strconv.Itoa(int(replica.ReplicaID)), kafkaOffset(replica.LogEndOffset), kafkaOffset(lag),
					kafkaOffset(replica.LastFetchTimestamp), kafkaOffset(replica.LastCaughtUpTimestamp), status})
			}
		}
	}
	if replication {
		return kafkaTable(out, []string{"NodeId", "LogEndOffset", "Lag", "LastFetchTimestamp", "LastCaughtUpTimestamp", "Status"}, rows)
	}
	slices.Sort(voters)
	slices.Sort(observers)
	return kafkaLine(out, "ClusterId: %s\nLeaderId: %d\nLeaderEpoch: %d\nHighWatermark: %d\nMaxFollowerLag: %d\nMaxFollowerLagTimeMs: %d\nCurrentVoters: [%s]\nCurrentObservers: [%s]",
		cluster, p.LeaderID, p.LeaderEpoch, p.HighWatermark, maxLag, maxTime, joinInts(voters), joinInts(observers))
}


func writeKafkaBrokers(out io.Writer, metadata kadm.Metadata) error {
	if err := kafkaLine(out, "Controller: %d", metadata.Controller); err != nil {
		return err
	}
	brokers := slices.Clone(metadata.Brokers)
	slices.SortFunc(brokers, func(a, b kadm.BrokerDetail) int { return cmp.Compare(a.NodeID, b.NodeID) })
	var rows [][]string
	for _, broker := range brokers {
		rack := "-"
		if broker.Rack != nil {
			rack = *broker.Rack
		}
		rows = append(rows, []string{strconv.Itoa(int(broker.NodeID)), kafkaAddress(broker), rack,
			strconv.FormatBool(broker.NodeID == metadata.Controller)})
	}
	return kafkaTable(out, []string{"BROKER", "ADDRESS", "RACK", "CONTROLLER"}, rows)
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
