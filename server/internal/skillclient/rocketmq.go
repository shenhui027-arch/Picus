package skillclient

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/skilltool"
)

type rocketMQDriver struct{}

func init() { Register(rocketMQDriver{}) }

func (rocketMQDriver) Protocol() string { return skilltool.ProtocolRocketMQ }

type rocketHeader struct {
	Code     int32             `json:"code"`
	Language string            `json:"language,omitempty"`
	Version  int32             `json:"version"`
	Opaque   int32             `json:"opaque"`
	Flag     int32             `json:"flag"`
	Remark   string            `json:"remark,omitempty"`
	Ext      map[string]string `json:"extFields,omitempty"`
}

const rocketBodyLimit = 1 << 20

func rocketRequestFrame(r *skilltool.RocketMQRequest) []byte {
	code, _ := strconv.ParseInt(r.Code, 10, 32)
	header, _ := json.Marshal(rocketHeader{Code: int32(code), Language: "OTHER", Version: 475,
		Opaque: 1, Ext: skilltool.RocketMQFields(r)})
	frame := binary.BigEndian.AppendUint32(nil, uint32(4+len(header)))
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(header)))
	return append(frame, header...)
}

// RocketMQ 二进制头由固定字段和两个长度标记的字节段组成。
func rocketBinaryHeader(data []byte) (rocketHeader, error) {
	var header rocketHeader
	short := Errorf(KindProtocol, "RocketMQ 二进制响应头长度无效")
	if len(data) < 21 {
		return header, short
	}
	header.Code = int32(binary.BigEndian.Uint16(data[:2]))
	header.Version = int32(binary.BigEndian.Uint16(data[3:5]))
	header.Opaque = int32(binary.BigEndian.Uint32(data[5:9]))
	header.Flag = int32(binary.BigEndian.Uint32(data[9:13]))
	rest := bytes.NewReader(data[13:])
	readText := func(width int) (string, error) {
		var size uint32
		if width == 2 {
			var n uint16
			if err := binary.Read(rest, binary.BigEndian, &n); err != nil {
				return "", short
			}
			size = uint32(n)
		} else if err := binary.Read(rest, binary.BigEndian, &size); err != nil {
			return "", short
		}
		if size > uint32(rest.Len()) {
			return "", short
		}
		text := make([]byte, size)
		_, err := io.ReadFull(rest, text)
		return string(text), err
	}
	var err error
	header.Remark, err = readText(4)
	if err != nil {
		return header, err
	}
	var extSize uint32
	if binary.Read(rest, binary.BigEndian, &extSize) != nil || extSize != uint32(rest.Len()) {
		return header, short
	}
	header.Ext = make(map[string]string)
	for rest.Len() > 0 {
		key, err := readText(2)
		if err != nil || key == "" {
			return header, short
		}
		value, err := readText(4)
		if err != nil {
			return header, short
		}
		header.Ext[key] = value
	}
	return header, nil
}

func rocketReadFrame(conn io.Reader) (header rocketHeader, body []byte, cut bool, err error) {
	var lengths [8]byte
	if _, err = io.ReadFull(conn, lengths[:]); err != nil {
		return
	}
	total := binary.BigEndian.Uint32(lengths[:4])
	marked := binary.BigEndian.Uint32(lengths[4:])
	headSize := marked & 0x00ffffff
	if total < 4 || headSize == 0 || headSize > 64<<10 || headSize > total-4 {
		err = Errorf(KindProtocol, "RocketMQ 响应帧长度无效")
		return
	}
	data := make([]byte, headSize)
	if _, err = io.ReadFull(conn, data); err != nil {
		return
	}
	switch marked >> 24 {
	case 0:
		err = json.Unmarshal(data, &header)
	case 1:
		header, err = rocketBinaryHeader(data)
	default:
		err = Errorf(KindProtocol, "RocketMQ 响应头序列化类型未知")
	}
	if err != nil {
		return
	}
	if header.Opaque != 1 || header.Flag&1 != 1 {
		err = Errorf(KindProtocol, "RocketMQ 响应编号或标记不匹配")
		return
	}
	bodySize := total - 4 - headSize
	if bodySize > rocketBodyLimit {
		cut = true
		return
	}
	body = make([]byte, bodySize)
	_, err = io.ReadFull(conn, body)
	return
}

