package imbot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protowire"
)

type connFeishuHeader struct{ key, value string }

type connFeishuFrame struct {
	seq, log        uint64
	service, method int32
	headers         []connFeishuHeader
	encoding        string
	payloadType     string
	payload         []byte
	logNew          string
}

func (f connFeishuFrame) header(key string) string {
	for i := len(f.headers) - 1; i >= 0; i-- {
		if f.headers[i].key == key {
			return f.headers[i].value
		}
	}
	return ""
}

func connProtoVarint(data []byte, field protowire.Number, value uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(data, field, protowire.VarintType), value)
}

func connProtoBytes(data []byte, field protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(data, field, protowire.BytesType), value)
}

func (f connFeishuFrame) marshal() []byte {
	// Proto2 requires these four fields even when their values are zero.
	data := connProtoVarint(nil, 1, f.seq)
	data = connProtoVarint(data, 2, f.log)
	data = connProtoVarint(data, 3, uint64(int64(f.service)))
	data = connProtoVarint(data, 4, uint64(int64(f.method)))
	for _, h := range f.headers {
		header := connProtoBytes(nil, 1, []byte(h.key))
		header = connProtoBytes(header, 2, []byte(h.value))
		data = connProtoBytes(data, 5, header)
	}
	if f.encoding != "" {
		data = connProtoBytes(data, 6, []byte(f.encoding))
	}
	if f.payloadType != "" {
		data = connProtoBytes(data, 7, []byte(f.payloadType))
	}
	if f.payload != nil {
		data = connProtoBytes(data, 8, f.payload)
	}
	if f.logNew != "" {
		data = connProtoBytes(data, 9, []byte(f.logNew))
	}
	return data
}

func connParseFeishuHeader(data []byte) (connFeishuHeader, error) {
	var h connFeishuHeader
	mask := 0
	for len(data) > 0 {
		number, kind, n := protowire.ConsumeTag(data)
		if n < 0 {
			return h, failure(reasonProtocol, "")
		}
		data = data[n:]
		if number == 1 || number == 2 {
			if kind != protowire.BytesType {
				return h, failure(reasonProtocol, "")
			}
			value, n := protowire.ConsumeBytes(data)
			if n < 0 {
				return h, failure(reasonProtocol, "")
			}
			if number == 1 {
				h.key, mask = string(value), mask|1
			} else {
				h.value, mask = string(value), mask|2
			}
			data = data[n:]
			continue
		}
		n = protowire.ConsumeFieldValue(number, kind, data)
		if n < 0 {
			return h, failure(reasonProtocol, "")
		}
		data = data[n:]
	}
	if mask != 3 {
		return h, failure(reasonProtocol, "")
	}
	return h, nil
}

func connParseFeishuFrame(data []byte) (connFeishuFrame, error) {
	var f connFeishuFrame
	mask := 0
	for len(data) > 0 {
		number, kind, n := protowire.ConsumeTag(data)
		if n < 0 {
			return f, failure(reasonProtocol, "")
		}
		data = data[n:]
		switch {
		case number >= 1 && number <= 4:
			if kind != protowire.VarintType {
				return f, failure(reasonProtocol, "")
			}
			value, n := protowire.ConsumeVarint(data)
			if n < 0 {
				return f, failure(reasonProtocol, "")
			}
			switch number {
			case 1:
				f.seq = value
			case 2:
				f.log = value
			case 3:
				f.service = int32(value)
			case 4:
				f.method = int32(value)
			}
			mask |= 1 << (number - 1)
			data = data[n:]
		case number >= 5 && number <= 9:
			if kind != protowire.BytesType {
				return f, failure(reasonProtocol, "")
			}
			value, n := protowire.ConsumeBytes(data)
			if n < 0 {
				return f, failure(reasonProtocol, "")
			}
			switch number {
			case 5:
				h, err := connParseFeishuHeader(value)
				if err != nil {
					return f, err
				}
				f.headers = append(f.headers, h)
			case 6:
				f.encoding = string(value)
			case 7:
				f.payloadType = string(value)
			case 8:
				f.payload = value
			case 9:
				f.logNew = string(value)
			}
			data = data[n:]
		default:
			n := protowire.ConsumeFieldValue(number, kind, data)
			if n < 0 {
				return f, failure(reasonProtocol, "")
			}
			data = data[n:]
		}
	}
	if mask != 15 {
		return f, failure(reasonProtocol, "")
	}
	return f, nil
}

