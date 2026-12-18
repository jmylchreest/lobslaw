// Package mailbox reads a mailbox over IMAP and sends replies over SMTP for the email channel.
package mailbox

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decodes legacy charsets in incoming mail
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	// MaxTextBytes caps the text of one message handed to a turn.
	MaxTextBytes = 64 << 10
	// maxPartBytes caps how much of any one MIME part is read.
	maxPartBytes = 1 << 20
	// maxParts caps how many MIME parts, containers included, one message may have.
	maxParts = 64
	// maxDepth caps how deeply multipart containers may nest.
	maxDepth = 12
	// threadKeyBytes is the length of a thread key's hash, in bytes.
	threadKeyBytes = 16
	// textTruncated ends text cut at MaxTextBytes.
	textTruncated = "\n\n[message truncated]"
)

// ErrNoSender reports a message without exactly one From address.
var ErrNoSender = errors.New("mailbox: message needs exactly one From address")

// ErrTooComplex reports a message with more MIME parts or deeper nesting than is read.
var ErrTooComplex = errors.New("mailbox: message has too many parts or nests too deeply")

// ownIDPattern matches a Message-ID this package generated, which carries its thread key.
var ownIDPattern = regexp.MustCompile(`^lobslaw\.([0-9a-f]{32})\.[0-9a-f]+@`)

// Header is what the channel decides on before it fetches a whole message.
type Header struct {
	// From is the sender's address, lower-cased.
	From string
	// MessageID has no angle brackets; empty if the message had none.
	MessageID  string
	InReplyTo  []string
	References []string
	Subject    string
	// Recipients are the To and Cc addresses, lower-cased.
	Recipients []string
	// Date is the Date header; zero if it was missing or unreadable.
	Date time.Time
	// RepeatedAddressing is true if To, Cc or Date appears more than once, which RFC 5322 forbids.
	RepeatedAddressing bool
	// AuthResults are the Authentication-Results values, topmost first.
	AuthResults []string
	// Automatic is true for auto-replies, bounces and list or bulk mail.
	Automatic bool
}

// Message is a parsed message: its header, the sender's new text and how many attachments it carried.
type Message struct {
	Header
	Text        string
	Attachments int
}

// ParseHeader reads the header block of a message.
func ParseHeader(raw []byte) (Header, error) {
	tp := textproto.NewReader(bufio.NewReader(io.MultiReader(bytes.NewReader(raw), strings.NewReader("\r\n"))))
	mh, err := tp.ReadMIMEHeader()
	if err != nil && len(mh) == 0 {
		return Header{}, fmt.Errorf("mailbox: header: %w", err)
	}
	h := mail.HeaderFromMap(mh)
	return headerOf(h)
}

func headerOf(h mail.Header) (Header, error) {
	from, err := h.AddressList("From")
	// A second From could be prepended outside a signature, so the topmost one is not trustworthy.
	if err != nil || len(from) != 1 || from[0].Address == "" || len(h.Values("From")) != 1 {
		return Header{}, ErrNoSender
	}
	out := Header{From: strings.ToLower(strings.TrimSpace(from[0].Address))}
	out.MessageID, _ = h.MessageID()
	out.InReplyTo, _ = h.MsgIDList("In-Reply-To")
	out.References, _ = h.MsgIDList("References")
	if s, err := h.Subject(); err == nil {
		out.Subject = s
	} else {
		out.Subject = h.Get("Subject")
	}
	out.Recipients = recipientsOf(h)
	out.Date, _ = h.Date()
	for _, field := range []string{"To", "Cc", "Date"} {
		if len(h.Values(field)) > 1 {
			out.RepeatedAddressing = true
		}
	}
	out.AuthResults = h.Values("Authentication-Results")
	out.Automatic = isAutomatic(h)
	return out, nil
}

// recipientsOf returns the lower-cased To and Cc addresses; an unreadable list contributes none.
func recipientsOf(h mail.Header) []string {
	var out []string
	for _, field := range []string{"To", "Cc"} {
		list, err := h.AddressList(field)
		if err != nil {
			continue
		}
		for _, a := range list {
			out = append(out, strings.ToLower(strings.TrimSpace(a.Address)))
		}
	}
	return out
}

// isAutomatic reports mail no person typed: auto-replies, bounces, and bulk or list mail.
func isAutomatic(h mail.Header) bool {
	if v := strings.ToLower(strings.TrimSpace(h.Get("Auto-Submitted"))); v != "" && v != "no" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Precedence"))) {
	case "bulk", "list", "junk", "auto_reply":
		return true
	}
	if h.Get("List-Id") != "" || h.Get("X-Autoreply") != "" || h.Get("X-Autorespond") != "" {
		return true
	}
	return strings.TrimSpace(h.Get("Return-Path")) == "<>"
}

