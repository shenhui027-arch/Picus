package main

import (
	"errors"

	"google.golang.org/protobuf/encoding/protowire"
)

// The Feishu long connection frame (proto2): Header{1 key, 2 value} and
// Frame{1 SeqID, 2 LogID, 3 service, 4 method, 5 headers, 6 payload_encoding, 7 payload_type, 8 payload, 9 LogIDNew}.
// The four required varint fields are always written, even when zero.

type pbHeader struct{ Key, Value string }

type pbFrame struct {
	SeqID, LogID    uint64
	Service, Method int32
	Headers         []pbHeader
	PayloadEncoding string
	PayloadType     string
	Payload         []byte
}

func (f *pbFrame) header(k string) string {
	for _, h := range f.Headers {
		if h.Key == k {
			return h.Value
		}
	}
	return ""
}

func (f *pbFrame) encode() []byte {
	var b []byte
	b = protowire.AppendTag(b, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, f.SeqID)
	b = protowire.AppendTag(b, 2, protowire.VarintType)
	b = protowire.AppendVarint(b, f.LogID)
	b = protowire.AppendTag(b, 3, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(int64(f.Service)))
	b = protowire.AppendTag(b, 4, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(int64(f.Method)))
	for _, h := range f.Headers {
		var hb []byte
		hb = protowire.AppendTag(hb, 1, protowire.BytesType)
		hb = protowire.AppendString(hb, h.Key)
		hb = protowire.AppendTag(hb, 2, protowire.BytesType)
		hb = protowire.AppendString(hb, h.Value)
		b = protowire.AppendTag(b, 5, protowire.BytesType)
		b = protowire.AppendBytes(b, hb)
	}
	if f.PayloadEncoding != "" {
		b = protowire.AppendTag(b, 6, protowire.BytesType)
		b = protowire.AppendString(b, f.PayloadEncoding)
	}
	if f.PayloadType != "" {
		b = protowire.AppendTag(b, 7, protowire.BytesType)
		b = protowire.AppendString(b, f.PayloadType)
	}
	if f.Payload != nil {
		b = protowire.AppendTag(b, 8, protowire.BytesType)
		b = protowire.AppendBytes(b, f.Payload)
	}
	return b
}

var errPB = errors.New("malformed protobuf frame")

func decodeFrame(b []byte) (*pbFrame, error) {
	f := &pbFrame{}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, errPB
		}
		b = b[n:]
		switch {
		case typ == protowire.VarintType && num >= 1 && num <= 4:
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return nil, errPB
			}
			b = b[n:]
			switch num {
			case 1:
				f.SeqID = v
			case 2:
				f.LogID = v
			case 3:
				f.Service = int32(v)
			case 4:
				f.Method = int32(v)
			}
		case typ == protowire.BytesType && num >= 5 && num <= 8:
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return nil, errPB
			}
			b = b[n:]
			switch num {
			case 5:
				h, err := decodeHeader(v)
				if err != nil {
					return nil, err
				}
				f.Headers = append(f.Headers, h)
			case 6:
				f.PayloadEncoding = string(v)
			case 7:
				f.PayloadType = string(v)
			case 8:
				f.Payload = append([]byte{}, v...)
			}
		default:
			n := protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return nil, errPB
			}
			b = b[n:]
		}
	}
	return f, nil
}

func decodeHeader(b []byte) (pbHeader, error) {
	var h pbHeader
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return h, errPB
		}
		b = b[n:]
		if typ == protowire.BytesType && (num == 1 || num == 2) {
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return h, errPB
			}
			b = b[n:]
			if num == 1 {
				h.Key = string(v)
			} else {
				h.Value = string(v)
			}
			continue
		}
		n = protowire.ConsumeFieldValue(num, typ, b)
		if n < 0 {
			return h, errPB
		}
		b = b[n:]
	}
	return h, nil
}
