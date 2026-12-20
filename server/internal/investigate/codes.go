package investigate

import "picus/internal/agent"

// ReasonCodes lists, by status, the reason codes a report that has no conclusion is written with
// (llm.* codes of a model failure are the llm module's; a queued report's codes the console words
// on their own), for the check that the console words each one.
func ReasonCodes() map[string][]string {
	return map[string][]string{
		StatusSkipped: {"covered", "disabled", "flapping", "incident_over", "merged", "no_model", "recent_no_fault", "severity_off", "storm"},
		StatusFailed: {"cancelled", "evidence_unreadable", "incident_unreadable", "internal", "interrupted", "no_model", "run_failed",
			agent.ErrorNoAnswer, "store_failed"},
		StatusInconclusive: {agent.StopNoFinalAnswer, agent.StopMaxDuration, agent.StopMaxTokens, agent.StopFinalRejected, agent.StopBudget, agent.StopMaxTurns, "model_inconclusive", "no_model", "model_unavailable"},
	}
}

// GapCodes lists the codes of gaps the platform writes in reports.
func GapCodes() []string {
	return []string{"tools_missing", "related_incomplete", "group_unaccounted", "outside_unaccounted", "version_trace", "draft_rejected", "check_waived", "late_clues"}
}

// DraftProblemCodes lists the codes of the problems that can send a report draft back.
func DraftProblemCodes() []string {
	return []string{
		"args_not_object",
		"root_cause_empty",
		"root_cause_no_evidence",
		"object_unseen",
		"no_fault_empty",
		"no_fault_with_candidate",
		"no_fault_no_evidence",
		"no_fault_elevated",
		"conclusion_invalid",
		"candidate_unknown",
		"refutation_required",
		"baseline_needs_evidence",
		"ruled_out_unknown",
		"evidence_id_unseen",
		"no_fault_unobserved",
		"root_cause_references_only",
		"root_cause_not_found_only",
		"root_cause_unobserved",
		"baseline_unobserved",
		"scope_unobserved",
		"no_tool_calls",
		"evidence_ref_unknown",
		"action_request_unknown",
		"earlier_top_no_fault",
		"earlier_top_root_cause",
		"top_not_ruled_out_no_fault",
		"top_not_ruled_out",
		"ruled_out_uncited",
	}
}

// JudgmentReasonCodes lists the reason codes of judgments the platform writes for missing alerts.
func JudgmentReasonCodes() []string {
	return []string{"not_accounted", "not_assessed"}
}
