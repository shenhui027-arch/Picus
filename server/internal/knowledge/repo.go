package knowledge

import (
	"encoding/json"
	"slices"
	"time"
)

// Limits for fetching repository content and parsing graph files.
const (
	repoTransferMax  = 256 << 20        // bytes received from the Git server in one sync
	repoFileMax      = 512 << 10        // a larger file is skipped
	repoLineMaxRunes = 2000             // a file with a longer line is skipped: minified or generated
	repoSyncTimeout  = 10 * time.Minute // one sync, transfer and processing together
	repoCheckTimeout = 30 * time.Second // listing a large repository's references takes seconds
	repoParseTimeout = 10 * time.Second // a parse worker extracting one repository file's facts

	maxRepos          = 50
	maxRepoRules      = 100 // entries in each of the three rule lists
	maxRepoRuleRunes  = 200
	minRepoInterval   = 5 // minutes; 0 turns scheduled syncing off
	maxRepoInterval   = 7 * 24 * 60
	repoPathPrefix    = "repos/" // document paths are "repos/<id>/<path in the repository>"; uploads may not use it
	repoTokenPurpose  = "knowledge.repo.token"
	repoPollInterval  = 30 * time.Second // how often the sync loop looks for due repositories
	repoErrorMaxRunes = 300
)

// Release notes have their own limits within a sync.
var (
	repoNotesFilesMax  = 500             // release notes files
	repoNotesChunksMax = 10000           // release notes chunks
	repoNotesTimeout   = 3 * time.Minute // reading the notes, within the sync's time
)

// defaultRepoExtensions are the file types included in the graph unless the administrator chooses others:
// documents, configuration, deployment manifests and common source files. An entry is an
// extension without the dot or a whole file name, compared case-insensitively.
var defaultRepoExtensions = []string{
	"md", "markdown", "txt", "rst", "adoc",
	"yaml", "yml", "json", "toml", "ini", "conf", "cfg", "properties", "xml",
	"tf", "hcl", "Dockerfile", "Makefile", "Jenkinsfile", "sql", "sh", "bash", "ps1", "bat",
	"go", "py", "java", "kt", "js", "jsx", "ts", "tsx", "vue", "c", "h", "cc", "cpp", "hpp", "cs", "rs", "rb", "php", "lua", "scala", "swift", "proto", "gradle",
}

// defaultRepoExcludes leave out dependencies, build output, lock files and files that commonly hold
// secrets (indexed text is visible to every viewer and goes into the agent context). An entry
// without a slash is a glob matched, ignoring case, against every segment of the path; one with a
// slash is a path prefix.
var defaultRepoExcludes = append([]string{
	"node_modules", "vendor", "third_party", ".venv", "venv", "__pycache__",
	"dist", "build", "target", "out", "bin", "obj", "coverage", ".next", ".gradle", ".idea", ".vscode",
	"*.lock", "package-lock.json", "pnpm-lock.yaml", "go.sum", "*.min.js", "*.min.css", "*.map",
}, repoSecretFiles...)

// repoSecretFiles are the names of files that commonly hold secrets: left out of the index by
// default, and never fetched as a diff whatever the source's rules say (historySecrets).
var repoSecretFiles = []string{".env*", "*.pem", "*.key", "id_rsa*", "*.tfvars", "*.tfvars.json", "*secret*", "credentials*"}

// defaultRepoNotesPaths are the release notes read from the branch when a version is set, anchored
// at the top of the repository (see repoRules.notes). They describe releases after the one in use,
// which its tag cannot.
var defaultRepoNotesPaths = []string{"CHANGELOG*", "CHANGES*", "RELEASE*NOTES*", "release_notes", "release-notes", "releases",
	"docs/release_notes", "docs/release-notes", "docs/releases", "docs/*/release_notes", "docs/*/release-notes"}

// repoTagsMax caps the tags a check lists for choosing the version in use.
const repoTagsMax = 1000

