package skillclient

import (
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
