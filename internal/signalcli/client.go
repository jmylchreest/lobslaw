package signalcli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// The methods a client may send. A client is built with one set and can
// never send anything outside it, so the long-running daemon cannot be
// talked into linking a device and the link command cannot send.
const (
	methodSubscribeReceive = "subscribeReceive"
	methodSend             = "send"
	methodSendTyping       = "sendTyping"
	methodSendReceipt      = "sendReceipt"
	methodVersion          = "version"
	methodStartLink        = "startLink"
	methodFinishLink       = "finishLink"

	notificationReceive = "receive"
)

var (
	// daemonMethods is what the supervised account client may send.
	// version is the health probe: it is answered locally, touches no
	// account data and makes no network call.
	daemonMethods = methodSet{
		methodSubscribeReceive: {}, methodSend: {}, methodSendTyping: {},
		methodSendReceipt: {}, methodVersion: {},
	}
	// linkMethods is what `lobslaw signal link` may send, and nothing else.
	linkMethods = methodSet{methodStartLink: {}, methodFinishLink: {}}
)

type methodSet map[string]struct{}

// ErrMethodNotAllowed is returned, before anything is written, for a
// method outside the client's set.
var ErrMethodNotAllowed = errors.New("signal-cli method not allowed")

// ErrClosed means signal-cli's output ended: the child exited or its
// pipes were closed. Calls in flight and later calls fail with it.
var ErrClosed = errors.New("signal-cli connection closed")

// RPCError is a JSON-RPC error object signal-cli returned for a call.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	return "signal-cli: " + strconv.Itoa(e.Code) + ": " + e.Message
}

// Stats counts inbound frames that were dropped, by reason. None of
// them is ever acted on.
type Stats struct {
	Oversized  uint64 // longer than MaxFrameBytes
	Malformed  uint64 // not a well-formed JSON-RPC 2.0 frame, or an envelope that failed validation
	Unmatched  uint64 // a reply whose id has no call waiting
	Unexpected uint64 // a well-formed frame this client has no use for
}

// Client speaks signal-cli's JSON-RPC: one JSON object per line on the
// child's stdin, one per line back on its stdout.
type Client struct {
	methods methodSet
	// account, when set, is the only account a received message may be for.
	account string
	log     *slog.Logger

	// writes hands lines to writeLoop, the only writer of stdin.
	writes chan write

	nextID atomic.Uint64

	mu      sync.Mutex
	pending map[uint64]chan reply
	err     error

	events chan Envelope
	done   chan struct{}
	// quit unblocks a reader waiting on a consumer that has gone.
	quit     chan struct{}
	quitOnce sync.Once

	oversized, malformed, unmatched, unexpected atomic.Uint64
	// oversizedLog keeps a stream of oversized frames to one warning a minute.
	oversizedLog logLimit
}

type reply struct {
	result json.RawMessage
	err    error
}

type write struct {
	line []byte
	errc chan error
}

func newClient(r io.Reader, w io.Writer, methods methodSet, account string, log *slog.Logger) *Client {
	if log == nil {
		log = slog.Default()
	}
	c := &Client{
		methods: methods,
		account: account,
		log:     log,
		writes:  make(chan write),
		pending: make(map[uint64]chan reply),
		events:  make(chan Envelope, eventBuffer),
		done:    make(chan struct{}),
		quit:    make(chan struct{}),

		oversizedLog: logLimit{limit: 1, window: time.Minute},
	}
	go c.readLoop(r)
	go c.writeLoop(w)
	return c
}

// NewLinkClient is the client `lobslaw signal link` uses: it may send
// startLink and finishLink only.
func NewLinkClient(r io.Reader, w io.Writer, log *slog.Logger) *Client {
	return newClient(r, w, linkMethods, "", log)
}

// Events delivers received envelopes, already size-checked and
// validated. It is closed when the connection ends. A consumer that
// stops draining it stalls the reader, and with it every reply, so
// handle envelopes elsewhere and keep reading.
func (c *Client) Events() <-chan Envelope { return c.events }

// Done is closed when signal-cli's output ends.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err is why the connection ended, or nil while it is open.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Abandon tells the reader nobody will drain Events again, so envelopes
// still arriving are discarded instead of blocking it. It does not end
// the connection: the reader runs on until signal-cli's output ends.
func (c *Client) Abandon() {
	c.quitOnce.Do(func() { close(c.quit) })
}

// Stats reports dropped inbound frames.
func (c *Client) Stats() Stats {
	return Stats{
		Oversized:  c.oversized.Load(),
		Malformed:  c.malformed.Load(),
		Unmatched:  c.unmatched.Load(),
		Unexpected: c.unexpected.Load(),
	}
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Call sends method with params and decodes the result into out, which
// may be nil. params must marshal to a JSON object, or be nil. A context
// without a deadline gets DefaultCallTimeout. Call returns when ctx ends
// even if signal-cli has stopped reading its input, but a request
// already handed to the writer may still reach signal-cli afterwards.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	if _, ok := c.methods[method]; !ok {
		return fmt.Errorf("%w: %q", ErrMethodNotAllowed, method)
	}
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("signal-cli %s: encode params: %w", method, err)
		}
		// One object, so a request can never become a batch or carry
		// positional arguments signal-cli would read differently.
		if len(b) == 0 || b[0] != '{' {
			return fmt.Errorf("signal-cli %s: params must be a JSON object", method)
		}
		raw = b
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultCallTimeout)
		defer cancel()
	}

	id := c.nextID.Add(1)
	line, err := json.Marshal(request{JSONRPC: "2.0", ID: id, Method: method, Params: raw})
	if err != nil {
		return fmt.Errorf("signal-cli %s: encode: %w", method, err)
	}
	line = append(line, '\n')

	ch := make(chan reply, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.pending[id] = ch
	c.mu.Unlock()
	defer c.forget(id)

	errc := make(chan error, 1)
	select {
	case c.writes <- write{line: line, errc: errc}:
	case <-c.done:
		return c.Err()
	case <-ctx.Done():
		return fmt.Errorf("signal-cli %s: %w", method, ctx.Err())
	}
	for {
		select {
		case err := <-errc:
			if err != nil {
				return fmt.Errorf("signal-cli %s: write: %w", method, err)
			}
			errc = nil
		case r := <-ch:
			if r.err != nil {
				return r.err
			}
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(r.result, out); err != nil {
				return fmt.Errorf("signal-cli %s: decode result: %w", method, err)
			}
			return nil
		case <-ctx.Done():
			return fmt.Errorf("signal-cli %s: %w", method, ctx.Err())
		}
	}
}

