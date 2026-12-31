package turn

import (
	"maps"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/logging"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

// keyMarker builds the marker at run time, so secret scanners stay quiet.
func keyMarker(edge string) string { return "-----" + edge + " PRIVATE " + "KEY-----" }

var keyLine = strings.Repeat("Ab3+", 16)

// checkShown compares what an owner sees, and that hiding is reported.
func checkShown(t *testing.T, in, want string) {
	t.Helper()
	got, hidden := OwnerText(in)
	if got != want {
		t.Errorf("shown text\n in   %s\n got  %s\n want %s", in, got, want)
	}
	if hidden != (in != want) {
		t.Errorf("hidden parts reported %v for %s", hidden, in)
	}
}

func TestOwnerReadsEverythingBesideASecret(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"value alone", `TOKEN=SECRET`, `TOKEN=[REDACTED]`},
		{"then a semicolon", `TOKEN=SECRET;list files`, `TOKEN=[REDACTED];list files`},
		{"then a pipe", `TOKEN=SECRET|sort`, `TOKEN=[REDACTED]|sort`},
		{"then and", `TOKEN=SECRET&&list files`, `TOKEN=[REDACTED]&&list files`},
		{"then a write to a file", `TOKEN=SECRET>out.txt`, `TOKEN=[REDACTED]>out.txt`},
		{"then a bracket", `(TOKEN=SECRET)`, `(TOKEN=[REDACTED])`},
		{"then a comma", `token=SECRET,colour=red`, `token=[REDACTED],colour=red`},
		{"then a new line", "TOKEN=SECRET\nlist files", "TOKEN=[REDACTED]\nlist files"},
		{"then an escape", `TOKEN=SECRET\nlist files`, `TOKEN=[REDACTED]\nlist files`},
		{"then a blank", `run --token=SECRET --colour=red`, `run --token=[REDACTED] --colour=red`},
		{"colon and blank", `password: SECRET in the hall`, `password: [REDACTED] in the hall`},

		{"double quotes", `TOKEN="SECRET" list files`, `TOKEN="[REDACTED]" list files`},
		{"single quotes", `TOKEN='SECRET' list files`, `TOKEN='[REDACTED]' list files`},
		{"quoted words", `TOKEN="SECRET two; three"`, `TOKEN="[REDACTED] two; three"`},
		{"after a closing quote", `say "token="; list files | sort; say "x"`, `say "token="; list files | sort; say "x"`},
		{"JSON", `send '{"token":"SECRET", "level":42}' home`, `send '{"token":"[REDACTED]", "level":42}' home`},
		{"JSON with blanks", `{"note":"a=b","token": "SECRET"}`, `{"note":"a=b","token": "[REDACTED]"}`},
		{"JSON in escaped quotes", `send "{\"password\": \"SECRET\"}" home`, `send "{\"password\": \"[REDACTED]\"}" home`},

		{"command as the value", `TOKEN=$(read file | sort)`, `TOKEN=$(read file | sort)`},
		{"backquoted command as the value", "TOKEN=`read file`", "TOKEN=`read file`"},
		{"command inside a value", `TOKEN="SECRET$(read file)"`, `TOKEN="[REDACTED]$(read file)"`},
		{"secret inside a command", `TOKEN=$(read --password=SECRET file)`, `TOKEN=$(read --password=[REDACTED] file)`},
		{"variable as the value", `TOKEN=$OTHER list`, `TOKEN=$OTHER list`},

		{"bearer header", `get -H "Authorization: Bearer SECRET" x | sort`, `get -H "Authorization: Bearer [REDACTED]" x | sort`},
		{"bearer value joined to its name", `authorization=Bearer LONG; list`, `authorization=Bearer [REDACTED]; list`},
		{"key header", `get --header="X-Api-Key: SECRET" x`, `get --header="X-Api-Key: [REDACTED]" x`},
		{"cookie header", `get -H 'Cookie: sid=SECRET; b=2' x`, `get -H 'Cookie: [REDACTED]; b=2' x`},
		{"bearer alone", `Bearer LONG; list`, `Bearer [REDACTED]; list`},
		{"sign-in in a link", `get https://LOGIN@example.test/a | sort`, `get https://[REDACTED]@example.test/a | sort`},
		{"value in a link", `get https://example.test/a?token=SECRET&b=2;list`, `get https://example.test/a?token=[REDACTED]&b=2;list`},

		{"key", "save BEGIN\nLINE\nLINE\nEND\nlist files", "save BEGIN\n[REDACTED]\nEND\nlist files"},
		{"key with written line breaks", `save "BEGIN\nLINE\nLINE\nEND\n"; list`, `save "BEGIN\n[REDACTED]\nEND\n"; list`},
		{"named key", `private_key="BEGIN\nLINE\nEND"`, `private_key="BEGIN\n[REDACTED]\nEND"`},
		{"command inside a key", "BEGIN\nLINE\nlist files\nEND", "BEGIN\n[REDACTED]\nlist files\nEND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fill := strings.NewReplacer("SECRET", fixtureSecret("value"), "LOGIN", "ann:"+fixtureSecret("value"), "LONG", strings.Repeat("Ab3", 12), "BEGIN", keyMarker("BEGIN"), "LINE", keyLine, "END", keyMarker("END"))
			checkShown(t, fill.Replace(tc.in), fill.Replace(tc.want))
		})
	}
}

