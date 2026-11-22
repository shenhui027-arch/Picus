package skillclient

import (
	"bytes"
	"encoding/binary"
	"io"
	"regexp"
	"strconv"
	"strings"

	"picus/internal/redact"
	"picus/internal/skilltool"
)

func writeDockerHTTP(out io.Writer, request *skilltool.HTTPRequest, body []byte, limit int, cut bool) error {
	path := request.Path
	switch {
	case path == "/containers/json":
		return writeProjectedJSONArray(out, body, limit, cut, projectDockerContainer)
	case strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/logs"):
		tail, _ := strconv.Atoi(request.Query["tail"])
		return writeHTTPTextRows(out, dockerLogLines(body, cut), min(limit, tail), cut)
	case path == "/events":
		rows := strings.Split(string(completeHTTPText(body, cut)), "\n")
		count := 0
		for _, row := range rows {
			if strings.TrimSpace(row) == "" {
				continue
			}
			if count == limit {
				return truncateRows(out, limit)
			}
			var event map[string]any
			if !decodeHTTPJSON([]byte(row), &event) {
				return Errorf(KindProtocol, "invalid Docker event")
			}
			if err := writeHTTPBodyValue(out, projectDockerEvent(event)); err != nil {
				return err
			}
			count++
		}
		if cut {
			return httpByteCut(out)
		}
		return nil
	case path == "/images/json":
		return writeProjectedJSONArray(out, body, limit, cut, projectDockerImage)
	case path == "/networks":
		return writeProjectedJSONArray(out, body, limit, cut, projectDockerNetwork)
	case path == "/_ping", path == "/version",
		strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/changes"):
		return writeHTTPBody(out, body, limit, cut)
	}
	if cut {
		return httpByteCut(out)
	}
	var object map[string]any
	if !decodeHTTPJSON(body, &object) || object == nil {
		return Errorf(KindProtocol, "invalid Docker response")
	}
	var result any = object
	switch {
	case strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/json"):
		result = projectDockerInspect(object)
	case strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/top"):
		result = projectDockerTop(object, limit, out)
	case strings.HasPrefix(path, "/networks/"):
		result = projectDockerNetwork(object)
	case path == "/info":
		for _, key := range []string{"HttpProxy", "HttpsProxy", "NoProxy"} {
			if value, ok := object[key].(string); ok {
				object[key] = dockerProxyUserinfo.ReplaceAllString(value, "$1***@")
			}
		}
		result = maskObservabilityJSON(object, true)
	case path == "/volumes", path == "/system/df":
		for _, list := range []string{"Volumes", "Containers", "Images", "BuildCache"} {
			items, ok := object[list].([]any)
			if !ok {
				continue
			}
			if len(items) > limit {
				markTruncated(out)
				items = items[:limit]
			}
			for i, item := range items {
				record, _ := item.(map[string]any)
				switch list {
				case "Volumes":
					items[i] = selectJSONFields(record, "Name", "Driver", "CreatedAt", "Mountpoint", "Scope", "UsageData")
				case "Containers":
					items[i] = projectDockerContainer(record)
				case "Images":
					items[i] = projectDockerImage(record)
				case "BuildCache":
					items[i] = selectJSONFields(record, "ID", "Type", "Size", "InUse", "Shared", "UsageCount", "CreatedAt", "LastUsedAt")
				}
			}
			object[list] = items
		}
		result = maskObservabilityJSON(object, true)
	default:
		result = maskObservabilityJSON(object, true)
	}
	return writeHTTPBodyValue(out, result)
}

var dockerProxyUserinfo = regexp.MustCompile("(^|[, \\t])[^\\s,/@]+@")

