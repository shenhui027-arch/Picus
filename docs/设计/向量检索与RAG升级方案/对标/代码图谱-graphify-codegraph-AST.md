# Code graph research (as of 2026-11-14). Stars/dates from GitHub API (gh api repos/<repo>) on 2026-11-14; licenses = SPDX as detected by GitHub, LICENSE text checked where noted.

## Part 1 - candidates

### "graphify"
| Repo | License | Stars | Last push | Lang | Note |
|---|---|---|---|---|---|
| https://github.com/Graphify-Labs/graphify (formerly safishamsi/graphify; API redirects) | Apache-2.0 | ~147k | 2026-11-12 (release v0.9.108) | Python | tree-sitter AST -> NetworkX knowledge graph, /graphify skill for Claude Code/Cursor/Codex; "no vector store". Also docs/PDF/image LLM pass. Has paid "Graphify Cloud". |
| https://github.com/dobbo-ca/graphify-go | MIT (LICENSE text; GitHub says NOASSERTION) | 2 | 2026-11-12 | Go | Go port of the above; README: uses "gositter" (Go port of tree-sitter runtime), builds with CGO_ENABLED=0 |
| https://github.com/sjhorn/graphify | MIT | 12 | 2026-04-20 | C | "Go port and enhancement" per description (language shows C) |

### "codegraph"
| Repo | License | Stars | Last push | Lang | Note |
|---|---|---|---|---|---|
| https://github.com/colbymchenry/codegraph | MIT | ~77.6k | 2026-11-01 (v1.6.2, 2026-10-03) | TypeScript + Rust kernel | Pre-indexed code knowledge graph in SQLite, MCP server for coding agents. Most prominent "CodeGraph". |
| https://github.com/optave/ops-codegraph-tool | Apache-2.0 | 99 | 2026-11-13 | TypeScript | function-level dependency graph, tree-sitter native/WASM, SQLite, 34 languages |
| https://github.com/sunerpy/codegraph-rust | MIT | 22 | 2026-11-11 | Rust | deterministic tree-sitter + SQLite/FTS5, no LLM |
| https://github.com/isink17/codegraph | Functional Source License 1.1 (LICENSE text) - NOT allowed | 4 | 2026-11-13 | Go | tree-sitter -> SQLite graph, MCP, 29 tools |
| https://github.com/Bikach/codeGraph | MIT | 9 | 2026-08-05 | TypeScript | tree-sitter, Claude Code plugin |
| https://github.com/CodeGraphContext/CodeGraphContext | MIT | ~4.4k | 2026-11-05 | Python | MCP server + CLI indexing code into a graph DB |
| https://github.com/vitali87/code-graph-rag | MIT | ~5.4k | 2026-11-12 | Python | "GraphRAG for code": tree-sitter -> graph (embedded SQLite default; Memgraph/Neo4j opt-in), NL->Cypher |
| https://github.com/sdsrss/code-graph-mcp | MIT | 96 | 2026-11-12 | Rust | AST graph MCP, 10 languages |
| https://github.com/DeusData/codebase-memory-mcp | MIT | ~48.6k | 2026-11-14 | C | related: paper arXiv 2603.27277 (Codebase-Memory), 66 languages |

Best match for "AST-based code graph for retrieval": Graphify-Labs/graphify and colbymchenry/codegraph (both by popularity, both AST/tree-sitter), plus code-graph-rag (the GraphRAG-for-code one) and codebase-memory-mcp (has an academic paper). Which exact one the user means is not certain; the two names each have several same-name repos. Note a README footnote in ops-codegraph-tool calls colbymchenry-style "CodeGraph" a separate tool sharing the name.

## Part 2 - how they work

