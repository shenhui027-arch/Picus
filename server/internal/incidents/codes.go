package incidents

// ReasonCodes lists the codes a Reason of a fault group carries (why a member joined, why one is
// the primary), for the check that the console words each one (incidents.json, group.reason).
// ReasonText words the same codes in Chinese for the model.
func ReasonCodes() []string {
	return []string{
		"same_object", "same_service",
		LinkSameNode, LinkRunsOn, LinkCalls, LinkCoLocated, LinkSharedDependency, LinkNetwork,
		"peer_label", "shared_labels", "close_in_time", "topology_unknown",
		"manual", "investigation", EvidenceObserved, "bridged",
		"primary_only", "primary_cause", "primary_severity", "primary_earliest", "primary_manual",
	}
}
