package knowledge

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// lexemesAt lists the lexemes of a tsvector built from text, by position.
func lexemesAt(text string) map[int][]string {
	v := tsvector{}
	v.add(text, 1, 0)
	out := map[int][]string{}
	for lexeme, positions := range v {
		for _, p := range positions {
			out[p.pos] = append(out[p.pos], lexeme)
		}
	}
	for _, lexemes := range out {
		sort.Strings(lexemes)
	}
	return out
}

func TestIndexLexemes(t *testing.T) {
	cases := []struct {
		text string
		want map[int][]string
	}{
		{"连接数打满", map[int][]string{1: {"连", "连接"}, 2: {"接", "接数"}, 3: {"数", "数打"}, 4: {"打", "打满"}, 5: {"满"}}},
		{"max_connections", map[int][]string{1: {"connections", "max", "max_connections"}}},
		{"NotReady", map[int][]string{1: {"not", "notready", "ready"}}},
		{"10.0.0.1", map[int][]string{1: {"0", "0.0.1", "0.1", "1", "10", "10.0.0.1"}}},
		{"innodb_buffer_pool_size", map[int][]string{1: {"buffer", "buffer_pool_size", "innodb", "innodb_buffer_pool_size", "pool", "pool_size", "size"}}},
		{"max.poll.interval.ms", map[int][]string{1: {"interval", "interval.ms", "max", "max.poll.interval.ms", "ms", "poll", "poll.interval.ms"}}},
		// A single line break between CJK characters does not end the run; a blank line does.
		{"重\n启数据库", map[int][]string{1: {"重", "重启"}, 2: {"启", "启数"}, 3: {"数", "数据"}, 4: {"据", "据库"}, 5: {"库"}}},
		{"重\n\n启 重 \n启", map[int][]string{1: {"重"}, 2: {"启"}, 3: {"重"}, 4: {"启"}}},
		{"/var/log/mysql", map[int][]string{1: {"var"}, 2: {"log"}, 3: {"mysql"}}},
		// Full-width letters and digits fold to ASCII, upper case to lower.
		{"ＭｙＳＱＬ８", map[int][]string{1: {"my", "mysql8", "sql8"}}},
		// Separators take no position; a trailing dot is not part of the word.
		{"Redis内存。end.", map[int][]string{1: {"redis"}, 2: {"内", "内存"}, 3: {"存"}, 4: {"end"}}},
		{"HTTPServer", map[int][]string{1: {"http", "httpserver", "server"}}},
	}
	for _, c := range cases {
		if got := lexemesAt(c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %v, want %v", c.text, got, c.want)
		}
	}
}

func TestLongLexemesAreDropped(t *testing.T) {
	long := strings.Repeat("a", 65)
	if got := lexemesAt(long + " ok"); !reflect.DeepEqual(got, map[int][]string{2: {"ok"}}) {
		t.Fatalf("got %v", got)
	}
}

func TestChunkVectorLiteral(t *testing.T) {
	got := chunkVector("磁盘", "清理", "df -h", "")
	// Title from 1 (A), heading 50 after the title's last position (B), body 50 after that (D).
	want := "'df':103 'h':104 '清':52B '清理':52B '理':53B '盘':2A '磁':1A '磁盘':1A"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestQuoteLexemeEscapes(t *testing.T) {
	if got := quoteLexeme(`it's\x`); got != `'it''s\\x'` {
		t.Fatalf("got %s", got)
	}
	// Quotes and backslashes in user input are separators, so they never reach a lexeme.
	q, ok := parseQuery(`O'Brien \\ 'drop`)
	if !ok || q.all != `('o':* <-> 'brien':*) & 'drop':*` {
		t.Fatalf("got %+v", q)
	}
	if v := chunkVector(`a'b\c`, "", "", ""); v != `'a':1A 'b':2A 'c':3A` {
		t.Fatalf("vector %s", v)
	}
}

func TestParseQuery(t *testing.T) {
	cases := []struct {
		input, all, any string
		terms           []string
	}{
		{"连接数", "('连接' <-> '接数')", "('连接' <-> '接数')", []string{"连接数"}},
		{"磁", "'磁'", "'磁'", []string{"磁"}},
		{"磁盘", "'磁盘'", "'磁盘'", []string{"磁盘"}},
		{"max_conn", "'max_conn':*", "'max_conn':*", []string{"max_conn"}},
		{"NotReady", "'notready':*", "'notready':*", []string{"notready"}},
		{"/var/log", "('var':* <-> 'log':*)", "('var':* <-> 'log':*)", []string{"var", "log"}},
		{"10.0.0.1", "'10.0.0.1':*", "'10.0.0.1':*", []string{"10.0.0.1"}},
		{"Redis内存", "('redis':* <-> '内存')", "('redis':* <-> '内存')", []string{"redis", "内存"}},
		// A CJK pair ends one position before its run does.
		{"内存redis", "('内存' <2> 'redis':*)", "('内存' <2> 'redis':*)", []string{"内存", "redis"}},
		{"MySQL　连接数 打满", "'mysql':* & ('连接' <-> '接数') & '打满'", "'mysql':* | ('连接' <-> '接数') | '打满'", []string{"mysql", "连接数", "打满"}},
		{"ＭａｘＣｏｎｎ", "'maxconn':*", "'maxconn':*", []string{"maxconn"}},
	}
	for _, c := range cases {
		q, ok := parseQuery(c.input)
		if !ok || q.all != c.all || q.any != c.any || !reflect.DeepEqual(q.terms, c.terms) {
			t.Errorf("%q: got %+v", c.input, q)
		}
	}
	if _, ok := parseQuery(" ，。!! / "); ok {
		t.Fatal("punctuation only should not make a query")
	}
	q, _ := parseQuery("a b c d e f g h i j")
	if len(q.phrases) != maxKeywords {
		t.Fatalf("keywords %d, want %d", len(q.phrases), maxKeywords)
	}
}