### Graphify-Labs/graphify
- Parser: tree-sitter; ~40 languages, 33 via tree-sitter grammars, 7 via built-in parsers (Dart, Apex, COBOL, Razor, Blade, Pascal, Robot Framework). https://github.com/Graphify-Labs/graphify/blob/master/docs/how-it-works.md
- Nodes/edges: classes, functions, imports, call graphs, docstrings/rationale comments; relations `calls`, `imports`, `inherits`, `mixes_in`, `implements`; "resolved across ~40 languages via tree-sitter AST" (README: https://github.com/Graphify-Labs/graphify). Edges tagged EXTRACTED (explicit) / INFERRED (resolution, with confidence 0.55-0.95 rubric) / AMBIGUOUS -> cross-file resolution is heuristic/name based, flagged as inferred (how-it-works.md).
- Storage: NetworkX node-link JSON (graph.json) in graphify-out/; optional Docker MCP + SQLite integration. Incremental: SHA256 content-hash cache per file, only changed files re-extracted; `graphify watch`. (how-it-works.md)
- Retrieval: no embeddings/vector store. `graphify query` returns scoped subgraph, `graphify path A B`, `explain`; MCP `query_graph`. Leiden community detection for clusters.
- Evidence: self-reported (own harness). Code suite: ERPNext (~1M LOC), n=6 questions, key-fact coverage 82.0% vs grep/read baseline 70.8% (https://github.com/Graphify-Labs/graphify/blob/master/BENCHMARKS.md). LOCOMO/LongMemEval numbers are conversational-memory benchmarks, not code. Token benchmark: 71.5x fewer tokens on a 52-file mixed corpus, ~1x on a 6-file corpus (how-it-works.md). No independent evaluation found.

### colbymchenry/codegraph
- Parser: tree-sitter; native Rust kernel for 20 languages, web-tree-sitter (WASM) portable fallback (package.json deps `web-tree-sitter`, `tree-sitter-wasms`); 30+ languages total. README https://github.com/colbymchenry/codegraph
- Nodes/edges: node kinds incl. function, class, method, route; edges calls, imports, extends, implements, references, navigates; framework-aware route nodes (Express, NestJS, etc.). Schema: nodes(kind,name,qualified_name,file,lines,signature,docstring,visibility...), edges(source,target,kind,provenance) https://github.com/colbymchenry/codegraph/blob/main/src/db/schema.sql
- Resolution: post-extraction pass resolves calls->definitions, imports->files, inheritance and framework patterns; heuristic (name/import/receiver-type inference), not compiler type resolution (README "How it works").
- Storage: SQLite + FTS5 (.codegraph/codegraph.db). Incremental: native FS watcher, debounced (default 2 s), syncs changed files only.
- Retrieval: agent tools via MCP (codegraph_search, _context, _callers, _callees, _impact, _explore); FTS5 name search; no embedding mentioned in README. 
- Evidence: self-reported, 7 repos, Claude Code + Opus 4.8, median of 4 runs, one architecture question per repo: 88% fewer tool calls, 62% fewer tokens, 44% cheaper; gains only ~even on small repos (Gin ~even cost, Django 13%); also admits ~80% more resident context in multi-turn. Measures efficiency (cost/tool calls), not answer-correctness vs. a stronger baseline. README.

### vitali87/code-graph-rag
- Tree-sitter backbone, compiler-grade layers where available (libclang, go/types for Go, optional Roslyn/javac/Jedi), runtime trace merge; schema modules/classes/functions/methods; embedded SQLite default, Memgraph/Neo4j opt-in; NL -> Cypher; vector search as an optional "semantic" extra. README https://github.com/vitali87/code-graph-rag . No benchmark found in README.

### Academic evidence on graphs
- Codebase-Memory (tree-sitter KG over MCP, 66 languages): 31 repos, answer quality 83% vs 92% for a file-exploration agent, ~10x fewer tokens, 2.1x fewer tool calls. https://arxiv.org/abs/2603.27277 (preprint; the "19 of 31" figure was not verified).
- Reliable Graph-RAG for Codebases (arXiv 2601.08773): Java repos (Shopizer main), 15-question suite; AST-derived graph best correctness; LLM-built KG close; vector-only worst on upstream/architectural queries; AST graph build "in seconds", LLM KG far costlier. Single author preprint, tiny suite. https://arxiv.org/abs/2601.08773 (exact tables not read).
- A third arXiv 2609.12464 (graph RAG vs standard RAG in code migration, 83.2%) was only seen in search snippet; not verified.
- Aider repo map: tree-sitter tags (defs/refs), file graph, ranking by references, token budget default 1k (`--map-tokens`). The article presents no measured benchmark. https://aider.chat/2023/10/22/repomap.html . (PageRank itself not stated in that article; I did not verify the source file.)
- Sourcegraph SCIP: protobuf index format, per-language indexers (scip-java, scip-typescript, rust-analyzer, scip-clang, scip-python...), precise go-to-definition/references; Apache-2.0. Repo now https://github.com/scip-code/scip ; scip-go https://github.com/scip-code/scip-go (Apache-2.0). Requires compiling/type-checking each project (build-aware); not tested by me.
- Zoekt: trigram code search, Apache-2.0, Go. https://github.com/sourcegraph/zoekt (lexical, no AST).
- stack-graphs (GitHub): name resolution via tree-sitter + graph DSL, incremental; repo ARCHIVED, "no longer supported", last push 2025-09-09; Apache-2.0/MIT dual. https://github.com/github/stack-graphs
- Continue.dev: tree-sitter (web-tree-sitter) code chunking collapsing function bodies, plus tree-sitter-query code snippet index, SQLite FTS5 and LanceDB embeddings; content-hash (cacheKey) incremental indexing via SQLite catalog. https://github.com/continuedev/continue/blob/main/core/indexing/README.md , https://github.com/continuedev/continue/blob/main/core/indexing/chunk/code.ts . No published ablation found.
- LlamaIndex CodeSplitter: tree-sitter based; defaults chunk_lines 40, overlap 15, max_chars 1500 (credits Sweep). https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/node_parser/text/code.py . No benchmark found in the source.

### AST chunking evidence (cAST)
- cAST (arXiv 2506.15655, CMU + Augment): recursive split of oversized AST nodes + greedy merge of siblings, size by non-whitespace chars (max 2000). vs fixed-size line chunking: RepoEval Recall@5 +1.8 to +4.3 pts (BGE 69.8 vs 67.4, GIST 75.0 vs 70.7, CodeSage 83.9 vs 82.1); RepoEval Pass@1 (StarCoder2-7B) avg +5.5; SWE-bench Lite Pass@1 +2.67 (abstract); split-only without merge is worse (nDCG 66.1 vs 85.1). Retrievers were embedding models, not keyword search. Limitations: pure code, static. https://arxiv.org/html/2506.15655v2 ; code https://github.com/yilinjz/astchunk (MIT)
- Not found: any benchmark of AST chunking with BM25/keyword-only retrieval; any independent benchmark of Graphify/CodeGraph retrieval quality.

## Part 3 - Go options (license / cgo)
| Option | License | cgo | Notes |
|---|---|---|---|
| https://github.com/tree-sitter/go-tree-sitter (official) | MIT | YES (wraps C runtime; README: grammars as separate go modules, or runtime shared libs via purego) | tag v0.24.0 (my API read of latest tag; repo pushed 2025-11-16); each grammar is its own Go module with C source, e.g. tree-sitter-go MIT |
| https://github.com/smacker/go-tree-sitter | MIT | YES | bundles ~30 grammars in repo (golang, python, java, ts...); last push 2024-08-27, effectively unmaintained |
| https://github.com/odvcencio/gotreesitter | MIT (but default `grammars` import includes copyleft grammars caddy, disassembly, jq GPL-3.0 and nim MPL-2.0; build tag `gotreesitter_no_copyleft` excludes them) | NO, pure Go | 206 grammars as compressed parse-table blobs from upstream parser.c; v0.57.0; ~584 stars; self-reported parity "error-free trees on smoke samples"; self-reported full parse slower than C in some languages (BENCH.md says "trades some raw full-parse speed for portability"); very active, young, large surface -> maturity risk. https://github.com/odvcencio/gotreesitter/blob/master/README.md |
| https://github.com/dobbo-ca/gositter (referenced by graphify-go go.mod) | not checked | NO per graphify-go README | young port; not verified |
| tree-sitter WASM via wazero | wazero Apache-2.0 https://github.com/wazero/wazero (zero deps, no cgo) | NO | I found no maintained Go package wrapping tree-sitter-wasm via wazero (searched GitHub: "not found"). Would be self-built: ship grammar .wasm (from tree-sitter CLI `build --wasm`, needs emcc/docker at build time) and write own bindings. colbymchenry/codegraph uses web-tree-sitter in Node, shows the WASM route works but not in Go. |
| go/parser, go/ast, go/types (stdlib) | BSD-3-Clause (Go) | NO | Go-only; exact symbols/calls for Go source; go/types needs full package loading/deps (x/tools/go/packages shells out to go list) |
| universal-ctags https://github.com/universal-ctags/ctags | GPL-2.0 | n/a (external C binary) | GPL: not usable as linked code; running as separate subprocess is a possible but conflicts with single-binary goal. Not allowed per our license rule |
| SCIP indexers (scip-go etc.) | Apache-2.0 | n/a | per-language build-aware tools, external processes; too heavy for repo-clone indexing without toolchains |

## What I could not find / verify
- Which "graphify"/"codegraph" the user means: not determinable.
- Independent (non-author) benchmarks for graphify or colbymchenry/codegraph retrieval accuracy: none found.
- Aider PageRank statement in primary source: not confirmed from the blog; not read repomap.py.
- Maintained Go+wazero tree-sitter package: not found.
- gositter license/maturity: not checked. LlamaIndex/Continue chunking ablations: none found.
- Exact tables of arXiv 2601.08773 and 2603.27277: only abstract-level read.
