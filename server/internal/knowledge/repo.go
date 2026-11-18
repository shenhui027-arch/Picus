package knowledge

import (
	"encoding/json"
	"slices"
	"time"
)

// Limits of a repository source. A sync that runs into one keeps what fits and says so
// (status "partial"); only the transfer limit and the timeout fail the sync, since nothing
// can be read from a pack that did not arrive.
const (
	repoTransferMax  = 256 << 20 // bytes received from the Git server in one sync
	repoFileMax      = 512 << 10 // a larger file is skipped
	repoLineMaxRunes = 2000      // a file with a longer line is skipped: minified or generated
	repoChunksMax    = 100000    // chunks indexed per repository; a large repository's core (StarRocks fe/ and be/src) is about 90,000
	// repoUnindexedMax caps the top-level folders listed as left out when a limit cut the index.
	repoUnindexedMax = 20
	repoSyncTimeout  = 10 * time.Minute // one sync, transfer and indexing together
	repoCheckTimeout = 30 * time.Second // the connectivity check; listing a large repository's references takes seconds
	repoChunkLines   = 60               // a chunk is cut at this many lines or maxChunkRunes, whichever comes first
	repoParseTimeout = 10 * time.Second // a parse worker cutting one repository file by syntax
	// repoChunkerVersion is the version of how files are cut. Raise it with any change that cuts
	// files differently (a parser, a grammar, the declaration tables, chunk sizes): each source then
	// cuts every file again at its next syncs, those the parser failed on included; every file
	// records the version it was cut with, so a sync cut short keeps its progress.
	// 2: Markdown is packed by section, block and sentence (pack.go) instead of by fixed length.
	repoChunkerVersion = 2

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

// Limits a test lowers. Release notes have limits of their own, apart from the code's: a repository
// whose code fills the code limits still gets its notes, and notes never take the code's room.
var (
	repoFilesMax       = 10000           // code files indexed per repository (StarRocks fe/ and be/src: about 8,400)
	repoNotesFilesMax  = 500             // release notes files
	repoNotesChunksMax = 10000           // release notes chunks
	repoNotesTimeout   = 3 * time.Minute // reading the notes, within the sync's time
)

// defaultRepoExtensions are the file types indexed unless the administrator chooses others:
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
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Branch  string `json:"branch"`
	Offline bool   `json:"offline"`
	// Version is the tag of the release in use: the code is indexed at it instead of the branch,
	// and only files matching NotesPaths (release notes) are read from the branch. "" follows the
	// branch.
	Version    string   `json:"version"`
	NotesPaths []string `json:"notes_paths"`
	History    History  `json:"history"`
	// IndexedVersion is the Version the last finished sync indexed (LastCommit is its commit), and
	// NotesCommit the branch commit its release notes came from: while a changed version waits for
	// its sync, they still describe the index as it is.
	IndexedVersion  string   `json:"indexed_version"`
	NotesCommit     string   `json:"notes_commit"`
	HasToken        bool     `json:"has_token"`
	IncludePaths    []string `json:"include_paths"`
	ExcludePaths    []string `json:"exclude_paths"`
	Extensions      []string `json:"extensions"`
	IntervalMinutes int      `json:"interval_minutes"`
	VectorEnabled   bool     `json:"vector_enabled"`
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
	Documents     int        `json:"documents"`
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

// RepoStats is what the last finished sync indexed and what it left out.
type RepoStats struct {
	Files            int `json:"files"`  // files in the index
	Chunks           int `json:"chunks"` // chunks in the index
	SkippedLarge     int `json:"skipped_large"`
	SkippedLongLines int `json:"skipped_long_lines"`
	SkippedBinary    int `json:"skipped_binary"`   // matched the rules but is not text
	SkippedConflict  int `json:"skipped_conflict"` // path belongs to another indexed document
	// How the indexed files were cut (see the chunkedBy constants). SyntaxFailed files have a
	// parser but did not parse within its limits and were cut by lines; SyntaxFailedPaths names
	// the first repoFailedPathsMax of them.
	SyntaxFiles       int      `json:"syntax_files"`
	MarkdownFiles     int      `json:"markdown_files"`
	LineFiles         int      `json:"line_files"`
	SyntaxFailed      int      `json:"syntax_failed"`
	SyntaxFailedPaths []string `json:"syntax_failed_paths"`
	// Files, Chunks and the counts above are the code's. NotesFiles and NotesChunks are the release
	// notes read from the branch with a version set; NotesError is why they could not be read this
	// time (an error code; the code index is not affected and the notes indexed before are kept).
	NotesFiles  int `json:"notes_files"`
	NotesChunks int `json:"notes_chunks"`
	// NotesSkipped are the release notes files left out (too large, binary, a too long line, a path
	// taken), counted apart from the code's.
	NotesSkipped int    `json:"notes_skipped"`
	NotesError   string `json:"notes_error"`
	GraphError   string `json:"graph_error,omitempty"`
	// LimitsHit names the limits that cut the index short: "files", "chunks", "notes_files",
	// "notes_chunks". When the code's cut it, Unindexed names the top-level folders ("/" for files
	// at the top) whose matching files were left out, the most first.
	LimitsHit []string       `json:"limits_hit"`
	Unindexed []UnindexedDir `json:"unindexed"`
}

const repoFailedPathsMax = 20

// UnindexedDir is a top-level folder with the number of its files a limit left out of the index.
type UnindexedDir struct {
	Dir   string `json:"dir"`
	Files int    `json:"files"`
}

func (s *RepoStats) countChunker(filePath, chunkedBy string) {
	switch chunkedBy {
	case chunkedBySyntax:
		s.SyntaxFiles++
	case chunkedByMarkdown:
		s.MarkdownFiles++
	case chunkedByLines:
		s.LineFiles++
	case chunkedBySyntaxFailed:
		s.SyntaxFailed++
		if len(s.SyntaxFailedPaths) < repoFailedPathsMax {
			s.SyntaxFailedPaths = append(s.SyntaxFailedPaths, filePath)
		}
	}
}

func (s RepoStats) partial() bool {
	return len(s.LimitsHit) > 0 || s.NotesError != "" || s.NotesSkipped > 0 || s.SkippedLarge > 0 || s.SkippedLongLines > 0 || s.SkippedConflict > 0
}

func (s RepoStats) json() []byte {
	if s.LimitsHit == nil {
		s.LimitsHit = []string{}
	}
	if s.SyntaxFailedPaths == nil {
		s.SyntaxFailedPaths = []string{}
	}
	if s.Unindexed == nil {
		s.Unindexed = []UnindexedDir{}
	}
	data, _ := json.Marshal(s)
	return data
}

// repoInput is a create or update request after validation.
type repoInput struct {
	name, url, branch    string
	version              string
	notesPaths           []string
	token                string // empty keeps the stored one on update
	clearToken           bool
	includePaths         []string
	excludePaths         []string
	extensions           []string
	intervalMinutes      int
	vectorEnabled        bool
	vectorEnabledOmitted bool
}

// changesIndex reports whether the update selects files differently: the next sync then compares
// every file again (unchanged blobs are kept, not cut again). A change of version needs no such
// mark: the sync sees the indexed version differ, and the list keeps showing the index as it is.
func (in repoInput) changesIndex(old repoRow) bool {
	notesMatter := in.version != "" || old.Version != ""
	return in.url != old.URL || in.branch != old.Branch || notesMatter && !slices.Equal(in.notesPaths, old.NotesPaths) ||
		!slices.Equal(in.includePaths, old.IncludePaths) || !slices.Equal(in.excludePaths, old.ExcludePaths) || !slices.Equal(in.extensions, old.Extensions)
}

func (in repoInput) onlyVectorChanged(old repoRow) bool {
	return in.vectorEnabled != old.VectorEnabled && in.name == old.Name && in.url == old.URL && in.branch == old.Branch &&
		in.version == old.Version && slices.Equal(in.notesPaths, old.NotesPaths) &&
		in.token == "" && !in.clearToken && in.intervalMinutes == old.IntervalMinutes &&
		slices.Equal(in.includePaths, old.IncludePaths) && slices.Equal(in.excludePaths, old.ExcludePaths) &&
		slices.Equal(in.extensions, old.Extensions)
}

// repoRow is a source as the sync loop reads it.
type repoRow struct {
	Repo
	tokenSealed []byte
	// chunkerVersion is the repoChunkerVersion of its last finished sync: an older one makes the
	// next sync look at every file although the branch has not moved.
	chunkerVersion int
	// forceCompare makes the next sync compare every file although nothing moved: what selects files
	// changed, or an administrator asked (what kept a file out may be gone since).
	forceCompare bool
}

// repoError is a sync or check failure with a stable code ("knowledge.repo_<name>") and a
// detail safe to show: it never holds the token.
type repoError struct{ code, detail string }

func (e *repoError) Error() string { return e.code + ": " + e.detail }
