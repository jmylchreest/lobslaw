package mailbox

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

const (
	// imapTLSPort is IMAP over implicit TLS; any other port must offer STARTTLS.
	imapTLSPort = "993"
	// DefaultMailbox is the folder polled when the channel names none.
	DefaultMailbox = "INBOX"
	// MaxMessageBytes caps one message fetched in full.
	MaxMessageBytes = 25 << 20
)

// ErrTooLarge reports a message over MaxMessageBytes.
var ErrTooLarge = errors.New("mailbox: message too large")

// DialFunc opens a TCP connection, through the egress proxy in production.
type DialFunc func(ctx context.Context, addr string) (net.Conn, error)

// IMAPConfig names a mailbox and how to reach it.
type IMAPConfig struct {
	// Addr is host:port; 993 is implicit TLS, anything else must offer STARTTLS.
	Addr     string
	Username string
	Password string
	// Mailbox is the folder polled; empty is DefaultMailbox.
	Mailbox string
	Dial    DialFunc
	// TLS overrides the TLS configuration; nil verifies against the system roots.
	TLS *tls.Config
}

// Envelope is what is known of a message before it is fetched in full.
type Envelope struct {
	UID    uint32
	Size   int64
	Header []byte
}

// IMAP is one logged-in connection with its mailbox selected. Methods are safe for concurrent use.
type IMAP struct {
	mu          sync.Mutex
	c           *imapclient.Client
	uidValidity uint32
}

// DialIMAP connects, authenticates over TLS and selects the mailbox, read-write.
func DialIMAP(ctx context.Context, cfg IMAPConfig) (*IMAP, error) {
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("mailbox: imap address: %w", err)
	}
	conn, err := cfg.Dial(ctx, cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("mailbox: imap dial: %w", err)
	}
	tlsCfg := tlsFor(cfg.TLS, host)
	opts := &imapclient.Options{TLSConfig: tlsCfg}
	var c *imapclient.Client
	if port == imapTLSPort {
		c = imapclient.New(tls.Client(conn, tlsCfg), opts)
	} else if c, err = imapclient.NewStartTLS(conn, opts); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("mailbox: imap starttls: %w", err)
	}
	m := &IMAP{c: c}
	err = m.do(ctx, func() error {
		if err := c.WaitGreeting(); err != nil {
			return err
		}
		if err := c.Login(cfg.Username, cfg.Password).Wait(); err != nil {
			return fmt.Errorf("login: %w", err)
		}
		mailbox := cfg.Mailbox
		if mailbox == "" {
			mailbox = DefaultMailbox
		}
		sel, err := c.Select(mailbox, nil).Wait()
		if err != nil {
			return fmt.Errorf("select %s: %w", mailbox, err)
		}
		m.uidValidity = sel.UIDValidity
		return nil
	})
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("mailbox: imap: %w", err)
	}
	return m, nil
}

// tlsFor returns base, or a fresh configuration, for host, never below TLS 1.2.
func tlsFor(base *tls.Config, host string) *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if base != nil {
		cfg = base.Clone()
		cfg.MinVersion = max(cfg.MinVersion, tls.VersionTLS12)
	}
	if cfg.ServerName == "" {
		cfg.ServerName = host
	}
	return cfg
}

// do runs f with the connection held, closing the connection if ctx ends first.
func (m *IMAP) do(ctx context.Context, f func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { _ = m.c.Close() })
	err := f()
	if !stop() {
		return ctx.Err()
	}
	return err
}

// UIDValidity is the selected mailbox's UIDVALIDITY; UIDs from another value name other messages.
func (m *IMAP) UIDValidity() uint32 { return m.uidValidity }

// Unseen lists the UIDs of messages without the \Seen flag.
func (m *IMAP) Unseen(ctx context.Context) ([]uint32, error) {
	var out []uint32
	err := m.do(ctx, func() error {
		data, err := m.c.UIDSearch(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagSeen}}, nil).Wait()
		if err != nil {
			return err
		}
		for _, uid := range data.AllUIDs() {
			out = append(out, uint32(uid))
		}
		return nil
	})
	return out, err
}

// Headers fetches the size and header block of each message without marking any read.
func (m *IMAP) Headers(ctx context.Context, uids []uint32) ([]Envelope, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	header := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true}
	var out []Envelope
	err := m.do(ctx, func() error {
		msgs, err := m.c.Fetch(uidSet(uids), &imap.FetchOptions{UID: true, RFC822Size: true, BodySection: []*imap.FetchItemBodySection{header}}).Collect()
		if err != nil {
			return err
		}
		for _, msg := range msgs {
			out = append(out, Envelope{UID: uint32(msg.UID), Size: msg.RFC822Size, Header: msg.FindBodySection(header)})
		}
		return nil
	})
	return out, err
}

// Body fetches a whole message without marking it read; size is what Headers reported.
func (m *IMAP) Body(ctx context.Context, uid uint32, size int64) ([]byte, error) {
	if size > MaxMessageBytes {
		return nil, ErrTooLarge
	}
	whole := &imap.FetchItemBodySection{Peek: true}
	var out []byte
	err := m.do(ctx, func() error {
		msgs, err := m.c.Fetch(uidSet([]uint32{uid}), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{whole}}).Collect()
		if err != nil {
			return err
		}
		if len(msgs) != 1 {
			return fmt.Errorf("message %d not found", uid)
		}
		out = msgs[0].FindBodySection(whole)
		return nil
	})
	if err == nil && int64(len(out)) > MaxMessageBytes {
		return nil, ErrTooLarge
	}
	return out, err
}

// MarkSeen sets \Seen on a message.
func (m *IMAP) MarkSeen(ctx context.Context, uid uint32) error {
	return m.do(ctx, func() error {
		return m.c.Store(uidSet([]uint32{uid}), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagSeen}}, nil).Close()
	})
}

// Close logs out and closes the connection.
func (m *IMAP) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.c.Logout().Wait()
	return m.c.Close()
}

func uidSet(uids []uint32) imap.UIDSet {
	set := make([]imap.UID, len(uids))
	for i, u := range uids {
		set[i] = imap.UID(u)
	}
	return imap.UIDSetNum(set...)
}
