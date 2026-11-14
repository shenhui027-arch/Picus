package knowledge

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// checkTiling fails unless the chunks follow one another without overlap and every non-blank
// line of text sits in one of them.
func checkTiling(t *testing.T, text string, chunks []chunk) {
	t.Helper()
	last := 0
	for i, c := range chunks {
		if c.startLine <= last || c.endLine < c.startLine {
			t.Fatalf("chunk %d covers L%d-L%d after L%d", i, c.startLine, c.endLine, last)
		}
		last = c.endLine
	}
	for n, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !slices.ContainsFunc(chunks, func(c chunk) bool { return c.startLine <= n+1 && n+1 <= c.endLine }) {
			t.Fatalf("line %d %q is in no chunk", n+1, line)
		}
	}
}

// chunkAt is the chunk holding line n.
func chunkAt(chunks []chunk, n int) chunk {
	i := slices.IndexFunc(chunks, func(c chunk) bool { return c.startLine <= n && n <= c.endLine })
	if i < 0 {
		return chunk{}
	}
	return chunks[i]
}

func TestGoFileIsCutAtDeclarations(t *testing.T) {
	var body strings.Builder
	for i := range 90 {
		fmt.Fprintf(&body, "\tstep%d := compute(%d)\n\tuse(step%d)\n", i, i, i)
	}
	text := `package srv

import "fmt"

// Server serves requests.
type Server struct {
	addr string
}

// Start listens on the address.
func (s *Server) Start() error {
	return fmt.Errorf("listen %s", s.addr)
}

// Drain runs every step.
func Drain() {
` + body.String() + `}
`
	split := splitText("srv/server.go", text)
	if split.chunkedBy != chunkedBySyntax {
		t.Fatalf("cut %s", split.chunkedBy)
	}
	checkTiling(t, text, split.chunks)
	for _, s := range split.symbols {
		path := s.name
		if s.container != "" {
			path = s.container + symbolPathSep + s.name
		}
		if c := chunkAt(split.chunks, s.startLine); !strings.Contains(c.heading, path) {
			t.Errorf("%s (L%d) is in a chunk headed %q", path, s.startLine, c.heading)
		}
	}
	var drain []chunk
	for _, c := range split.chunks {
		if c.heading == "Drain" {
			drain = append(drain, c)
		}
	}
	if len(drain) < 2 || drain[0].continues || !drain[1].continues {
		t.Fatalf("the long function is not cut into pieces that continue one another: %d pieces", len(drain))
	}
	for _, c := range split.chunks {
		if len([]rune(c.content)) > maxChunkRunes || c.endLine-c.startLine+1 > repoChunkLines {
			t.Errorf("chunk L%d-L%d is over the limits", c.startLine, c.endLine)
		}
	}
	want := []string{"Server struct ", "Start method Server", "Drain function "}
	var got []string
	for _, s := range split.symbols {
		got = append(got, s.name+" "+s.kind+" "+s.container)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("symbols %q, want %q", got, want)
	}
}

// Each grammar's table finds the declarations of a small file, with their kinds and containers.
func TestSyntaxTablesFindDeclarations(t *testing.T) {
	for _, tc := range []struct {
		file, text string
		want       []string // name kind container
	}{
		{"app/models.py", `import os

MAX_RETRIES = 3

# A user of the system.
@dataclass
class User(Base):
    role = "viewer"

    def display_name(self, prefix):
        return prefix + self.name

def load(path):
    helper = lambda x: x
    return helper(os.path.join(path))
`, []string{"MAX_RETRIES var ", "User class ", "role var User", "display_name method User", "load function "}},
		{"web/router.js", `import { send } from './send'

// Builds the router.
export function createRouter(options) {
  return new Router(options)
}

class Router {
  handle(req, res) {
    send(res, this.routes)
  }
}

const notFound = (req, res) => res.status(404)
let counter = 0
module.exports = Router

// Sends a body.
res.send = function send(body) {
  this.end(body)
}
`, []string{"createRouter function ", "Router class ", "handle method Router", "notFound function ", "counter var ", "send function "}},
		{"src/client.ts", `export interface Options { timeout: number }

export type Retry = (attempt: number) => boolean

export enum Mode { Fast, Slow }

export class Client {
  private base: string

  async fetch(path: string): Promise<Response> {
    return fetch(this.base + path)
  }
}

export const create = (options: Options): Client => new Client()
`, []string{"Options interface ", "Retry type ", "Mode enum ", "Client class ", "fetch method Client", "create function "}},
		{"src/App.tsx", `export function App() {
  return <div className="app">{title()}</div>
}

const title = () => "Picus"
`, []string{"App function ", "title function "}},
		{"src/main/java/demo/Cache.java", `package demo;

import java.util.Map;

/** A small cache. */
public class Cache {
  private static final int LIMIT = 100;

  public Cache() {}

  public String get(String key) {
    return entries.get(key);
  }

  interface Loader {
    String load(String key);
  }
}
`, []string{"Cache class ", "LIMIT var Cache", "Cache method Cache", "get method Cache", "Loader interface Cache", "load method Cache › Loader"}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			split := splitText(tc.file, tc.text)
			if split.chunkedBy != chunkedBySyntax {
				t.Fatalf("cut %s", split.chunkedBy)
			}
			checkTiling(t, tc.text, split.chunks)
			var got []string
			for _, s := range split.symbols {
				got = append(got, s.name+" "+s.kind+" "+s.container)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("symbols\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}

// What has no parser, or does not parse, is cut by lines and says so; Markdown is cut at its
// headings and keeps its lines.
func TestRepoFilesFallBackToLines(t *testing.T) {
	broken := splitText("app/broken.py", "def broken(:\n    return 1\n")
	if broken.chunkedBy != chunkedBySyntaxFailed || len(broken.chunks) != 1 || broken.symbols != nil {
		t.Fatalf("broken file: %s, %d chunks", broken.chunkedBy, len(broken.chunks))
	}
	if yaml := splitText("deploy/app.yaml", "kind: Deployment\n"); yaml.chunkedBy != chunkedByLines || len(yaml.chunks) != 1 {
		t.Fatalf("yaml: %s", yaml.chunkedBy)
	}
	if long := splitText("dist/app.js", strings.Repeat("x", repoLineMaxRunes+1)); !long.longLine {
		t.Fatal("a minified file was not skipped")
	}
	text := "intro\n\n# Install\n\nrun make\n\n\n## Configure\n\nset PICUS_ADDR\n"
	md := splitText("docs/guide.md", text)
	var got []string
	for _, c := range md.chunks {
		got = append(got, fmt.Sprintf("%s L%d-L%d", c.heading, c.startLine, c.endLine))
	}
	if md.chunkedBy != chunkedByMarkdown || !slices.Equal(got, []string{" L1-L1", "Install L3-L5", "Configure L8-L10"}) {
		t.Fatalf("markdown: %s %q", md.chunkedBy, got)
	}
}
