package agenttools

import (
	"picus/internal/agent"
)

// traceVersions: GET /api/v1/knowledge/repos/{id}/trace. Args: repo (required), direction ("back"
// to find where a problem came in, "forward" to find where it was fixed; required to start), path,
// keyword, symbol (at least one to start), cursor (to go on; then only repo is needed). Output: per
// interval from → to, the commit count, linear and truncated in words when they matter, and the
// hits (full hash, title, date, matched, files, refs); the whole trace's looked/planned intervals,
// bytes and time; the stop reason in words; the cursor when it can go on; historyNote.
//
// next_step depends on stop:
//   - "batch": the trace can go on. In a conversation with the user, ask whether to continue (more
//     intervals, or until the cause is found, or stop) before calling again with the cursor; when no
//     one can be asked (an unattended investigation), stop here and write in the report the range
//     traced, what was and was not found, and the cursor, so it can be continued from the console.
//   - "end", "line_start": the plan is done; say what was not found.
//   - "limit_*": a hard limit ended the trace; say where it stopped and that it cannot go on.
//
// The description tells the model the order of an investigation: version in use first
// (repo_versions), then search_knowledge with the error text and find_definition / find_references
// to the file and function, then trace_versions back on the line in use, then forward for the fix
// and the smallest upgrade; a commit is a candidate cause only with the version and the evidence
// (file or function changed, PR or issue in the message), and a person confirms it.
func (t *toolset) traceVersions() agent.Tool { panic("TODO") }
