package changes

import (
	"crypto/rand"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func osc(nonce, payload string) string { return "\x1b]6973;" + nonce + ";" + payload + "\a" }
func encoded(s string) string          { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestParser(t *testing.T) {
	const nonce = "PICUS123"
	now := time.Now()
	start := osc(nonce, "C;"+encoded("cd /srv && false"))
	end := osc(nonce, "D;1;"+encoded("/srv"))

	t.Run("complete and split at each byte", func(t *testing.T) {
		for split := 0; split <= len(start); split++ {
			p := NewParser(nonce)
			input := "normal output" + start[:split]
			if got := p.Feed([]byte(input), now); len(got) != 0 {
				t.Fatalf("start completed a command: %+v", got)
			}
			p.Feed([]byte(start[split:]), now)
			then := now.Add(time.Second)
			var got []Event
			for i := range len(end) {
				got = append(got, p.Feed([]byte(end[i:i+1]), then)...)
			}
			if len(got) != 1 || got[0].Seq != 1 || got[0].Kind != KindCommand ||
				got[0].Command != "cd /srv && false" || got[0].Cwd != "/srv" ||
				got[0].ExitCode == nil || *got[0].ExitCode != 1 || !got[0].StartedAt.Equal(now) ||
				got[0].EndedAt == nil || !got[0].EndedAt.Equal(then) {
				t.Fatalf("split %d: %+v", split, got)
			}
			if gap := p.Close(then); len(gap) != 0 {
				t.Fatalf("unexpected close event: %+v", gap)
			}
		}
	})

	t.Run("ignore malformed and oversized sequences", func(t *testing.T) {
		p := NewParser(nonce)
		junk := osc("wrong", "C;"+encoded("false")) + osc(nonce, "C;???") +
			osc(nonce, "D;NaN;"+encoded("/")) + osc(nonce, "D;256;"+encoded("/")) +
			osc(nonce, "X;"+encoded("hello"))
		p.Feed([]byte(junk), now)
		p.Feed([]byte("\x1b]6973;"+nonce+";C;"+strings.Repeat("A", MaxPending)), now)
		if len(p.pending) >= MaxPending {
			t.Fatal("oversized sequence was retained")
		}
		p.Feed([]byte("\a"), now)
		got := p.Close(now)
		if len(got) != 1 || got[0].Kind != KindGap || got[0].Gap != GapHookUnavailable {
			t.Fatalf("close: %+v", got)
		}
		p = NewParser(nonce)
		if got := p.Feed([]byte(osc(nonce, "C;"+strings.Repeat("A", MaxPending))+start+end), now); len(got) != 1 {
			t.Fatalf("failed to resync: %+v", got)
		}
	})

	t.Run("mask before truncation and close incomplete", func(t *testing.T) {
		p := NewParser(nonce)
		password := rand.Text()
		cmd := strings.Repeat("x", MaxCommandRunes-17) + " password=" + password
		p.Feed([]byte(osc(nonce, "C;"+encoded(cmd))), now)
		got := p.Close(now.Add(time.Second))
		if len(got) != 1 || got[0].Kind != KindGap || got[0].Gap != GapDisconnected ||
			got[0].EndedAt != nil || got[0].ExitCode != nil || !got[0].StartedAt.Equal(now) {
			t.Fatal("expected an incomplete command gap")
		}
		if !strings.HasSuffix(got[0].Command, " password=[REDACT") || utf8.RuneCountInString(got[0].Command) != MaxCommandRunes {
			t.Fatal("password was not masked before truncation")
		}
	})

	t.Run("end on its own announces an idle hook", func(t *testing.T) {
		p := NewParser(nonce)
		if got := p.Feed([]byte(end), now); len(got) != 0 {
			t.Fatalf("unexpected command: %+v", got)
		}
		if got := p.Close(now); len(got) != 0 {
			t.Fatalf("unexpected gap: %+v", got)
		}
	})
}

func TestBashHook(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	path, err := filepath.Abs("../edge/shellhook.bash")
	if err != nil {
		t.Fatal(err)
	}
	for _, forceOD := range []string{"0", "1"} {
		t.Run("force_od_"+forceOD, func(t *testing.T) {
			script := `
source "$1"
if [[ $2 == 1 ]]; then
    [[ -n $__picus_od ]] || exit 77
    __picus_base64=
fi
__picus_prompt 0
history -s 'printf "测试" && false'
__picus_arm
false
__picus_prompt "$?" || :
`
			cmd := exec.Command(bash, "--noprofile", "--norc", "-c", script, "picus-test", filepath.ToSlash(path), forceOD)
			cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "BASH_ENV=", "PICUS_CAPTURE_NONCE=CI")
			out, err := cmd.CombinedOutput()
			if e, ok := err.(*exec.ExitError); ok && e.ExitCode() == 77 {
				t.Skip("od is not installed")
			}
			if err != nil {
				t.Fatalf("bash hook: %v: %q", err, out)
			}
			p := NewParser("CI")
			got := p.Feed(out, time.Now())
			if len(got) != 1 || got[0].Command != `printf "测试" && false` ||
				got[0].ExitCode == nil || *got[0].ExitCode != 1 || got[0].Cwd == "" {
				t.Fatalf("invalid OSC sample: %q, events: %+v", out, got)
			}
		})
	}
}
