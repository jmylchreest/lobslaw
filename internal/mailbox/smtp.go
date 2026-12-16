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
	"net/textproto"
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

// ErrNotSent reports a reply the server certainly did not accept, which can be sent again.
var ErrNotSent = errors.New("mailbox: reply not sent")

// ErrRefused reports a reply the server permanently refused; sending it again would fail the same way.
var ErrRefused = errors.New("mailbox: reply refused")

// smtpPermanentCode is the first permanent-failure reply code; 4xx replies are transient.
const smtpPermanentCode = 500

// Reply is one outgoing message in a thread.
type Reply struct {
	// MessageID is the reply's own ID, kept across attempts so a resend is recognisably the same mail; empty generates one.
	MessageID  string
	To         string
	Subject    string
	InReplyTo  string
	References []string
	// ThreadKey is carried in the reply's Message-ID, so a reply to it finds the same thread.
	ThreadKey string
	Text      string
}

// Send delivers r and returns the Message-ID it was sent with. An error wrapping ErrNotSent may be retried; ErrRefused may not; any other error leaves acceptance uncertain.
func Send(ctx context.Context, cfg SMTPConfig, r Reply) (string, error) {
	msg, id, err := buildReply(cfg.From, r, time.Now())
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRefused, err)
	}
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return "", fmt.Errorf("%w: smtp address: %w", ErrRefused, err)
	}
	conn, err := cfg.Dial(ctx, cfg.Addr)
	if err != nil {
		return "", fmt.Errorf("%w: smtp dial: %w", ErrNotSent, err)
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
		return "", fmt.Errorf("mailbox: smtp: %w", err)
	}
	return id, nil
}

// beforeData classes a failure before the message was handed over: never accepted, so refused if the server said so permanently, else retryable.
func beforeData(step string, err error) error {
	if code, ok := smtpCode(err); ok && code >= smtpPermanentCode {
		return fmt.Errorf("%w: %s: %w", ErrRefused, step, err)
	}
	return fmt.Errorf("%w: %s: %w", ErrNotSent, step, err)
}

// smtpCode is the reply code of a server error, if err is one.
func smtpCode(err error) (int, bool) {
	if te, ok := errors.AsType[*textproto.Error](err); ok {
		return te.Code, true
	}
	return 0, false
}

func deliver(conn net.Conn, host string, startTLS bool, tlsCfg *tls.Config, cfg SMTPConfig, to string, msg []byte) error {
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return beforeData("greeting", err)
	}
	defer func() { _ = c.Close() }()
	if startTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%w: server does not offer STARTTLS; refusing to send credentials in clear", ErrRefused)
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return beforeData("starttls", err)
		}
	}
	if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, host)); err != nil {
		return beforeData("auth", err)
	}
	if err := c.Mail(cfg.From); err != nil {
		return beforeData("mail from", err)
	}
	if err := c.Rcpt(to); err != nil {
		return beforeData("rcpt to", err)
	}
	w, err := c.Data()
	if err != nil {
		return beforeData("data", err)
	}
	if _, err := w.Write(msg); err != nil {
		return beforeData("data", err)
	}
	// The server answers the end of the message: a reply code is a verdict, a lost connection leaves acceptance unknown.
	if err := w.Close(); err != nil {
		if _, ok := smtpCode(err); ok {
			return beforeData("end of data", err)
		}
		return fmt.Errorf("end of data, acceptance unknown: %w", err)
	}
	// Accepted already; a failed QUIT changes nothing.
	_ = c.Quit()
	return nil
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
	id := r.MessageID
	if id == "" {
		if id, err = NewMessageID(r.ThreadKey, fromAddr.Address); err != nil {
			return nil, "", err
		}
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

// NewMessageID returns an ID at from's domain carrying the thread key, which ThreadKey reads back.
func NewMessageID(threadKey, from string) (string, error) {
	domain := domainOf(from)
	random := make([]byte, messageIDRandomBytes)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("mailbox: message id: %w", err)
	}
	if domain == "" {
		return "", errors.New("mailbox: from address has no domain")
	}
	return "lobslaw." + threadKey + "." + hex.EncodeToString(random) + "@" + domain, nil
}
