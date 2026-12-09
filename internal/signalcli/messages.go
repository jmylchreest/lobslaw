package signalcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
)

// NewClient is the supervised account's client on r and w: it may send
// only the daemon's methods, and accepts received messages for account
// only. The supervisor builds one per child; tests drive one over pipes.
func NewClient(r io.Reader, w io.Writer, account string, log *slog.Logger) *Client {
	return newClient(r, w, daemonMethods, account, log)
}

// IsACI reports whether s is an account identity as signal-cli prints
// one: a canonical lowercase UUID.
func IsACI(s string) bool { return validUUID(s) }

// Subscribe asks signal-cli to start receiving. Until it is called, in
// --receive-mode=manual, messages stay on Signal's server; afterwards
// each one arrives on Events.
func (c *Client) Subscribe(ctx context.Context) error {
	var id uint64
	return c.Call(ctx, methodSubscribeReceive, nil, &id)
}

// Send sends message to recipient, an ACI or an E.164 number, and
// returns its timestamp, which is how Signal names the message: a reply
// that quotes it carries the same value. signal-cli sends a long message
// as a text attachment, as Signal's own apps do.
func (c *Client) Send(ctx context.Context, recipient, message string) (int64, error) {
	if err := checkRecipient(recipient); err != nil {
		return 0, err
	}
	if message == "" {
		return 0, errors.New("signal-cli send: empty message")
	}
	var res sendResult
	if err := c.Call(ctx, methodSend, struct {
		Recipient []string `json:"recipient"`
		Message   string   `json:"message"`
	}{[]string{recipient}, message}, &res); err != nil {
		return 0, err
	}
	return res.Timestamp, res.err()
}

// SendTyping shows recipient that a reply is being written. Signal's
// apps clear it after about fifteen seconds, or when a message arrives.
func (c *Client) SendTyping(ctx context.Context, recipient string) error {
	if err := checkRecipient(recipient); err != nil {
		return err
	}
	return c.Call(ctx, methodSendTyping, struct {
		Recipient []string `json:"recipient"`
	}{[]string{recipient}}, nil)
}

// SendReceipt marks the message recipient sent at timestamp as read.
func (c *Client) SendReceipt(ctx context.Context, recipient string, timestamp int64) error {
	if err := checkRecipient(recipient); err != nil {
		return err
	}
	if timestamp <= 0 {
		return errors.New("signal-cli sendReceipt: no message timestamp")
	}
	return c.Call(ctx, methodSendReceipt, struct {
		Recipient       string  `json:"recipient"`
		TargetTimestamp []int64 `json:"targetTimestamp"`
		Type            string  `json:"type"`
	}{recipient, []int64{timestamp}, "read"}, nil)
}

// checkRecipient refuses anything but an ACI or a number, so nothing
// signal-cli would read as an option or a group reaches it as one.
func checkRecipient(r string) error {
	if !validUUID(r) && !validAccount(r) {
		return fmt.Errorf("signal-cli: recipient %q is neither an ACI nor an E.164 number", r)
	}
	return nil
}

// sendResult is the part of send's result that says whether it reached
// the recipient: signal-cli answers a call that failed for its one
// recipient with a result, not an error.
type sendResult struct {
	Timestamp int64 `json:"timestamp"`
	Results   []struct {
		Type string `json:"type"`
	} `json:"results"`
}

func (r sendResult) err() error {
	for _, res := range r.Results {
		if res.Type != "" && res.Type != "SUCCESS" {
			return fmt.Errorf("signal-cli send: %s", res.Type)
		}
	}
	return nil
}
