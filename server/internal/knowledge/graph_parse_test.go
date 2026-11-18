package knowledge

import (
	"slices"
	"testing"
)

// Declarations are read out of each language the graph parses, with their containers.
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
			facts, err := readFacts(tc.file, tc.text)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range facts.Symbols {
				got = append(got, s.Name+" "+s.Kind+" "+s.Container)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("symbols\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}

// Names a function only declares or binds locally are not references.
func TestGoReferencesLeaveOutLocals(t *testing.T) {
	_, refs, err := goUnits(`package srv

import "net/http"

func Handle(w http.ResponseWriter, req *http.Request) {
	count := len(req.Header)
	render(w, count, defaultLimit)
	req.Context()
}
`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range refs {
		got = append(got, r.name)
	}
	slices.Sort(got)
	if want := []string{"Context", "Header", "defaultLimit", "render"}; !slices.Equal(got, want) {
		t.Fatalf("references %q, want %q", got, want)
	}
}
