package signalcli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// linkURIPrefix starts every device-link URI signal-cli issues.
const linkURIPrefix = "sgnl://linkdevice?"

// maxLinkURILen bounds the URI: it carries a UUID and a public key, well
// under this, and it is printed and drawn as a QR code.
const maxLinkURILen = 512

// maxDeviceNameLen is the longest device name accepted; the phone shows
// it in its list of linked devices.
const maxDeviceNameLen = 50

// LinkArgs is signal-cli's command line for linking. Linking runs in
// multi-account mode, so no -a; receiving stays manual so an account
// already in the directory does not start taking messages off the
// server that nothing here would handle.
func LinkArgs(dataDir string) []string {
	return []string{"-d", dataDir, "jsonRpc", "--receive-mode=manual"}
}

// Link runs signal-cli in linking mode, hands show the URI the owner's
// phone must scan, and waits for the phone to accept it. ctx bounds the
// whole exchange, including the wait for the scan. account, when set, is
// the only number the link may end on: anyone who sees the URI can scan
// it with their own phone first.
func Link(ctx context.Context, spawn Spawner, dataDir, deviceName, account string, log *slog.Logger, show func(uri string)) (Linked, error) {
	if log == nil {
		log = slog.Default()
	}
	child, err := spawn(ctx, LinkArgs(dataDir))
	if err != nil {
		return Linked{}, fmt.Errorf("start signal-cli: %w", err)
	}
	if child.Stderr != nil {
		go logStderr(child.Stderr, log)
	}
	c := NewLinkClient(child.Stdout, child.Stdin, log)
	defer func() {
		// Closing stdin ends signal-cli's JSON-RPC loop.
		c.Abandon()
		_ = child.Stdin.Close()
		select {
		case <-c.Done():
		case <-time.After(StopGrace):
			child.Kill()
			<-c.Done()
		}
		_ = child.Wait()
	}()
	uri, err := c.StartLink(ctx)
	if err != nil {
		return Linked{}, err
	}
	show(uri)
	linked, err := c.FinishLink(ctx, uri, deviceName)
	if err != nil {
		// The phone may have accepted before the wait ended.
		return Linked{}, fmt.Errorf("%w; if the phone accepted the link, unlink %q under Settings > Linked devices on it before linking again", err, deviceName)
	}
	if account != "" && linked.Number != account {
		return linked, fmt.Errorf("%w: the code was scanned for %s, not the channel's account %s; on that phone, unlink %q under Settings > Linked devices (the channel never runs that account)",
			ErrWrongAccount, linked.Number, account, deviceName)
	}
	return linked, nil
}

// ErrWrongAccount is a link that ended on a number other than the
// channel's account.
var ErrWrongAccount = errors.New("linked the wrong account")

// Linked is the account a finished link added to the data directory.
type Linked struct {
	Number string `json:"number"`
	ACI    string `json:"aci"`
}

// StartLink asks signal-cli for a device-link URI to show the phone.
func (c *Client) StartLink(ctx context.Context) (string, error) {
	var out struct {
		DeviceLinkURI string `json:"deviceLinkUri"`
	}
	if err := c.Call(ctx, methodStartLink, nil, &out); err != nil {
		return "", err
	}
	if !validLinkURI(out.DeviceLinkURI) {
		return "", errors.New("signal-cli returned something other than a device-link URI")
	}
	return out.DeviceLinkURI, nil
}

// FinishLink waits for the phone to accept uri, then names the linked
// account. It blocks until the owner scans the code or ctx ends.
func (c *Client) FinishLink(ctx context.Context, uri, deviceName string) (Linked, error) {
	if !validDeviceName(deviceName) {
		return Linked{}, fmt.Errorf("device name must be 1 to %d printable characters", maxDeviceNameLen)
	}
	params := struct {
		DeviceLinkURI string `json:"deviceLinkUri"`
		DeviceName    string `json:"deviceName"`
	}{uri, deviceName}
	var out Linked
	if err := c.Call(ctx, methodFinishLink, params, &out); err != nil {
		return Linked{}, err
	}
	if !validAccount(out.Number) {
		return Linked{}, errors.New("signal-cli reported a linked number that is not E.164")
	}
	if out.ACI != "" && !validUUID(out.ACI) {
		return Linked{}, errors.New("signal-cli reported an ACI that is not a UUID")
	}
	return out, nil
}

// validLinkURI accepts only the URI shape signal-cli issues, in URL-safe
// characters, so nothing else reaches the terminal it is printed to.
func validLinkURI(s string) bool {
	if len(s) > maxLinkURILen || !strings.HasPrefix(s, linkURIPrefix) {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("%=&?:/._~+-", c) >= 0:
		default:
			return false
		}
	}
	return true
}

func validDeviceName(s string) bool {
	if s == "" || len(s) > maxDeviceNameLen || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