// writeLoop owns stdin. A child that stops reading blocks this goroutine
// alone, never a caller: Call waits on its context while it waits here.
// Closing stdin unblocks the write in progress.
func (c *Client) writeLoop(w io.Writer) {
	for {
		select {
		case req := <-c.writes:
			_, err := w.Write(req.line)
			req.errc <- err
		case <-c.done:
			return
		}
	}
}

func (c *Client) forget(id uint64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// readLoop owns stdout until it ends. Each line is capped at
// MaxFrameBytes and read into a fixed buffer, so an oversized or
// endless line costs no allocation; it is skipped to its newline.
func (c *Client) readLoop(r io.Reader) {
	br := bufio.NewReaderSize(r, MaxFrameBytes)
	var err error
	for {
		var line []byte
		line, err = br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			c.oversized.Add(1)
			if ok, dropped := c.oversizedLog.allow(); ok {
				c.log.Warn("signal-cli: dropped an oversized frame", "limit_bytes", MaxFrameBytes, "suppressed", dropped)
			}
			if err = skipLine(br); err != nil {
				break
			}
			continue
		}
		if err != nil {
			// A final line without a newline is a frame cut short by the
			// child's exit, not one to act on.
			if len(line) > 0 {
				c.malformed.Add(1)
			}
			break
		}
		c.handleFrame(bytes.TrimSpace(line))
	}
	c.close(err)
}

func skipLine(br *bufio.Reader) error {
	for {
		_, err := br.ReadSlice('\n')
		if !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
}

func (c *Client) close(cause error) {
	if cause == nil || errors.Is(cause, io.EOF) {
		cause = ErrClosed
	} else {
		cause = fmt.Errorf("%w: %w", ErrClosed, cause)
	}
	c.mu.Lock()
	c.err = cause
	pending := c.pending
	c.pending = make(map[uint64]chan reply)
	c.mu.Unlock()
	for _, ch := range pending {
		ch <- reply{err: cause}
	}
	close(c.events)
	close(c.done)
}

// frame is every member a JSON-RPC 2.0 message may have. Anything else
// at the top level fails decoding.
type frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

func (c *Client) handleFrame(line []byte) {
	if len(line) == 0 {
		return
	}
	// An object only: a batch array is never something this client sent for.
	var f frame
	if err := strictUnmarshal(line, &f); err != nil {
		c.drop(&c.malformed, "undecodable frame")
		return
	}
	if f.JSONRPC != "2.0" {
		c.drop(&c.malformed, "not JSON-RPC 2.0")
		return
	}
	hasID := len(f.ID) > 0 && !bytes.Equal(f.ID, []byte("null"))
	switch {
	case f.Method != "" && !hasID:
		c.handleNotification(f)
	case f.Method == "" && hasID:
		c.handleReply(f)
	case f.Method != "" && hasID:
		// A request from the child: this client serves nothing.
		c.drop(&c.unexpected, "request from signal-cli")
	default:
		c.drop(&c.malformed, "neither a reply nor a notification")
	}
}

func (c *Client) handleReply(f frame) {
	id, err := strconv.ParseUint(string(f.ID), 10, 64)
	if err != nil {
		// Ids this client sends are plain unsigned integers; a string or
		// fraction can only be a forgery or a confusion.
		c.drop(&c.malformed, "reply id is not an unsigned integer")
		return
	}
	hasResult := len(f.Result) > 0
	if hasResult == (f.Error != nil) {
		c.drop(&c.malformed, "reply needs exactly one of result and error")
		return
	}
	c.mu.Lock()
	ch, ok := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if !ok {
		c.drop(&c.unmatched, "reply to no pending call")
		return
	}
	if f.Error != nil {
		ch <- reply{err: f.Error}
		return
	}
	ch <- reply{result: f.Result}
}

func (c *Client) handleNotification(f frame) {
	if f.Method != notificationReceive {
		c.drop(&c.unexpected, "unknown notification")
		return
	}
	received := time.Now()
	env, err := decodeReceive(f.Params, c.account)
	if errors.Is(err, errUndecryptable) {
		c.drop(&c.unexpected, err.Error())
		return
	}
	if err != nil {
		c.drop(&c.malformed, err.Error())
		return
	}
	env.Received = received
	select {
	case c.events <- env:
	case <-c.quit:
	}
}

func (c *Client) drop(counter *atomic.Uint64, reason string) {
	counter.Add(1)
	c.log.Debug("signal-cli: dropped an inbound frame", "reason", reason)
}
