package signalcli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"testing"
)

const (
	testAccount = "+447700900123"
	testACI     = "6d3c1a2b-0f4e-4c5d-9a8b-7c6d5e4f3a2b"
)

var discard = slog.New(slog.DiscardHandler)

// fakeCLI is a signal-cli on in-process pipes. It records every request
// that reaches its stdin and answers through answer, which may write
// any frames it likes, or nothing.
type fakeCLI struct {
	stdinR  *io.PipeReader
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter

	// ignoreEOF keeps the fake running after its stdin closes, as a
	// wedged child would, so only Kill ends it.
	ignoreEOF bool
	// readLimit, when set, is how many lines the fake reads before it
	// stops reading stdin altogether, as a hung JVM does; only Kill ends it.
	readLimit int
	answer    func(f *fakeCLI, req fakeRequest)

	mu       sync.Mutex
	requests []fakeRequest
	raw      [][]byte

	exitOnce sync.Once
	exited   chan struct{}
	killOnce sync.Once
	killed   chan struct{}
}

type fakeRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func newFakeCLI(answer func(f *fakeCLI, req fakeRequest)) *fakeCLI {
	f := &fakeCLI{answer: answer, exited: make(chan struct{}), killed: make(chan struct{})}
	f.stdinR, f.stdinW = io.Pipe()
	f.stdoutR, f.stdoutW = io.Pipe()
	return f
}

// start serves stdin until EOF (or Kill, with ignoreEOF).
func (f *fakeCLI) start() *Child {
	go f.serve()
	return &Child{
		Stdin:  f.stdinW,
		Stdout: f.stdoutR,
		Wait: func() error {
			<-f.exited
			return nil
		},
		Kill: f.kill,
	}
}

func (f *fakeCLI) kill() {
	f.killOnce.Do(func() { close(f.killed) })
	f.exit()
}

func (f *fakeCLI) serve() {
	sc := bufio.NewScanner(f.stdinR)
	sc.Buffer(nil, MaxFrameBytes)
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		var req fakeRequest
		_ = json.Unmarshal(line, &req)
		f.mu.Lock()
		f.raw = append(f.raw, line)
		f.requests = append(f.requests, req)
		read := len(f.raw)
		f.mu.Unlock()
		if f.answer != nil {
			f.answer(f, req)
		}
		if read == f.readLimit {
			<-f.killed
			break
		}
	}
	if f.ignoreEOF {
		<-f.killed
	}
	f.exit()
}

func (f *fakeCLI) exit() {
	f.exitOnce.Do(func() {
		_ = f.stdoutW.Close()
		_ = f.stdinR.Close()
		close(f.exited)
	})
}

// write sends one raw line on stdout.
func (f *fakeCLI) write(line string) {
	_, _ = io.WriteString(f.stdoutW, line+"\n")
}

func (f *fakeCLI) reply(req fakeRequest, result string) {
	f.write(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":` + result + `}`)
}

func (f *fakeCLI) methods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.requests))
	for i, r := range f.requests {
		out[i] = r.Method
	}
	return out
}

func (f *fakeCLI) rawLines() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte(nil), f.raw...)
}

// answerVersion answers every request with a version result, as a
// healthy child answers the health probe.
func answerVersion(f *fakeCLI, req fakeRequest) {
	f.reply(req, `{"version":"0.14.11"}`)
}

// newDaemonClient wires a daemon client to a fake that never answers on
// its own; tests drive it.
func newDaemonClient(t *testing.T, answer func(*fakeCLI, fakeRequest)) (*Client, *fakeCLI) {
	t.Helper()
	f := newFakeCLI(answer)
	child := f.start()
	c := newClient(child.Stdout, child.Stdin, daemonMethods, testAccount, discard)
	t.Cleanup(func() {
		c.Abandon()
		_ = child.Stdin.Close()
		<-c.Done()
	})
	return c, f
}

// receiveFrame is a subscription notification carrying envelope.
func receiveFrame(account, envelope string) string {
	return `{"jsonrpc":"2.0","method":"receive","params":{"subscription":0,"result":{"account":` +
		strconv.Quote(account) + `,"envelope":` + envelope + `}}}`
}

func textEnvelope(body string) string {
	return `{"source":"` + testACI + `","sourceNumber":"+447700900999","sourceUuid":"` + testACI +
		`","sourceName":"Owner","sourceDevice":1,"timestamp":1765200000000,"serverReceivedTimestamp":1765200000100,` +
		`"dataMessage":{"timestamp":1765200000000,"message":` + strconv.Quote(body) + `,"expiresInSeconds":0,"viewOnce":false}}`
}

// spawnerOf returns a Spawner handing out fakes from next, recording args.
type fakeSpawner struct {
	mu    sync.Mutex
	args  [][]string
	fakes []*fakeCLI
	next  func() *fakeCLI
	err   error
}

func (s *fakeSpawner) spawn(_ context.Context, args []string) (*Child, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.args = append(s.args, args)
	if s.err != nil {
		return nil, s.err
	}
	f := s.next()
	s.fakes = append(s.fakes, f)
	return f.start(), nil
}

func (s *fakeSpawner) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.args)
}

func (s *fakeSpawner) fake(i int) *fakeCLI {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fakes[i]
}
