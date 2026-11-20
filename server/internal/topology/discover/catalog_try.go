package discover

import (
	"encoding/json"
	"strings"

	filecatalog "picus/internal/catalog"
	"picus/internal/topology/catalog"
)

func init() {
	catalog.SetTry(tryRecognition)
}

type trialPort struct {
	Port     int    `json:"port"`
	Use      string `json:"use"`
	Declared bool   `json:"declared"`
}

type recognitionTrial struct {
	Role      string        `json:"role"`
	Family    string        `json:"family"`
	Subtype   string        `json:"subtype"`
	RoleName  string        `json:"role_name"`
	Identity  string        `json:"identity"`
	Score     int           `json:"score"`
	Hits      []catalog.Hit `json:"hits"`
	Others    []catalog.Hit `json:"others"`
	Ambiguous []string      `json:"ambiguous"`
	Ports     []trialPort   `json:"ports"`
}

func tryRecognition(c *catalog.Catalog, raw json.RawMessage) (any, error) {
	var in struct {
		Process   string            `json:"process"`
		MainClass string            `json:"main_class"`
		Image     string            `json:"image"`
		Ports     []int             `json:"ports"`
		Labels    map[string]string `json:"labels"`
	}
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			field := "process"
			if mismatch, ok := err.(*json.UnmarshalTypeError); ok && mismatch.Field != "" {
				field = mismatch.Field
			}
			return nil, &filecatalog.TryInputError{Field: field, Message: "组件识别输入格式不正确"}
		}
	}
	for _, value := range []struct{ field, text string }{
		{"process", in.Process}, {"main_class", in.MainClass}, {"image", in.Image},
	} {
		if len(value.text) > 512 {
			return nil, &filecatalog.TryInputError{Field: value.field, Message: "输入不能超过 512 字节"}
		}
	}
	if len(in.Labels) > 32 {
		return nil, &filecatalog.TryInputError{Field: "labels", Message: "标签不能超过 32 项"}
	}
	for key, value := range in.Labels {
		if len(key) > 512 || len(value) > 512 {
			return nil, &filecatalog.TryInputError{Field: "labels", Message: "标签名和标签值不能超过 512 字节"}
		}
	}
	if len(in.Ports) > 64 {
		return nil, &filecatalog.TryInputError{Field: "ports", Message: "端口不能超过 64 个"}
	}
	for _, port := range in.Ports {
		if port < 1 || port > 65535 {
			return nil, &filecatalog.TryInputError{Field: "ports", Message: "端口必须在 1 至 65535 之间"}
		}
	}
	process := in.Process
	if strings.TrimSpace(in.MainClass) != "" {
		process = in.MainClass
	}
	if strings.TrimSpace(process) == "" && strings.TrimSpace(in.Image) == "" && len(in.Labels) == 0 {
		return nil, &filecatalog.TryInputError{Field: "process", Message: "请至少填写进程名、主类、镜像或标签中的一项"}
	}

	rec, unknownRole := declaredComponent(c, in.Labels)
	if rec.Role == "" {
		rec = recognizeProcess(c, process, in.Image, in.Ports)
	}
	out := recognitionTrial{
		Role: rec.Role, Family: rec.Monitors, Subtype: rec.Subtype, Identity: rec.Identity, Score: rec.Score,
		Hits: []catalog.Hit{}, Others: []catalog.Hit{}, Ambiguous: []string{}, Ports: []trialPort{},
	}
	roleMissing := false
	if rec.Subtype != "" {
		out.Family = c.RoleFamily(rec.Subtype)
		var hasRoles bool
		out.RoleName, hasRoles = c.RoleDetails(rec.Subtype)
		roleMissing = hasRoles && out.Family == rec.Subtype
	}
	if rec.Identity == "label" && out.RoleName == "" && strings.TrimSpace(in.Labels["picus.role"]) != "" {
		unknownRole = true
	}
	otherFamily := false
	for _, hit := range c.Evidence(normProcess(process), in.Image, in.Ports, in.Labels) {
		if hit.Family == out.Family {
			out.Hits = append(out.Hits, hit)
		} else {
			out.Others = append(out.Others, hit)
			otherFamily = otherFamily || (hit.Field != "port" && c.Kind(hit.Family) == catalog.Middleware)
		}
	}
	if otherFamily {
		out.Ambiguous = append(out.Ambiguous, "family")
	}
	if roleMissing {
		out.Ambiguous = append(out.Ambiguous, "role")
	}
	if unknownRole {
		out.Ambiguous = append(out.Ambiguous, "label_role")
	}
	declared := c.ListeningPorts(rec.Subtype)
	for _, port := range in.Ports {
		item := trialPort{Port: port}
		for _, p := range declared {
			if p.Port == port {
				item.Use, item.Declared = p.Use, true
				break
			}
		}
		out.Ports = append(out.Ports, item)
	}
	return out, nil
}
