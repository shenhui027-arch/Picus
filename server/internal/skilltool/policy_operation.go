package skilltool

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func checkDiagnostic(t Tool) *Violation {
	info, ok := LookupComponent(t.Component)
	if !ok || t.Diagnostic.Protocol != info.Protocol {
		return refuseRequest("request.protocol", "diagnostic.protocol", "诊断工具的协议与组件不符")
	}
	return nil
}

func checkOperationStructure(t Tool) *Violation {
	if t.Op.Name != t.Name || len(t.Op.Variants) == 0 {
		return refuseRequest("request.protocol", "op", "操作名必须与工具名一致，且至少需要一个变体")
	}
	info, ok := LookupComponent(t.Component)
	for i, variant := range t.Op.Variants {
		base := fmt.Sprintf("op.variants[%d]", i)
		if err := CheckVersions(variant.Versions); err != nil {
			return refuseRequest("request.protocol", base+".versions", err.Error())
		}
		for key, value := range variant.When {
			if !slices.Contains(info.Traits[key], value) {
				return refuseRequest("request.protocol", base+".when."+key, "该组件没有登记这个特征或取值")
			}
		}
		if !ok || !matchesRequestField(info.Protocol, variant.Request.field()) {
			return refuseRequest("request.protocol", base+".request", "请求必须且只能填写与组件协议匹配的字段")
		}
	}
	return nil
}

func checkOperation(t Tool, params map[string]Param) *Violation {
	if v := checkOperationStructure(t); v != nil {
		return v
	}
	if v := checkPrechecks(t.Component, "op", t.Op.Requires); v != nil {
		return v
	}
	for i, variant := range t.Op.Variants {
		base := fmt.Sprintf("op.variants[%d]", i)
		if v := checkPrechecks(t.Component, base, variant.Requires); v != nil {
			return v
		}
		if v := checkOperationVariant(t.Component, variant.Request, params); v != nil {
			v.Field = base + "." + v.Field
			return v
		}
	}
	return nil
}

func checkPrechecks(component, base string, checks []Precheck) *Violation {
	for i, check := range checks {
		field := fmt.Sprintf("%s.requires[%d]", base, i)
		if strings.TrimSpace(check.Message) == "" {
			return refuseRequest("request.protocol", field+".message", "前置检查须填写提示")
		}
		if _, err := regexp.Compile(check.Expect); err != nil {
			return refuseRequest("request.protocol", field+".expect", "前置检查正则无效")
		}
		_, err := mapRequest(check.Request, func(_, value string) (string, error) {
			if strings.Contains(value, "{{") {
				return "", fmt.Errorf("前置检查须使用固定请求")
			}
			return value, nil
		})
		if err != nil {
			return refuseRequest("request.protocol", field, err.Error())
		}
		if v := CheckRequest(component, check.Request); v != nil {
			v.Field = field + "." + v.Field
			return v
		}
	}
	return nil
}

