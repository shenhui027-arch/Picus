package skillclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"

	"picus/internal/skilltool"
)

func TestS3MongoCommandAndProjection(t *testing.T) {
	r := &skilltool.MongoDBRequest{Command: "currentOp", Seconds: "7"}
	cmd := mongoCommand(r, 20, false)
	wire, err := bson.MarshalExtJSON(cmd, false, false)
	if err != nil || !strings.HasPrefix(string(wire), "{\"aggregate\":1,") ||
		!bytes.Contains(wire, []byte("\"$limit\":20")) || !bytes.Contains(wire, []byte("\"$gte\":7")) ||
		bytes.Contains(wire, []byte("\"command\"")) {
		t.Fatalf("currentOp 的请求形状错误：%s %v", wire, err)
	}
	data := map[string]any{"cursor": map[string]any{"firstBatch": []any{
		map[string]any{"opid": 8, "command": map[string]any{"filter": "it-sensitive-document"}, "query": "it-private"},
	}}}
	out, err := json.Marshal(mongoProjection(r, data))
	if err != nil || string(out) != "[{\"opid\":8}]" {
		t.Fatalf("currentOp 投影错误：%s %v", out, err)
	}
}

func TestS3GatewayBody(t *testing.T) {
	for _, r := range []struct {
		path, method, body string
	}{
		{"/health", "GET", ""},
		{"/v3/maintenance/status", "POST", "{}"},
		{"/v3/maintenance/alarm", "POST", "{\"action\":\"GET\"}"},
	} {
		request := &skilltool.EtcdRequest{Method: r.method, Path: r.path}
		if got := skilltool.EtcdGatewayBody(request); got != r.body {
			t.Errorf("%s 的请求体为 %q", r.path, got)
		}
	}
}

func TestS3OracleConnectorConfiguresGuard(t *testing.T) {
	address := "127.0.0.1:1521"
	driver := s3SQLDriver{protocol: skilltool.ProtocolOracle}
	db, err := driver.open(context.Background(), &Target{
		Endpoints: []string{address}, Database: "FREEPDB1", Username: "picus_fixture",
		Dialer: NewDialer([]string{address}, 0, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
}

func TestS3RocketMQFraming(t *testing.T) {
	r := &skilltool.RocketMQRequest{Code: "14", ExtFields: map[string]string{"topic": "it-orders", "consumerGroup": "it-group", "queueId": "1"}}
	frame := rocketRequestFrame(r)
	var decoded rocketHeader
	if int(binary.BigEndian.Uint32(frame)) != len(frame)-4 ||
		int(binary.BigEndian.Uint32(frame[4:])) != len(frame)-8 ||
		json.Unmarshal(frame[8:], &decoded) != nil || decoded.Code != 14 || decoded.Flag != 0 ||
		decoded.Version != 475 || decoded.Ext["setZeroIfNotFound"] != "false" {
		t.Fatalf("RocketMQ 请求帧错误：%+v", decoded)
	}

	bin := make([]byte, 21)
	binary.BigEndian.PutUint16(bin[3:], 475)
	binary.BigEndian.PutUint32(bin[5:], 1)
	binary.BigEndian.PutUint32(bin[9:], 1)
	response := func(size uint32) []byte {
		data := binary.BigEndian.AppendUint32(nil, 4+uint32(len(bin))+size)
		data = binary.BigEndian.AppendUint32(data, 1<<24|uint32(len(bin)))
		return append(data, bin...)
	}
	header, body, cut, err := rocketReadFrame(bytes.NewReader(append(response(2), '{', '}')))
	if err != nil || cut || header.Version != 475 || string(body) != "{}" {
		t.Fatalf("RocketMQ 二进制响应错误：%+v %s %v %v", header, body, cut, err)
	}
	_, body, cut, err = rocketReadFrame(bytes.NewReader(response(rocketBodyLimit + 1)))
	if err != nil || !cut || len(body) != 0 {
		t.Fatalf("帧未按长度提前截断：%v %v", cut, err)
	}
}

func TestS3RocketJSONAndRedaction(t *testing.T) {
	body := []byte("{\"members\":{0:\"it-node\"},\"offsetTable\":{{\"topic\":\"it-orders\",\"brokerName\":\"it-node\",\"queueId\":0}:{\"maxOffset\":9007199254740993}},\"accessKey\":\"it-private\"}")
	value, err := decodeRocketJSON(body)
	if err != nil {
		t.Fatal(err)
	}
	target := &Target{}
	target.AddSecret("it-node")
	var out bytes.Buffer
	if err := writeS3JSON(&out, target, value, 200); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); strings.Contains(text, "it-private") || strings.Contains(text, "it-node") ||
		!strings.Contains(text, "9007199254740993") {
		t.Fatalf("输出未遮蔽或丢失整数精度：%s", text)
	}
	if got := s3SQLCell(target, "statement_text", "SELECT it-private FROM orders"); got != "***" {
		t.Fatalf("SQL 文本未遮蔽：%s", got)
	}
	if got := s3SQLCell(target, "message_text", "ORA-01653: it-private"); got != "ORA-01653" {
		t.Fatalf("Oracle 告警未投影为错误编号：%s", got)
	}
}