type connFeishuParts struct {
	parts   [][]byte
	present []bool
	count   int
	bytes   int
	expires time.Time
}

func connFeishuJoin(frame connFeishuFrame, pending map[string]*connFeishuParts) ([]byte, bool, error) {
	now := time.Now()
	stored := 0
	for id, parts := range pending {
		if now.After(parts.expires) {
			delete(pending, id)
		} else {
			stored += parts.bytes
		}
	}
	sum, seq := 1, 0
	var err error
	if value := frame.header("sum"); value != "" {
		sum, err = strconv.Atoi(value)
		if err != nil {
			return nil, false, failure(reasonProtocol, "")
		}
	}
	if value := frame.header("seq"); value != "" {
		seq, err = strconv.Atoi(value)
		if err != nil {
			return nil, false, failure(reasonProtocol, "")
		}
	}
	if sum < 1 || sum > 256 || seq < 0 || seq >= sum {
		return nil, false, failure(reasonProtocol, "")
	}
	if sum == 1 {
		return frame.payload, true, nil
	}
	id := frame.header("message_id")
	if id == "" {
		return nil, false, failure(reasonProtocol, "")
	}
	parts := pending[id]
	if parts == nil {
		if len(pending) >= 64 {
			return nil, false, failure(reasonProtocol, "")
		}
		parts = &connFeishuParts{parts: make([][]byte, sum), present: make([]bool, sum)}
		pending[id] = parts
	}
	if len(parts.parts) != sum || parts.bytes-len(parts.parts[seq])+len(frame.payload) > connBodyLimit || stored+len(frame.payload) > 4*connBodyLimit {
		delete(pending, id)
		return nil, false, failure(reasonProtocol, "")
	}
	if !parts.present[seq] {
		parts.present[seq] = true
		parts.count++
	}
	parts.bytes += len(frame.payload) - len(parts.parts[seq])
	parts.parts[seq] = append([]byte(nil), frame.payload...)
	parts.expires = now.Add(5 * time.Second)
	if parts.count != sum {
		return nil, false, nil
	}
	payload := make([]byte, 0, parts.bytes)
	for _, part := range parts.parts {
		payload = append(payload, part...)
	}
	delete(pending, id)
	return payload, true, nil
}

func connFeishuWrite(ctx context.Context, ws *websocket.Conn, frame connFeishuFrame) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if ws.Write(ctx, websocket.MessageBinary, frame.marshal()) != nil {
		return failure(reasonUnreachable, "")
	}
	return nil
}

