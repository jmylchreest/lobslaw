package mailbox

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// nestedMail builds a message whose multipart/mixed containers nest levels deep around one text part.
func nestedMail(levels int) []byte {
	var b strings.Builder
	b.WriteString("From: alice@example.com\r\nMessage-ID: <n@example.com>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=b0\r\n\r\n")
	for i := range levels {
		fmt.Fprintf(&b, "--b%d\r\n", i)
		if i+1 < levels {
			fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=b%d\r\n\r\n", i+1)
		} else {
			b.WriteString("Content-Type: text/plain\r\n\r\ndeep\r\n")
		}
	}
	for i := levels - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "--b%d--\r\n", i)
	}
	return []byte(b.String())
}

func TestParseMessageRejectsDeepNestingQuickly(t *testing.T) {
	t.Parallel()
	raw := nestedMail(3000)
	start := time.Now()
	_, err := ParseMessage(raw)
	if !errors.Is(err, ErrTooComplex) {
		t.Fatalf("err = %v, want ErrTooComplex", err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("rejecting took %v", d)
	}
}

func TestParseMessageNestingLimit(t *testing.T) {
	t.Parallel()
	if msg, err := ParseMessage(nestedMail(maxDepth)); err != nil || msg.Text != "deep" {
		t.Fatalf("at the limit: text %q, err %v", msg.Text, err)
	}
	if _, err := ParseMessage(nestedMail(maxDepth + 1)); !errors.Is(err, ErrTooComplex) {
		t.Fatalf("over the limit: err = %v", err)
	}
}

func TestParseMessageCountsContainersTowardPartCap(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("From: alice@example.com\r\nMessage-ID: <w@example.com>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=o\r\n\r\n")
	for i := range maxParts + 1 {
		fmt.Fprintf(&b, "--o\r\nContent-Type: multipart/mixed; boundary=i%d\r\n\r\n--i%d--\r\n", i, i)
	}
	b.WriteString("--o--\r\n")
	if _, err := ParseMessage([]byte(b.String())); !errors.Is(err, ErrTooComplex) {
		t.Fatalf("err = %v, want ErrTooComplex", err)
	}
}

func BenchmarkParseMessageMultipart(b *testing.B) {
	raw := rawMail("From: alice@example.com\nMessage-ID: <m@example.com>\nMIME-Version: 1.0\nContent-Type: multipart/mixed; boundary=b1\n",
		"--b1\nContent-Type: multipart/alternative; boundary=b2\n\n--b2\nContent-Type: text/plain\n\nCafe tomorrow?\n--b2\nContent-Type: text/html\n\n<p>Cafe tomorrow?</p>\n--b2--\n--b1\nContent-Type: application/pdf\nContent-Disposition: attachment; filename=quote.pdf\n\nJVBERi0=\n--b1--\n")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ParseMessage(raw); err != nil {
			b.Fatal(err)
		}
	}
}
