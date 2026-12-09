package signalcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Envelope is one received Signal message, as far as lobslaw reads it.
// Members it does not name are ignored, so a newer signal-cli adding
// fields does not stop delivery; the members it does name are checked.
type Envelope struct {
	// SourceUUID is the sender's ACI, the stable identity: numbers
	// change and can be hidden, the ACI does not.
	SourceUUID   string       `json:"sourceUuid"`
	SourceNumber string       `json:"sourceNumber"`
	SourceName   string       `json:"sourceName"`
	SourceDevice int          `json:"sourceDevice"`
	Timestamp    int64        `json:"timestamp"`
	DataMessage  *DataMessage `json:"dataMessage"`

	// Received is when this node read the notification from signal-cli,
	// before it waited in Events.
	Received time.Time `json:"-"`
}

// DataMessage is the content of an ordinary message.
type DataMessage struct {
	Timestamp int64      `json:"timestamp"`
	Message   string     `json:"message"`
	GroupInfo *GroupInfo `json:"groupInfo"`
	Quote     *Quote     `json:"quote"`
}

// Quote is present when a message replies to an earlier one.
type Quote struct {
	// ID is the quoted message's timestamp, as its sender's Send gave it.
	ID int64 `json:"id"`
}

// GroupInfo is present when a message was sent to a group.
type GroupInfo struct {
	GroupID string `json:"groupId"`
}

// receiveParams is a subscription's notification: signal-cli wraps each
// received message as {"subscription": N, "result": {...}}.
type receiveParams struct {
	Subscription *uint64         `json:"subscription"`
	Result       json.RawMessage `json:"result"`
}

type receiveResult struct {
	Account  string          `json:"account"`
	Envelope json.RawMessage `json:"envelope"`
	// Exception is set when signal-cli could not decrypt the message.
	Exception json.RawMessage `json:"exception"`
}

// errUndecryptable marks a well-formed notification for a message
// signal-cli could not decrypt; it is counted as unexpected, not malformed.
var errUndecryptable = errors.New("signal-cli could not decrypt the message")

// decodeReceive checks a receive notification's params and returns its
// envelope. account, when set, is the only account it may be for.
func decodeReceive(params json.RawMessage, account string) (Envelope, error) {
	var p receiveParams
	if err := strictUnmarshal(params, &p); err != nil {
		return Envelope{}, fmt.Errorf("receive params: %w", err)
	}
	if p.Subscription == nil || len(p.Result) == 0 {
		return Envelope{}, errors.New("receive params: not a subscription notification")
	}
	var r receiveResult
	if err := strictUnmarshal(p.Result, &r); err != nil {
		return Envelope{}, fmt.Errorf("receive result: %w", err)
	}
	if account != "" && r.Account != account {
		return Envelope{}, errors.New("receive result: for another account")
	}
	if len(r.Exception) > 0 && !bytes.Equal(r.Exception, []byte("null")) {
		return Envelope{}, errUndecryptable
	}
	var env Envelope
	if err := json.Unmarshal(r.Envelope, &env); err != nil {
		return Envelope{}, fmt.Errorf("envelope: %w", err)
	}
	if err := env.validate(); err != nil {
		return Envelope{}, fmt.Errorf("envelope: %w", err)
	}
	return env, nil
}

func (e *Envelope) validate() error {
	if !validUUID(e.SourceUUID) {
		return errors.New("sourceUuid is not an ACI")
	}
	if e.SourceNumber != "" && !validAccount(e.SourceNumber) {
		return errors.New("sourceNumber is not an E.164 number")
	}
	if e.Timestamp <= 0 {
		return errors.New("timestamp missing")
	}
	if e.DataMessage != nil && e.DataMessage.GroupInfo != nil && e.DataMessage.GroupInfo.GroupID == "" {
		return errors.New("groupInfo without a groupId")
	}
	return nil
}

// strictUnmarshal refuses unknown members and trailing data.
func strictUnmarshal(data []byte, v any) error {
	if len(data) == 0 || data[0] != '{' {
		return errors.New("not a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data")
	}
	return nil
}

// validUUID accepts the canonical lowercase form signal-cli prints.
func validUUID(s string) bool {
	const canonicalLen = 36
	if len(s) != canonicalLen {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}