func projectDockerInspect(object map[string]any) map[string]any {
	result := selectJSONFields(object, "State", "RestartCount", "Name", "Image", "Created", "Platform", "Driver")
	if host, ok := object["HostConfig"].(map[string]any); ok {
		result["HostConfig"] = selectJSONFields(host, "RestartPolicy", "Memory", "MemoryReservation", "NanoCpus",
			"CpuShares", "CpuQuota", "PidsLimit", "OomKillDisable", "NetworkMode", "Privileged", "ReadonlyRootfs")
	}
	if config, ok := object["Config"].(map[string]any); ok {
		result["Config"] = selectJSONFields(config, "Image", "User", "Hostname", "ExposedPorts")
	}
	if mounts, ok := object["Mounts"].([]any); ok {
		result["Mounts"] = projectDockerItems(mounts, func(mount map[string]any) map[string]any {
			return selectJSONFields(mount, "Type", "Destination", "RW")
		})
	}
	if settings, ok := object["NetworkSettings"].(map[string]any); ok {
		if networks, ok := settings["Networks"].(map[string]any); ok {
			for name, item := range networks {
				network, _ := item.(map[string]any)
				networks[name] = selectJSONFields(network, "IPAddress", "Gateway", "Aliases")
			}
			result["NetworkSettings"] = map[string]any{"Networks": networks}
		}
	}
	return result
}

func projectDockerContainer(object map[string]any) map[string]any {
	result := selectJSONFields(object, "Id", "Names", "Image", "State", "Status", "Created", "Ports")
	if config, ok := object["HostConfig"].(map[string]any); ok {
		result["HostConfig"] = selectJSONFields(config, "NetworkMode")
	}
	return result
}

func projectDockerImage(object map[string]any) map[string]any {
	return selectJSONFields(object, "Id", "ParentId", "RepoTags", "RepoDigests", "Created", "Size", "SharedSize", "VirtualSize", "Containers")
}

func projectDockerNetwork(object map[string]any) map[string]any {
	return selectJSONFields(object, "Name", "Id", "Created", "Scope", "Driver", "EnableIPv4", "EnableIPv6",
		"IPAM", "Internal", "Attachable", "Ingress", "Containers")
}

func projectDockerItems(items []any, project func(map[string]any) map[string]any) []any {
	for i, item := range items {
		object, _ := item.(map[string]any)
		items[i] = project(object)
	}
	return items
}

func projectDockerEvent(event map[string]any) map[string]any {
	result := selectJSONFields(event, "Type", "Action", "scope", "time", "timeNano", "status", "id", "from")
	if actor, ok := event["Actor"].(map[string]any); ok {
		data := selectJSONFields(actor, "ID")
		if attrs, ok := actor["Attributes"].(map[string]any); ok {
			data["Attributes"] = selectJSONFields(attrs, "name", "image", "container", "exitCode", "signal")
		}
		result["Actor"] = data
	}
	return result
}

func projectDockerTop(object map[string]any, limit int, out io.Writer) map[string]any {
	result := selectJSONFields(object, "Titles")
	if processes, ok := object["Processes"].([]any); ok {
		if len(processes) > limit {
			markTruncated(out)
			processes = processes[:limit]
		}
		for _, process := range processes {
			cells, _ := process.([]any)
			for i, cell := range cells {
				if line, ok := cell.(string); ok {
					cells[i], _ = redact.String(maskDiagnosticText(line))
				}
			}
		}
		result["Processes"] = processes
	}
	return result
}

func dockerLogLines(body []byte, cut bool) []string {
	framed := len(body) >= 4 && (body[0] == 1 || body[0] == 2) && bytes.Equal(body[1:4], []byte{0, 0, 0})
	var pending [2][]byte
	var rows []string
	appendPayload := func(stream int, payload []byte) {
		data := append(pending[stream], payload...)
		for {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				break
			}
			rows = append(rows, dockerLogLine(data[:i]))
			data = data[i+1:]
		}
		pending[stream] = data
	}
	if framed {
		for len(body) >= 8 {
			stream := body[0]
			if (stream != 1 && stream != 2) || !bytes.Equal(body[1:4], []byte{0, 0, 0}) {
				break
			}
			size := int64(binary.BigEndian.Uint32(body[4:8]))
			body = body[8:]
			if size > int64(len(body)) {
				appendPayload(int(stream-1), body)
				cut = true
				break
			}
			appendPayload(int(stream-1), body[:int(size)])
			body = body[int(size):]
		}
	} else {
		appendPayload(0, body)
	}
	if !cut {
		for _, line := range pending {
			if len(line) != 0 {
				rows = append(rows, dockerLogLine(line))
			}
		}
	}
	return rows
}

func dockerLogLine(line []byte) string {
	text := maskDiagnosticText(strings.TrimSuffix(string(line), "\r"))
	runes := []rune(text)
	return string(runes[:min(len(runes), 500)])
}
