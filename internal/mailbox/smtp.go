package mailbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"

	"github.com/emersion/go-message/mail"
)

const (
	// smtpTLSPort is SMTP over implicit TLS; any other port must offer STARTTLS.
	smtpTLSPort = "465"
	// replyPrefix starts the subject of a reply.
	replyPrefix = "Re: "
	// maxSubjectRunes bounds a reply's subject.
	maxSubjectRunes = 200
	// messageIDRandomBytes is the random part of a generated Message-ID.
	messageIDRandomBytes = 12
)

// SMTPConfig names the server replies are sent through and the address they come from.
type SMTPConfig struct {
	// Addr is host:port; 465 is implicit TLS, anything else must offer STARTTLS.
	Addr     string
	Username string
	Password string
	// From is the bot's address.
	From string
	Dial DialFunc
	// TLS overrides the TLS configuration; nil verifies against the system roots.
	TLS *tls.Config
}

// Reply is one outgoing message in a thread.
type Reply struct {
	To         string
	Subject    string
	InReplyTo  string
	References []string
	// ThreadKey is carried in the reply's Message-ID, so a reply to it finds the same thread.
	ThreadKey string
	Text      string
}

// Send delivers r and returns the Message-ID it was sent with.
func Send(ctx context.Context, cfg SMTPConfig, r Reply) (string, error) {
	msg, id, err := buildReply(cfg.From, r, time.Now())
	if err != nil {
		return "", err
	}
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return "", fmt.Errorf("mailbox: smtp address: %w", err)
	}
	conn, err := cfg.Dial(ctx, cfg.Addr)
	if err != nil {
		return "", fmt.Errorf("mailbox: smtp dial: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	tlsCfg := tlsFor(cfg.TLS, host)
	if port == smtpTLSPort {
		conn = tls.Client(conn, tlsCfg)
	}
	if err := deliver(conn, host, port != smtpTLSPort, tlsCfg, cfg, r.To, msg); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("mailbox: smtp: %w", err)
	}
	return id, nil
}

func deliver(conn net.Conn, host string, startTLS bool, tlsCfg *tls.Config, cfg SMTPConfig, to string, msg []byte) error {
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if startTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("server does not offer STARTTLS; refusing to send credentials in clear")
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("starttls: %w", err)
		}
	}
	if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, host)); err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if err := c.Mail(cfg.From); err != nil {
		return fmt.Errorf("mail from: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("rcpt to: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("data: %w", err)
	}
	return c.Quit()
}

// buildReply renders r as a UTF-8 quoted-printable text message from from, with a Message-ID carrying its thread key.
func buildReply(from string, r Reply, now time.Time) ([]byte, string, error) {
	fromAddr, err := mail.ParseAddress(from)
	if err != nil {
		return nil, "", fmt.Errorf("mailbox: from address: %w", err)
	}
	toAddr, err := mail.ParseAddress(r.To)
	if err != nil {
		return nil, "", fmt.Errorf("mailbox: to address: %w", err)
	}
	id, err := newMessageID(r.ThreadKey, domainOf(fromAddr.Address))
	if err != nil {
		return nil, "", err
	}
	var h mail.Header
	h.SetDate(now)
	h.SetAddressList("From", []*mail.Address{fromAddr})
	h.SetAddressList("To", []*mail.Address{toAddr})
	h.SetSubject(replySubject(r.Subject))
	h.SetMessageID(id)
	if r.InReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{r.InReplyTo})
	}
	if len(r.References) > 0 {
		h.SetMsgIDList("References", r.References)
	}
	h.Set("Auto-Submitted", "auto-replied")
	h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	h.Set("Content-Transfer-Encoding", "quoted-printable")
	var buf bytes.Buffer
	w, err := mail.CreateSingleInlineWriter(&buf, h)
	if err != nil {
		return nil, "", fmt.Errorf("mailbox: reply: %w", err)
	}
	if _, err := w.Write([]byte(r.Text)); err != nil {
		return nil, "", fmt.Errorf("mailbox: reply: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, "", fmt.Errorf("mailbox: reply: %w", err)
	}
	return buf.Bytes(), id, nil
}

// replySubject is "Re: " and the original subject on one line, without stacking prefixes.
func replySubject(subject string) string {
	subject = strings.Join(strings.Fields(subject), " ")
	if r := []rune(subject); len(r) > maxSubjectRunes {
		subject = string(r[:maxSubjectRunes])
	}
	if strings.HasPrefix(strings.ToLower(subject), strings.ToLower(replyPrefix)) {
		return subject
	}
	return replyPrefix + subject
}

// newMessageID returns an ID carrying the thread key, which ThreadKey reads back.
func newMessageID(threadKey, domain string) (string, error) {
	random := make([]byte, messageIDRandomBytes)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("mailbox: message id: %w", err)
	}
	if domain == "" {
		return "", errors.New("mailbox: from address has no domain")
	}
	return "lobslaw." + threadKey + "." + hex.EncodeToString(random) + "@" + domain, nil
}