func rocketExchange(ctx context.Context, t *Target, r *skilltool.RocketMQRequest) (rocketHeader, []byte, bool, error) {
	if len(t.Endpoints) != 1 || t.Dialer == nil {
		return rocketHeader{}, nil, false, Errorf(KindNotRegistered, "RocketMQ 需要一个单独登记的端点")
	}
	t.AddSecret(t.Password)
	if t.Username != "" || t.Password != "" {
		return rocketHeader{}, nil, false, Errorf(KindConfig, "当前 RocketMQ 目录适用无 ACL 签名的诊断端点")
	}
	addr := t.Endpoints[0]
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return rocketHeader{}, nil, false, t.failure(ctx, err, KindConfig)
	}
	tlsConfig, _, err := TLSConfig(t, host, "disable")
	if err != nil {
		return rocketHeader{}, nil, false, err
	}
	conn, err := tlsDial(ctx, ctx, t.Dialer, "tcp", addr, tlsConfig)
	if err != nil {
		return rocketHeader{}, nil, false, t.failure(ctx, err, KindConnect)
	}
	defer conn.Close()
	if err := finishOutput(conn, rocketRequestFrame(r)); err != nil {
		return rocketHeader{}, nil, false, t.failure(ctx, err, KindProtocol)
	}
	header, body, cut, err := rocketReadFrame(conn)
	if err != nil {
		return header, nil, false, t.failure(ctx, err, KindProtocol)
	}
	return header, body, cut, nil
}

func rocketVersion(t *Target, header rocketHeader) (Detected, bool) {
	raw := strconv.Itoa(int(header.Version))
	version, ok := skilltool.DetectedVersion(skilltool.ProtocolRocketMQ, raw, nil)
	if ok {
		raw = skilltool.VersionLabel(skilltool.ProtocolRocketMQ, version.Raw, nil)
		if t.responseVersion == "" {
			t.responseVersion = raw
		}
	}
	return Detected{Raw: raw}, ok
}

func (d rocketMQDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	if v := skilltool.CheckRequest(skilltool.ProtocolRocketMQ, call.Request); v != nil {
		return v
	}
	r := call.Request.RocketMQ
	role := call.Traits["role"]
	if role == "" {
		detected, err := d.Version(ctx, t)
		if err != nil {
			return err
		}
		role = detected.Traits["role"]
	}
	if required := skilltool.RocketMQRole(r.Code); role != required {
		return Errorf(KindWrongRole, "该 RocketMQ 操作需要 %s 节点，当前节点是 %s", required, role)
	}
	timeout := 8 * time.Second
	switch r.Code {
	case "105", "106", "206", "224", "304", "319", "901":
		timeout = 5 * time.Second
	case "307":
		timeout = 15 * time.Second
	}
	ctx, cancel := s3Timeout(ctx, t, timeout)
	defer cancel()
	switch r.Code {
	case "901", "351", "352", "343", "345", "907":
		code := "28"
		if r.Code == "901" {
			code = "106"
		}
		if t.responseVersion == "" {
			h, _, _, err := rocketExchange(ctx, t, &skilltool.RocketMQRequest{Code: code})
			if err != nil {
				return err
			}
			if h.Code != 0 {
				return rocketServerFailure(t, h)
			}
			rocketVersion(t, h)
		}
		version, ok := skilltool.DetectedVersion(skilltool.ProtocolRocketMQ, t.responseVersion, nil)
		if !ok || !version.Matches(">=5.3.1") {
			return Errorf(KindServer, "服务端版本 %s，当前请求码 %s 需要 5.3.1 或更新版本", t.Sanitize(t.responseVersion), r.Code)
		}
	}
	header, body, cut, err := rocketExchange(ctx, t, r)
	if err != nil {
		return err
	}
	if r.Code != "307" {
		rocketVersion(t, header)
	}
	if header.Code != 0 {
		if header.Code == 17 || header.Code == 22 || header.Code == 206 ||
			(header.Code == 1 && r.Code == "38" && strings.HasPrefix(header.Remark, "no consumer for this group")) {
			return outputError(t, ctx, writeS3JSON(out, t, map[string]any{"code": header.Code,
				"remark": header.Remark, "version": header.Version}, call.rowLimit()))
		}
		return rocketServerFailure(t, header)
	}
	if cut {
		return outputError(t, ctx, s3Truncated(out))
	}
	value, cut, err := rocketProjection(r.Code, header.Ext, body, call.rowLimit())
	if err != nil {
		return t.failure(ctx, err, KindProtocol)
	}
	if err := writeS3JSON(out, t, value, call.rowLimit()); err != nil {
		return outputError(t, ctx, err)
	}
	if cut {
		return outputError(t, ctx, s3Truncated(out))
	}
	return nil
}

