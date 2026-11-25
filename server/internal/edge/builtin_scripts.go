package edge

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"picus/internal/edgeproto"
)

//go:generate go run ./internal/genbuiltinscripts

type builtinSkillScript struct {
	skill, scriptSHA256, toolHash string
}

func isBuiltinSkillScript(p *edgeproto.SkillToolRunParams) bool {
	// Run has already verified p.Hash against the declaration and bytes. Pin the
	// declaration too, so the caller cannot widen argument types or change execution limits.
	return slices.Contains(builtinSkillScripts[:], builtinSkillScript{
		skill: p.Skill, scriptSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(p.Script))), toolHash: p.Hash,
	})
}
