package skillclient

import (
	"encoding/json"
	"fmt"
	"strings"
)

// fastjson 会原样输出对象键和裸数字键。按结构读取这些键，只把键转换成标准 JSON。
func decodeRocketJSON(data []byte) (any, error) {
	if json.Valid(data) {
		return s3JSON(data)
	}
	p := rocketJSONParser{data: data}
	normalized, err := p.value(0)
	if err != nil || p.peek() != 0 || p.pos != len(p.data) {
		return nil, Errorf(KindProtocol, "RocketMQ 响应 JSON 格式无效（位置 %d）", p.pos)
	}
	return s3JSON([]byte(normalized))
}

type rocketJSONParser struct {
	data []byte
	pos  int
}

func (p *rocketJSONParser) peek() byte {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\n', '\r', '\t':
			p.pos++
		default:
			return p.data[p.pos]
		}
	}
	return 0
}

func (p *rocketJSONParser) value(depth int) (string, error) {
	if depth > 64 {
		return "", fmt.Errorf("JSON 嵌套过深")
	}
	start := p.peek()
	if start == '"' {
		from := p.pos
		p.pos++
		for p.pos < len(p.data) {
			c := p.data[p.pos]
			p.pos++
			if c == '"' {
				return string(p.data[from:p.pos]), nil
			}
			if c == '\\' && p.pos < len(p.data) {
				p.pos++
			}
		}
		return "", fmt.Errorf("JSON 字符串未结束")
	}
	if start != '{' && start != '[' {
		from := p.pos
		for p.pos < len(p.data) && !strings.ContainsRune(",:]} \n\r\t", rune(p.data[p.pos])) {
			p.pos++
		}
		if from == p.pos {
			return "", fmt.Errorf("缺少 JSON 值")
		}
		return string(p.data[from:p.pos]), nil
	}
	close := byte('}')
	if start == '[' {
		close = ']'
	}
	var out strings.Builder
	out.WriteByte(start)
	p.pos++
	if p.peek() == close {
		p.pos++
		out.WriteByte(close)
		return out.String(), nil
	}
	for {
		if start == '{' {
			keyType := p.peek()
			key, err := p.value(depth + 1)
			if err != nil || p.peek() != ':' {
				return "", fmt.Errorf("缺少 JSON 对象键")
			}
			switch {
			case keyType == '"':
			case keyType == '{':
				var fields map[string]json.RawMessage
				if json.Unmarshal([]byte(key), &fields) != nil || fields["topic"] == nil ||
					fields["brokerName"] == nil || fields["queueId"] == nil || len(fields) != 3 {
					return "", fmt.Errorf("RocketMQ 队列键无效")
				}
				quoted, _ := json.Marshal(key)
				key = string(quoted)
			case keyType >= '0' && keyType <= '9':
				for _, digit := range key {
					if digit < '0' || digit > '9' {
						return "", fmt.Errorf("RocketMQ 数字键无效")
					}
				}
				key = "\"" + key + "\""
			default:
				return "", fmt.Errorf("未知的 RocketMQ JSON 键")
			}
			out.WriteString(key)
			out.WriteByte(':')
			p.pos++
		}
		value, err := p.value(depth + 1)
		if err != nil {
			return "", err
		}
		out.WriteString(value)
		separator := p.peek()
		if separator != close && separator != ',' {
			return "", fmt.Errorf("JSON 集合缺少分隔符")
		}
		p.pos++
		out.WriteByte(separator)
		if separator == close {
			return out.String(), nil
		}
	}
}