func checkOperationVariant(component string, r Request, params map[string]Param) *Violation {
	var names []string
	choices := make(map[string][]string)
	variants := 1
	_, err := mapRequest(r, func(field, template string) (string, error) {
		for _, match := range placeholderPattern.FindAllStringSubmatch(template, -1) {
			name := match[1]
			param := params[name]
			if match[0] != template && param.Type != TypeInt && param.Type != TypeEnum &&
				!(httpStringPathParameter(param, field, template, match[0])) {
				return "", fmt.Errorf("内嵌占位符必须是整数或枚举")
			}
			var values []string
			switch param.Type {
			case TypeInt:
				values = []string{strconv.Itoa(param.Min)}
				if param.Min != param.Max {
					values = append(values, strconv.Itoa(param.Max))
				}
			case TypeEnum:
				values = param.Values
			case TypeBool:
				values = []string{"false", "true"}
			case TypeString:
				sample, ok := operationStringSample(param, field)
				if !ok {
					return "", fmt.Errorf("该位置需要固定值、整数或枚举，或使用请求字段规定的字符串格式")
				}
				values = []string{sample}
			default:
				return "", fmt.Errorf("请求使用了未声明或不允许的占位符")
			}
			if _, seen := choices[name]; seen {
				continue
			}
			if !param.Required && param.Default == "" {
				if match[0] != template {
					return "", fmt.Errorf("内嵌占位符必须必填或提供默认值")
				}
				values = append(append([]string(nil), values...), "")
			}
			if len(values) == 0 || len(values) > maxSQLVariants/variants {
				return "", fmt.Errorf("请求的参数组合过多或没有可用取值")
			}
			variants *= len(values)
			choices[name] = values
			names = append(names, name)
		}
		return template, nil
	})
	if err != nil {
		return refuseRequest("request.protocol", r.field(), err.Error())
	}
	values := make(map[string]string, len(names))
	var expand func(int) *Violation
	expand = func(i int) *Violation {
		if i == len(names) {
			rendered, err := RenderRequest(component, r, values)
			if err != nil {
				return refuseRequest("request.protocol", r.field(), err.Error())
			}
			if v := CheckOperationRequest(component, rendered); v != nil {
				return v
			}
			return nil
		}
		for _, choice := range choices[names[i]] {
			values[names[i]] = choice
			if v := expand(i + 1); v != nil {
				return v
			}
		}
		return nil
	}
	return expand(0)
}

func operationStringSample(param Param, field string) (string, bool) {
	if name, ok := strings.CutPrefix(field, "rocketmq.ext_fields."); ok {
		return rocketFieldSample(name, param.Pattern)
	}
	switch field {
	case "http.path":
		return httpPathSample(param.Pattern)
	case "http.query.s":
		return "picus", param.Pattern == orchestratorSearch
	case "http.query.name":
		return "picus", param.Pattern == rabbitQueueFilter || param.Pattern == defaultHTTPQueryValue
	case "http.query.scope":
		return "picus", param.Pattern == httpIdentifier
	case "http.query.scrapePool":
		return "picus", param.Pattern == scrapePoolName
	case "http.query.query":
		switch param.Pattern {
		case promQLPattern:
			return "up", true
		case logSelector:
			return `{job="picus"}`, true
		}
		return "picus", param.Pattern == defaultHTTPQueryValue
	case "http.query.serviceName", "http.query.groupName", "http.query.serviceNameParam", "http.query.groupNameParam", "http.query.clusters", "http.query.clusterName":
		return "picus", param.Pattern == nacosName
	case "http.query.namespaceId":
		return "picus", param.Pattern == nacosNamespace
	case "http.query.includedNames":
		return "ds_alert_pending", param.Pattern == dolphinNames
	case "http.query.startDate", "http.query.endDate":
		return "2026-01-01 00:00:00", param.Pattern == dolphinDate
	case "sql.database":
		return "picus", param.Pattern == databaseNamePattern
	case "kafka.params.group", "kafka.params.topic":
		name := strings.TrimPrefix(field, "kafka.params.")
		return "picus", param.Pattern == kafkaParams[name] ||
			name == "topic" && param.Pattern == kafkaTopic ||
			name == "group" && param.Pattern == kafkaGroup
	case "kafka.params.broker":
		return "1", param.Pattern == kafkaBroker || param.Pattern == kafkaParams["broker"]
	case "kafka.params.internal", "kafka.params.members", "kafka.params.verbose":
		return "false", param.Pattern == kafkaParams[strings.TrimPrefix(field, "kafka.params.")]
	case "kafka.params.view":
		return "status", param.Pattern == kafkaParams["view"]
	default:
		return "picus", strings.HasPrefix(field, "http.query.") && param.Pattern == defaultHTTPQueryValue
	}
}

func fixedDiagnosticParams(t Tool) bool {
	return reflect.DeepEqual(t.Params, DiagnosticParams(t.Diagnostic.Protocol, t.Component))
}
