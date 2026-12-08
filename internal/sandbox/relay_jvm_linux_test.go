//go:build linux

package sandbox

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testAuth = "Basic Z2F0ZXdheS9zaWduYWw6c2VjcmV0"

func TestForwardHeadAddsCredentialsOnlyToABareConnect(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		in, want string
	}{
		"bare connect": {
			"CONNECT chat.signal.org:443 HTTP/1.1\r\nHost: chat.signal.org:443\r\n\r\n",
			"CONNECT chat.signal.org:443 HTTP/1.1\r\nHost: chat.signal.org:443\r\nProxy-Authorization: " + testAuth + "\r\n\r\n",
		},
		"connect with its own credentials": {
			"CONNECT a:443 HTTP/1.1\r\nproxy-authorization: Basic b3RoZXI6eA==\r\n\r\n",
			"CONNECT a:443 HTTP/1.1\r\nproxy-authorization: Basic b3RoZXI6eA==\r\n\r\n",
		},
		"plain http request": {
			"GET http://a/ HTTP/1.1\r\nHost: a\r\n\r\n",
			"GET http://a/ HTTP/1.1\r\nHost: a\r\n\r\n",
		},
	}
	for name, tc := range cases {
		var out bytes.Buffer
		rest, err := forwardHead(strings.NewReader(tc.in+"TLS"), &out, testAuth)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if out.String() != tc.want {
			t.Errorf("%s: forwarded\n%q\nwant\n%q", name, out.String(), tc.want)
		}
		// Bytes after the head, read ahead into the buffer, are not lost.
		if tail, _ := io.ReadAll(rest); string(tail) != "TLS" {
			t.Errorf("%s: rest = %q, want the bytes after the head", name, tail)
		}
	}
}

func TestForwardHeadRefusesAnOversizedOrUnfinishedHead(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]string{
		"oversized":  "CONNECT a:443 HTTP/1.1\r\nX: " + strings.Repeat("a", relayHeadMax) + "\r\n\r\n",
		"unfinished": "CONNECT a:443 HTTP/1.1\r\nHost: a",
	} {
		var out bytes.Buffer
		if _, err := forwardHead(strings.NewReader(in), &out, testAuth); err == nil {
			t.Errorf("%s: forwarded", name)
		}
		if out.Len() != 0 {
			t.Errorf("%s: wrote %d bytes upstream before refusing", name, out.Len())
		}
	}
}

func TestWithJVMProxyAppendsToTheParentsOptions(t *testing.T) {
	t.Parallel()
	props := "-Dhttps.proxyHost=127.0.0.1 -Dhttps.proxyPort=9 -Dhttp.proxyHost=127.0.0.1 -Dhttp.proxyPort=9"
	got := withJVMProxy([]string{"PATH=/bin", "JAVA_TOOL_OPTIONS=-XX:-UsePerfData"}, 9)
	want := []string{"PATH=/bin", "JAVA_TOOL_OPTIONS=-XX:-UsePerfData " + props}
	if !slices.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
	if got := withJVMProxy([]string{"PATH=/bin"}, 9); !slices.Equal(got, []string{"PATH=/bin", "JAVA_TOOL_OPTIONS=" + props}) {
		t.Errorf("env without options = %q", got)
	}
}

// A JVM-mode relay hands the upstream a CONNECT with the credentials
// added, then carries the tunnel's bytes both ways untouched.
// A JVM reads no proxy variable, so a JVM target is left none: the role's
// secret stays with the relay, which adds it.
func TestWithoutProxyEnvDropsTheCredentials(t *testing.T) {
	t.Parallel()
	env := withoutProxyEnv([]string{
		"PATH=/usr/bin",
		"HTTPS_PROXY=unix:///run/egress.sock?role=r&secret=s3cret",
		"http_proxy=unix:///run/egress.sock?role=r&secret=s3cret",
		"NODE_USE_ENV_PROXY=1",
		"JAVA_TOOL_OPTIONS=-Xmx64m",
	})
	if !slices.Equal(env, []string{"PATH=/usr/bin", "JAVA_TOOL_OPTIONS=-Xmx64m"}) {
		t.Fatalf("env %q", env)
	}
}

func TestJVMRelayAuthenticatesTheTunnel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "egress.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	gotHead := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		br := bufio.NewReader(c)
		var head strings.Builder
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			head.WriteString(line)
			if line == "\r\n" {
				break
			}
		}
		gotHead <- head.String()
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
		_, _ = io.Copy(c, br)
	}()

	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = serveRelay(tcp, path, testAuth)
	}()
	t.Cleanup(func() { _ = tcp.Close(); <-stopped })

	c, err := net.Dial("tcp4", tcp.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := io.WriteString(c, "CONNECT chat.signal.org:443 HTTP/1.1\r\nHost: chat.signal.org:443\r\n\r\nhello"); err != nil {
		t.Fatal(err)
	}
	if err := c.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	if head := <-gotHead; !strings.Contains(head, "\r\nProxy-Authorization: "+testAuth+"\r\n") {
		t.Errorf("upstream saw no credentials:\n%q", head)
	}
	if want := "HTTP/1.1 200 OK\r\n\r\nhello"; string(reply) != want {
		t.Errorf("tunnel returned %q, want %q", reply, want)
	}
}