// ParseMessage reads a whole message: its header, its new text without quoted history, and its attachment count. A message nested deeper than maxDepth or with more than maxParts parts is refused with ErrTooComplex.
func ParseMessage(raw []byte) (Message, error) {
	e, err := message.Read(bytes.NewReader(raw))
	if err != nil && !message.IsUnknownCharset(err) {
		return Message{}, fmt.Errorf("mailbox: message: %w", err)
	}
	hdr, err := headerOf(mail.Header{Header: e.Header})
	if err != nil {
		return Message{}, err
	}
	msg := Message{Header: hdr}
	var plain, htmlText string
	err = walkParts(e, func(p *message.Entity) {
		ct, _, _ := p.Header.ContentType()
		disp, _, _ := p.Header.ContentDisposition()
		if disp != "inline" && (disp == "attachment" || !strings.HasPrefix(ct, "text/")) {
			msg.Attachments++
			return
		}
		body, err := io.ReadAll(io.LimitReader(p.Body, maxPartBytes))
		if err != nil {
			return
		}
		switch {
		case ct == "text/plain" && plain == "":
			plain = string(body)
		case ct == "text/html" && htmlText == "":
			htmlText = htmlToText(body)
		case ct != "text/plain" && ct != "text/html":
			msg.Attachments++
		}
	})
	if err != nil {
		return Message{}, err
	}
	text := plain
	if strings.TrimSpace(text) == "" {
		text = htmlText
	}
	msg.Text = capText(StripQuoted(strings.ToValidUTF8(text, "�")))
	return msg, nil
}

// capText cuts text to MaxTextBytes on a rune boundary.
func capText(text string) string {
	if len(text) <= MaxTextBytes {
		return text
	}
	cut := MaxTextBytes - len(textTruncated)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + textTruncated
}

// outlookSeparators start the quoted original in Outlook-style replies.
var outlookSeparators = []string{"-----Original Message-----", "________________________________"}

// wroteLine matches the attribution line a mail client puts above a quoted reply.
var wroteLine = regexp.MustCompile(`(?i)^on\b.*\bwrote:?\s*$|^.*\bwrote:\s*$`)

// StripQuoted removes quoted history from a reply: lines starting with '>', the attribution above them, and anything after an Outlook separator.
func StripQuoted(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if isOutlookSeparator(trimmed) {
			break
		}
		if strings.HasPrefix(trimmed, ">") {
			out = dropAttribution(out)
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func isOutlookSeparator(line string) bool {
	for _, s := range outlookSeparators {
		if strings.HasPrefix(line, s) {
			return true
		}
	}
	return false
}

// dropAttribution removes an "On ... wrote:" line, which some clients wrap over two lines, from the end of out.
func dropAttribution(out []string) []string {
	end := len(out)
	for end > 0 && strings.TrimSpace(out[end-1]) == "" {
		end--
	}
	if end == 0 {
		return out
	}
	last := strings.TrimSpace(out[end-1])
	if wroteLine.MatchString(last) {
		end--
		if !strings.HasPrefix(strings.ToLower(last), "on ") && end > 0 && strings.HasPrefix(strings.ToLower(strings.TrimSpace(out[end-1])), "on ") {
			end--
		}
		return out[:end]
	}
	return out
}

// htmlToText extracts the visible text of an HTML part without fetching anything it refers to.
func htmlToText(body []byte) string {
	z := html.NewTokenizer(bytes.NewReader(body))
	var b strings.Builder
	skip := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return b.String()
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			switch atom.Lookup(name) {
			case atom.Script, atom.Style, atom.Head:
				skip++
			case atom.Br, atom.P, atom.Div, atom.Li, atom.Tr, atom.H1, atom.H2, atom.H3, atom.Blockquote:
				b.WriteByte('\n')
			}
			if atom.Lookup(name) == atom.Blockquote {
				b.WriteString("> ")
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch atom.Lookup(name) {
			case atom.Script, atom.Style, atom.Head:
				skip = max(0, skip-1)
			}
		case html.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		}
	}
}

// ThreadKey names the conversation a message belongs to: its thread's first message, read from References, In-Reply-To or its own Message-ID.
func ThreadKey(h Header) string {
	root := h.MessageID
	switch {
	case len(h.References) > 0:
		root = h.References[0]
	case len(h.InReplyTo) > 0:
		root = h.InReplyTo[0]
	}
	if m := ownIDPattern.FindStringSubmatch(root); m != nil {
		return m[1]
	}
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:threadKeyBytes])
}

// walkParts calls visit for every leaf part of e in order, descending one container at a time so nesting and part count are bounded.
func walkParts(e *message.Entity, visit func(*message.Entity)) error {
	var stack []message.MultipartReader
	defer func() {
		for _, mr := range stack {
			_ = mr.Close()
		}
	}()
	mr := e.MultipartReader()
	if mr == nil {
		visit(e)
		return nil
	}
	stack = append(stack, mr)
	parts := 0
	for len(stack) > 0 {
		top := stack[len(stack)-1]
		p, err := top.NextPart()
		if errors.Is(err, io.EOF) {
			_ = top.Close()
			stack = stack[:len(stack)-1]
			continue
		}
		if err != nil {
			// An undecodable part is skipped rather than failing the whole message.
			if message.IsUnknownCharset(err) || message.IsUnknownEncoding(err) {
				continue
			}
			return nil
		}
		if parts++; parts > maxParts {
			return fmt.Errorf("%w: more than %d parts", ErrTooComplex, maxParts)
		}
		if pmr := p.MultipartReader(); pmr != nil {
			if len(stack) >= maxDepth {
				return fmt.Errorf("%w: nested deeper than %d levels", ErrTooComplex, maxDepth)
			}
			stack = append(stack, pmr)
			continue
		}
		visit(p)
	}
	return nil
}