func (f *feishu) run(ctx context.Context, h handler, up func()) error {
	if f.cfg.AppID == "" || f.cfg.AppSecret == "" {
		return failure(reasonIncomplete, "")
	}
	f.loadBot(ctx)
	address, err := connURL(f.cfg.BaseURL, "https://open.feishu.cn", "/callback/ws/endpoint", nil)
	if err != nil {
		return err
	}
	body, _, err := connCall(ctx, f.client, http.MethodPost, address, http.Header{"Locale": {"zh"}}, map[string]string{"AppID": f.cfg.AppID, "AppSecret": f.cfg.AppSecret})
	if err != nil {
		return err
	}
	var response struct {
		connFeishuResponse
		Data struct {
			URL          string `json:"URL"`
			ClientConfig struct {
				PingInterval int `json:"PingInterval"`
			} `json:"ClientConfig"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &response) != nil || response.Code == nil {
		return failure(reasonProtocol, "")
	}
	if *response.Code != 0 {
		reason := reasonAuth
		switch *response.Code {
		case 1, 1000040343, 1000040350:
			reason = reasonRejected
		}
		return connFailure(f.cfg, reason, strconv.Itoa(*response.Code), response.Msg, response.Data.URL)
	}
	endpoint, err := url.Parse(response.Data.URL)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "ws" && endpoint.Scheme != "wss") {
		return failure(reasonProtocol, "")
	}
	var service int64
	if value := endpoint.Query().Get("service_id"); value != "" {
		service, err = strconv.ParseInt(value, 10, 32)
		if err != nil {
			return failure(reasonProtocol, "")
		}
	}
	interval := response.Data.ClientConfig.PingInterval
	if interval <= 0 || interval > 86400 {
		interval = 120
	}
	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	client := connClient(f.client)
	// The handshake has its own deadline; an HTTP timeout must not end the upgraded stream.
	client.Timeout = 0
	ws, handshake, err := websocket.Dial(dialCtx, endpoint.String(), &websocket.DialOptions{HTTPClient: client})
	dialCancel()
	if err != nil {
		if handshake == nil {
			return failure(reasonUnreachable, "")
		}
		status := handshake.Header.Get("Handshake-Status")
		if status == "" {
			status = strconv.Itoa(handshake.StatusCode)
		}
		code := handshake.Header.Get("Handshake-Autherrcode")
		reason := reasonRejected
		if (status == "514" || status == "403" || status == "401") && code != "1000040350" {
			reason = reasonAuth
		}
		return connFailure(f.cfg, reason, status+" "+code, handshake.Header.Get("Handshake-Msg"), response.Data.URL,
			endpoint.Query().Get("ticket"), endpoint.Query().Get("device_id"))
	}
	ws.SetReadLimit(connBodyLimit)
	ctx, cancel := context.WithCancel(ctx)
	var pingSeconds atomic.Int64
	pingSeconds.Store(int64(interval))
	resetPing := make(chan struct{}, 1)
	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		ping := connFeishuFrame{service: int32(service), headers: []connFeishuHeader{{"type", "ping"}}}
		if connFeishuWrite(ctx, ws, ping) != nil {
			cancel()
			ws.CloseNow()
			return
		}
		timer := time.NewTimer(time.Duration(pingSeconds.Load()) * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-resetPing:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-timer.C:
				if connFeishuWrite(ctx, ws, ping) != nil {
					cancel()
					ws.CloseNow()
					return
				}
			}
			timer.Reset(time.Duration(pingSeconds.Load()) * time.Second)
		}
	}()
	defer func() {
		cancel()
		ws.CloseNow()
		<-pingDone
	}()
	if up != nil {
		up()
	}
	pending := make(map[string]*connFeishuParts)
	for {
		readCtx, readCancel := context.WithTimeout(ctx, time.Duration(2*pingSeconds.Load()+5)*time.Second)
		kind, data, err := ws.Read(readCtx)
		readCancel()
		if err != nil {
			return failure(reasonUnreachable, "")
		}
		if kind != websocket.MessageBinary {
			continue
		}
		frame, err := connParseFeishuFrame(data)
		if err != nil {
			return err
		}
		if frame.method == 0 {
			if frame.header("type") == "pong" && len(frame.payload) > 0 {
				var cfg struct{ PingInterval int }
				if json.Unmarshal(frame.payload, &cfg) == nil && cfg.PingInterval > 0 && cfg.PingInterval <= 86400 {
					pingSeconds.Store(int64(cfg.PingInterval))
					select {
					case resetPing <- struct{}{}:
					default:
					}
				}
			}
			continue
		}
		if frame.method != 1 {
			continue
		}
		payload, complete, err := connFeishuJoin(frame, pending)
		if err != nil {
			return err
		}
		if !complete {
			continue
		}
		started := time.Now()
		var result []byte
		if frame.header("type") == "event" {
			eventCtx, eventCancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			response, _ := f.event(eventCtx, payload, h)
			eventCancel()
			if response != nil {
				result, _ = json.Marshal(response)
			}
		}
		frame.headers = append(frame.headers, connFeishuHeader{"biz_rt", strconv.FormatInt(time.Since(started).Milliseconds(), 10)})
		frame.payload, _ = json.Marshal(struct {
			Code    int               `json:"code"`
			Headers map[string]string `json:"headers"`
			Data    []byte            `json:"data,omitempty"`
		}{Code: 200, Data: result})
		// For fragments the last-arriving frame is the ACK template; this needs live verification.
		if err := connFeishuWrite(ctx, ws, frame); err != nil {
			return err
		}
	}
}