func rocketServerFailure(t *Target, header rocketHeader) error {
	kind := KindServer
	if header.Code == 16 {
		kind = KindAuth
	}
	return &Error{Kind: kind, Msg: fmt.Sprintf("RocketMQ code=%d version=%d：%s", header.Code, header.Version, oneLine(s3Redact(t, header.Remark)))}
}

func (rocketMQDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	ctx, cancel := s3Timeout(ctx, t, 5*time.Second)
	defer cancel()
	// Brokers reject the NameServer probe with code 3. NameServers may ignore a broker probe.
	for _, code := range []string{"106", "28"} {
		header, body, cut, err := rocketExchange(ctx, t, &skilltool.RocketMQRequest{Code: code})
		if err != nil {
			return Detected{}, err
		}
		if header.Code == 3 {
			continue
		}
		if header.Code != 0 {
			return Detected{}, rocketServerFailure(t, header)
		}
		traits := map[string]string{"role": skilltool.RocketMQRole(code)}
		if code == "28" && !cut {
			reply, _ := s3JSON(body)
			desc, _ := s3Map(s3Map(reply)["table"])["brokerVersionDesc"].(string)
			if _, ok := skilltool.DetectedVersion(skilltool.ProtocolRocketMQ, desc, nil); ok {
				t.responseVersion = skilltool.VersionLabel(skilltool.ProtocolRocketMQ, desc, nil)
				return Detected{Raw: t.responseVersion, Traits: traits}, nil
			}
		}
		if version, ok := rocketVersion(t, header); ok {
			version.Traits = traits
			return version, nil
		}
		return Detected{}, Errorf(KindProtocol, "RocketMQ 未确认服务端版本（序号 %d）", header.Version)
	}
	return Detected{}, Errorf(KindServer, "RocketMQ 端点未响应允许的版本探测")
}

func (d rocketMQDriver) Probe(ctx context.Context, t *Target) (string, error) {
	detected, err := d.Version(ctx, t)
	if err != nil {
		return "", err
	}
	return probeSummary(t, "连接成功", "RocketMQ", detected), nil
}

var rocketBrokerSettings = strings.Fields("brokerRole flushDiskType deleteWhen fileReservedTime diskMaxUsedSpaceRatio autoCreateTopicEnable autoCreateSubscriptionGroup brokerPermission slaveReadEnable maxMessageSize sendThreadPoolNums enableControllerMode transientStorePoolEnable")
var rocketNameSettings = strings.Fields("orderMessageEnable clusterTest returnOrderTopicConfigToBroker scanNotActiveBrokerInterval supportActingMaster")
var rocketRuntime = strings.Fields("brokerVersion brokerVersionDesc brokerActive bootTimestamp runtime putTps getFoundTps getMissTps getTotalTps getTransferredTps getTransferedTps sendThreadPoolQueueSize sendThreadPoolQueueCapacity pullThreadPoolQueueSize pullThreadPoolQueueCapacity dispatchBehindBytes putMessageFailedTimes putLatency99 putLatency999 commitLogDiskRatio consumeQueueDiskRatio commitLogDirCapacity earliestMessageTimeStamp msgPutTotalTodayNow msgGetTotalTodayNow timerEnqueueTps timerDequeueTps timerOffsetBehind timerReadBehind timerCongestNum")
var rocketGroupSettings = strings.Fields("groupName consumeEnable consumeBroadcastEnable retryMaxTimes consumeMessageOrderly consumeTimeoutMinute retryQueueNums")
var rocketTopicSettings = strings.Fields("topicName readQueueNums writeQueueNums perm topicFilterType topicSysFlag order")

