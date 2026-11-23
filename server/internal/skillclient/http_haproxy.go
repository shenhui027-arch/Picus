package skillclient

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"regexp"
	"strings"
)

var haProxyStatsColumns = strings.Fields(
	"pxname svname status addr scur smax slim qcur qmax rate rate_lim rate_max dreq ereq econ eresp wretr wredis " +
		"hrsp_4xx hrsp_5xx qtime ctime rtime ttime chkfail chkdown lastchg downtime check_status check_code check_desc agent_desc cookie")

func writeHAProxyCSV(out io.Writer, body []byte, limit int, cut bool) error {
	reader := csv.NewReader(bytes.NewReader(completeHTTPText(body, cut)))
	reader.FieldsPerRecord = -1 // 部分版本在 CSV 行末尾保留空字段。
	header, err := reader.Read()
	if err != nil {
		if cut {
			return httpByteCut(out)
		}
		return Errorf(KindProtocol, "invalid HAProxy stats CSV header")
	}
	if !strings.HasPrefix(header[0], "#") {
		return Errorf(KindProtocol, "invalid HAProxy stats CSV header")
	}
	header[0] = strings.TrimSpace(strings.TrimPrefix(header[0], "#"))
	index := make(map[string]int, len(header))
	for i, name := range header {
		index[name] = i
	}
	for _, name := range []string{"pxname", "svname", "status"} {
		if _, ok := index[name]; !ok {
			return Errorf(KindProtocol, "HAProxy stats CSV lacks %s", name)
		}
	}
	var columns []string
	for _, name := range haProxyStatsColumns {
		if _, ok := index[name]; ok {
			columns = append(columns, name)
		}
	}

	writer := csv.NewWriter(out)
	write := func(row []string) error {
		if err := writer.Write(row); err != nil {
			return err
		}
		writer.Flush()
		return writer.Error()
	}
	if err := write(columns); err != nil {
		return err
	}
	for n := 0; ; n++ {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if cut {
				break // 截断时不输出可能跨行的半条 CSV。
			}
			return Errorf(KindProtocol, "invalid HAProxy stats CSV row")
		}
		if n == limit {
			return truncateRows(out, limit)
		}
		row := make([]string, len(columns))
		for i, name := range columns {
			if j := index[name]; j < len(record) {
				row[i] = maskDiagnosticText(record[j])
				if name == "cookie" && record[j] != "" {
					row[i] = "***"
				}
			}
		}
		if err := write(row); err != nil {
			return err
		}
	}
	if cut {
		return httpByteCut(out)
	}
	return nil
}

// 只投影进程字段。scope 在服务端用于缩小响应，投影不依赖该名称一定不存在。
var haProxyProcessFields = regexp.MustCompile(
	`(?i)HAProxy version [0-9]+\.[0-9]+\.[0-9]+(?:-[a-z0-9]+)?(?:, released [0-9/]+)?` +
		`|\b(?:pid|nbthread|nbproc|process_num|memmax|ulimit-n|maxsock|maxconn|reached|current conns|conn rate)\s*(?:=|:)\s*(?:[0-9]+|unlimited)` +
		`|\buptime\s*=\s*(?:[0-9]+d\s*)?[0-9]+h\s*[0-9]+m\s*[0-9]+s` +
		`|\bRunning tasks:\s*[0-9]+/[0-9]+` +
		`|\bidle\s*=\s*[0-9]+\s*%`)

func writeHAProxyProcess(out io.Writer, body []byte, limit int, cut bool) error {
	text := htmlDiagnosticText(body)
	fields := haProxyProcessFields.FindAllString(text, -1)
	if len(fields) == 0 && !cut {
		return Errorf(KindProtocol, "HAProxy stats HTML has no process information")
	}
	if cut && len(fields) > 0 {
		// 最后一个值可能正好在截断边缘。
		fields = fields[:len(fields)-1]
	}
	return writeHTTPTextRows(out, fields, limit, cut)
}
