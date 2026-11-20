package snmpprofiles

import (
	"cmp"
	"encoding/json"
	"strings"
	"time"

	"picus/internal/catalog"
	"picus/internal/edgeproto/snmpprofile"
)

type profileCandidate struct {
	Profile      string `json:"profile"`
	OIDPrefix    string `json:"oid_prefix"`
	DescrKeyword string `json:"descr_keyword"`
}

type profileTrial struct {
	Profile        string             `json:"profile"`
	Fallback       bool               `json:"fallback"`
	Host           bool               `json:"host"`
	Kind           string             `json:"kind"`
	Subtype        string             `json:"subtype"`
	SubtypeBy      string             `json:"subtype_by"`
	SubtypeKeyword string             `json:"subtype_keyword"`
	OIDPrefix      string             `json:"oid_prefix"`
	DescrKeyword   string             `json:"descr_keyword"`
	Candidates     []profileCandidate `json:"candidates"`
}

func trySite(root string, raw json.RawMessage) (any, error) {
	// Read the staged files before starting a worker that may outlive the request.
	c, err := buildSite(root)
	if err != nil {
		return nil, err
	}
	return catalog.RunTry(3*time.Second, func() (any, error) {
		var in struct {
			OID   string `json:"sys_object_id"`
			Descr string `json:"sys_descr"`
		}
		if len(raw) != 0 {
			if err := json.Unmarshal(raw, &in); err != nil {
				field := "sys_object_id"
				if mismatch, ok := err.(*json.UnmarshalTypeError); ok && mismatch.Field != "" {
					field = mismatch.Field
				}
				return nil, &catalog.TryInputError{Field: field, Message: "SNMP 试运行输入格式不正确"}
			}
		}
		if len(in.OID) > 512 {
			return nil, &catalog.TryInputError{Field: "sys_object_id", Message: "输入不能超过 512 字节"}
		}
		if len(in.Descr) > 512 {
			return nil, &catalog.TryInputError{Field: "sys_descr", Message: "输入不能超过 512 字节"}
		}
		if in.OID != "" && !snmpprofile.ValidOID(in.OID) {
			return nil, &catalog.TryInputError{Field: "sys_object_id", Message: "请输入有效的 OID"}
		}
		if in.OID == "" && strings.TrimSpace(in.Descr) == "" {
			return nil, &catalog.TryInputError{Field: "sys_object_id", Message: "请至少填写 sysObjectID 或 sysDescr 中的一项"}
		}
		return c.explain(in.OID, in.Descr), nil
	})
}

func (c *Catalog) explain(oid, descr string) profileTrial {
	found := c.matcher.Candidates(oid, descr)
	out := profileTrial{Fallback: len(found) == 0, Candidates: make([]profileCandidate, 0, len(found))}
	i := c.byName[snmpprofile.Generic]
	if !out.Fallback {
		i = found[0].Index
		out.OIDPrefix, out.DescrKeyword = found[0].OIDPrefix, found[0].DescrKeyword
	}
	for _, candidate := range found {
		out.Candidates = append(out.Candidates, profileCandidate{
			Profile: c.profiles[candidate.Index].Name, OIDPrefix: candidate.OIDPrefix, DescrKeyword: candidate.DescrKeyword,
		})
	}
	m, rule := c.match(i, descr)
	out.Profile, out.Host, out.Subtype = m.Profile, m.Host, m.Subtype
	out.Kind = cmp.Or(c.profiles[i].Device.Kind, snmpprofile.KindNetwork)
	switch {
	case rule != nil:
		out.SubtypeBy = "keyword"
		if m.Subtype == "" {
			out.SubtypeBy = "fallback"
		}
		out.SubtypeKeyword = snmpprofile.OriginalKeyword(rule.words, rule.re.FindString(descr))
	case m.Subtype != "":
		out.SubtypeBy = "default"
	}
	return out
}