func rocketProjection(code string, ext map[string]string, body []byte, limit int) (any, bool, error) {
	switch code {
	case "26", "319":
		names := rocketBrokerSettings
		if code == "319" {
			names = rocketNameSettings
		}
		values := make(map[string]any)
		for line := range strings.SplitSeq(string(body), "\n") {
			key, value, ok := strings.Cut(line, "=")
			if ok && slices.Contains(names, strings.TrimSpace(key)) {
				values[strings.TrimSpace(key)] = strings.TrimSpace(value)
			}
		}
		return values, false, nil
	}
	if len(body) == 0 {
		fields := make(map[string]any)
		for _, name := range []string{"offset", "timestamp"} {
			if value, exists := ext[name]; exists {
				fields[name] = value
			}
		}
		return fields, false, nil
	}
	value, err := decodeRocketJSON(body)
	if err != nil {
		return nil, false, err
	}
	object := s3Map(value)
	switch code {
	case "28":
		value = s3Pick(s3Map(object["table"]), rocketRuntime...)
	case "317":
		items, cut := rocketLag(object, limit)
		return items, cut, nil
	case "201":
		groups := s3Map(object["subscriptionGroupTable"])
		for name, config := range groups {
			groups[name] = s3Pick(s3Map(config), rocketGroupSettings...)
		}
		value = groups
	case "352":
		value = s3Pick(object, rocketGroupSettings...)
	case "21":
		topics := s3Map(object["topicConfigTable"])
		for name, config := range topics {
			topics[name] = s3Pick(s3Map(config), rocketTopicSettings...)
		}
		value = topics
	case "351":
		value = s3Pick(object, rocketTopicSettings...)
	case "203":
		subscriptions := s3Map(object["subscriptionTable"])
		for topic, item := range subscriptions {
			subscriptions[topic] = rocketSubscription(s3Map(item))
		}
		value = s3Pick(object, "connectionSet", "subscriptionTable", "consumeType", "messageModel", "consumeFromWhere")
	case "345":
		object["subscriptionData"] = rocketSubscription(s3Map(object["subscriptionData"]))
		value = s3Pick(object, "group", "topic", "subscriptionData")
	case "307":
		subscriptions, _ := object["subscriptionSet"].([]any)
		for i, item := range subscriptions {
			subscriptions[i] = rocketSubscription(s3Map(item))
		}
		value = s3Pick(object, "mqTable", "statusTable", "mqPopTable", "subscriptionSet")
	}
	return value, false, nil
}

func rocketSubscription(item map[string]any) map[string]any {
	if item == nil {
		return nil
	}
	result := s3Pick(item, "topic", "expressionType", "subVersion", "classFilterMode")
	if expression, ok := item["subString"].(string); ok {
		result["match_all"] = expression == "*"
	}
	return result
}

type rocketGroupLag struct {
	Group string `json:"group"`
	Diff  int64  `json:"diff_total"`
}

func rocketLag(object map[string]any, limit int) ([]any, bool) {
	list, _ := object["consumeStatsList"].([]any)
	rows := make([]rocketGroupLag, 0, len(list))
	for _, entry := range list {
		for group, value := range s3Map(entry) {
			stats, _ := value.([]any)
			var total int64
			for _, batch := range stats {
				for _, item := range s3Map(s3Map(batch)["offsetTable"]) {
					queue := s3Map(item)
					broker, brokerOK := queue["brokerOffset"].(json.Number)
					consumer, consumerOK := queue["consumerOffset"].(json.Number)
					if brokerOK && consumerOK {
						b, be := broker.Int64()
						c, ce := consumer.Int64()
						if be == nil && ce == nil && b >= c && c >= 0 && total <= (1<<63-1)-(b-c) {
							total += b - c
						}
					}
				}
			}
			rows = append(rows, rocketGroupLag{Group: group, Diff: total})
		}
	}
	slices.SortFunc(rows, func(a, b rocketGroupLag) int {
		return cmp.Or(cmp.Compare(b.Diff, a.Diff), strings.Compare(a.Group, b.Group))
	})
	result := make([]any, 0, min(len(rows), limit))
	for _, row := range rows[:min(len(rows), limit)] {
		result = append(result, map[string]any{"group": row.Group, "diff_total": row.Diff})
	}
	return result, len(rows) > limit
}