func TestOwnerTextShownInFull(t *testing.T) {
	t.Parallel()
	begin, end := keyMarker("BEGIN"), keyMarker("END")
	for _, tc := range []struct{ name, text string }{
		{"nothing", ""},
		{"ordinary command", "list files | sort"},
		{"ordinary words", "tokens: 5, the basic plan, 日本語"},
		{"already hidden", `token=[REDACTED]; password="[REDACTED]"`},
		{"user name and ID", `Remove user_id=ann, user_name: Ann-1 and {"user_id":"42"}`},
		{"page ID", "Remove page 0198c5de-aaaa-7bbb-8ccc-0123456789ab"},
		{"list of numbers", "Remove 4111 1111 1111 1111"},
		{"function call", `run -c "token=fetch(1); token = Fetch-2(1)"`},
		{"word after a name", "password: list files"},
		{"path after a name", "password: ./List-1 files"},
		{"word after bearer", "bearer List-1 files"},
		{"empty value", "TOKEN= List-1 files"},
		{"name in an assignment", "X=token: List-1 files"},
		{"name in a file name", "> token: List-1 files"},
		{"name after a quoted blank", `X="a "token: List-1 files`},
		{"name after a single-quoted blank", `X='a b'-token: List-1 files`},
		{"name after an escaped blank", `X=a\ token: List-1 files`},
		{"name in quotes", `X="token": "List-1" files`},
		{"name after a command", "X=$(read a)-token: List-1 files"},
		{"word between key markers", begin + "\nlist\n" + end},
		{"path between key markers", begin + "\n/usr/bin/List-1\n" + end},
		{"words after a key marker", begin + " list files | sort"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkShown(t, tc.text, tc.text)
		})
	}
}

func TestOwnerNeverSeesKnownSecretShapes(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("Ab3", 12)
	for _, tc := range []struct{ name, text, secret string }{
		{"provider token", "use " + "gh" + "p_" + long, long},
		{"service key", "use " + "s" + "k-" + long, long},
		{"chat token", "use " + "xo" + "xb-" + long, long},
		{"bot path", "https://example.test/bot" + "12345:" + long + "/send", long},
		{"bot token", "use " + "123456:" + long, long},
		{"card number", "pay with 4" + strings.Repeat("1", 15), strings.Repeat("1", 15)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if strings.Contains(logging.SanitizeText(tc.text), tc.secret) {
				t.Fatal("logs show this, so it proves nothing here")
			}
			got, hidden := OwnerText(tc.text + "; list files")
			if strings.Contains(got, tc.secret) || !hidden || !strings.HasSuffix(got, "; list files") {
				t.Errorf("hidden parts reported %v for %s", hidden, got)
			}
		})
	}
}

func TestParametersReportHiddenParts(t *testing.T) {
	t.Parallel()
	secret := fixtureSecret("value")
	for _, tc := range []struct {
		name         string
		params, want map[string]string
		hidden       bool
	}{
		{"no parameters", nil, nil, false},
		{"nothing hidden", map[string]string{"target": "light.kitchen", "user_id": "ann"}, map[string]string{"target": "light.kitchen", "user_id": "ann"}, false},
		{"empty secret", map[string]string{"password": ""}, map[string]string{"password": ""}, false},
		{"whole value", map[string]string{"target": "light.kitchen", "api_key": secret + " two"}, map[string]string{"target": "light.kitchen", "api_key": "[REDACTED]"}, true},
		{"part of a value", map[string]string{"command": "TOKEN=" + secret + " list"}, map[string]string{"command": "TOKEN=[REDACTED] list"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			op := &pb.TaskOperation{HasHiddenParts: !tc.hidden}
			if err := ProjectTaskOperation(op, &pb.PreparedToolCall{Params: tc.params}); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(op.Parameters, tc.want) || op.HasHiddenParts != tc.hidden {
				t.Errorf("got %v, hidden %v, want %v, hidden %v", op.Parameters, op.HasHiddenParts, tc.want, tc.hidden)
			}
		})
	}
}

func FuzzOwnerText(f *testing.F) {
	for _, seed := range []string{`TOKEN="a b"; list`, `{"password": "A-1"}`, keyMarker("BEGIN") + "\n" + keyLine, "https://a:b@c/?token=`d`"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		got, hidden := OwnerText(text)
		if hidden != (got != text) {
			t.Fatalf("%q shown as %q, hidden parts reported %v", text, got, hidden)
		}
		rest := text
		for part := range strings.SplitSeq(got, "[REDACTED]") {
			_, after, found := strings.Cut(rest, part)
			if !found {
				t.Fatalf("%q shows %q, which is not in it", text, part)
			}
			rest = after
		}
	})
}