// Repo is a repository source as the API shows it. The token never leaves the server.
type Repo struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Branch string `json:"branch"`
	// Version is the tag used for the graph. With a version set, release notes are read from
	// the branch. "" follows the branch.
	Version    string   `json:"version"`
	NotesPaths []string `json:"notes_paths"`
	History    History  `json:"history"`
	// IndexedVersion and LastCommit describe the last published graph. NotesCommit is the
	// branch commit the release notes came from.
	IndexedVersion  string   `json:"indexed_version"`
	NotesCommit     string   `json:"notes_commit"`
	HasToken        bool     `json:"has_token"`
	IncludePaths    []string `json:"include_paths"`
	ExcludePaths    []string `json:"exclude_paths"`
	Extensions      []string `json:"extensions"`
	IntervalMinutes int      `json:"interval_minutes"`
	// Status is "syncing" while a sync runs or waits to run; otherwise the outcome of the last
	// one: "pending" (never synced), "ok", "partial" or "failed".
	Status        string     `json:"status"`
	LastCommit    string     `json:"last_commit"`
	GraphCommit   string     `json:"graph_commit"`
	Graph         *RepoGraph `json:"graph,omitempty"`
	LastSyncedAt  *time.Time `json:"last_synced_at"`
	LastAttemptAt *time.Time `json:"last_attempt_at"`
	ErrorCode     string     `json:"error_code"`
	ErrorDetail   string     `json:"error_detail"`
	Stats         RepoStats  `json:"stats"`
	CreatedBy     string     `json:"created_by"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type RepoGraph struct {
	Commit      string     `json:"commit"`
	Ref         string     `json:"ref"`
	PublishedAt string     `json:"published_at"`
	Stats       graphStats `json:"stats"`
}

// RepoStats reports release-note coverage and failures of either sync phase.
type RepoStats struct {
	NotesFiles   int      `json:"notes_files"`
	NotesSkipped int      `json:"notes_skipped"`
	NotesError   string   `json:"notes_error"`
	GraphError   string   `json:"graph_error,omitempty"`
	LimitsHit    []string `json:"limits_hit"` // "notes_files" or "notes_chunks"
}

func (s RepoStats) partial() bool {
	return len(s.LimitsHit) > 0 || s.NotesError != "" || s.NotesSkipped > 0 || s.GraphError != ""
}

func (s RepoStats) json() []byte {
	if s.LimitsHit == nil {
		s.LimitsHit = []string{}
	}
	data, _ := json.Marshal(s)
	return data
}

// repoInput is a create or update request after validation.
type repoInput struct {
	name, url, branch string
	version           string
	notesPaths        []string
	token             string // empty keeps the stored one on update
	clearToken        bool
	includePaths      []string
	excludePaths      []string
	extensions        []string
	intervalMinutes   int
}

// changesIndex reports whether the next sync must rebuild the graph and refresh the notes
// even when the Git refs have not moved. A version change is detected from the graph's ref.
func (in repoInput) changesIndex(old repoRow) bool {
	notesMatter := in.version != "" || old.Version != ""
	return in.url != old.URL || in.branch != old.Branch || notesMatter && !slices.Equal(in.notesPaths, old.NotesPaths) ||
		!slices.Equal(in.includePaths, old.IncludePaths) || !slices.Equal(in.excludePaths, old.ExcludePaths) || !slices.Equal(in.extensions, old.Extensions)
}

// repoRow is a source as the sync loop reads it.
type repoRow struct {
	Repo
	tokenSealed []byte
	// forceCompare refreshes the graph and notes at the same Git refs after a configuration
	// change or a manual sync request.
	forceCompare bool
}

// repoError is a sync or check failure with a stable code ("knowledge.repo_<name>") and a
// detail safe to show: it never holds the token.
type repoError struct{ code, detail string }

func (e *repoError) Error() string { return e.code + ": " + e.detail }
