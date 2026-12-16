package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
)

// maxHistoryRows mirrors the node's retention of mode changes per responsibility.
const maxHistoryRows = 64

// historyRow is one recorded mode change as the node reports it.
type historyRow struct {
	Sequence uint64 `json:"sequence"`
	From     string `json:"from"`
	To       string `json:"to"`
	Actor    string `json:"actor"`
	At       string `json:"at"`
	Reason   string `json:"reason,omitempty"`
	Revision uint64 `json:"revision"`
}

type historyReply struct {
	Bot            string       `json:"bot"`
	Responsibility string       `json:"responsibility"`
	History        []historyRow `json:"history"`
}

func runReviewHistory(args []string, stdout, stderr io.Writer, client *http.Client) int {
	var o reviewCompareOptions
	fs := flagSetWithHelpOutput("review history", flag.ContinueOnError, io.Discard)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.bot, "bot", "", "bot ID that owns the responsibility")
	fs.StringVar(&o.responsibility, "responsibility", "", "responsibility ID")
	fs.BoolVar(&o.asJSON, "json", false, "print the history as JSON")
	fs.StringVar(&o.baseURL, "url", envOr("LOBSLAW_GATEWAY_URL", ""), "gateway base URL; defaults to the loopback port from --config")
	fs.StringVar(&o.config, "config", envOr("LOBSLAW_CONFIG", ""), "path to config.toml, for the gateway port")
	fs.StringVar(&o.token, "token", os.Getenv("LOBSLAW_LOGIN_TOKEN"), "Bearer JWT for the enrolled user (or LOBSLAW_LOGIN_TOKEN)")
	fs.DurationVar(&o.timeout, "timeout", defaultRPCTimeout, "per-request timeout")
	if positional, err := parseFlagsAndPositionals(fs, args); err != nil || len(positional) != 0 {
		_, _ = fmt.Fprintln(stderr, reviewUsage)
		return reviewExitUsage
	}
	if o.bot == "" || o.responsibility == "" {
		_, _ = fmt.Fprintln(stderr, "review history: --bot and --responsibility are required")
		return reviewExitUsage
	}
	rows, err := historyFromNode(&o, client)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "review history: %v\n", err)
		return reviewExitFailure
	}
	if o.asJSON {
		err = writeHistoryJSON(stdout, o, rows)
	} else {
		err = writeHistoryTable(stdout, rows)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "review history: %v\n", err)
		return reviewExitFailure
	}
	return 0
}

func historyFromNode(o *reviewCompareOptions, client *http.Client) ([]historyRow, error) {
	if strings.TrimSpace(o.token) == "" {
		return nil, errors.New("--token or LOBSLAW_LOGIN_TOKEN containing an enrolled JWT is required")
	}
	endpoint, err := reviewRouteURL(o, "mode-history")
	if err != nil {
		return nil, err
	}
	body, err := fetchReviewBody(client, endpoint, strings.TrimSpace(o.token), o.timeout)
	if err != nil {
		return nil, err
	}
	var reply historyReply
	if err := json.Unmarshal(body, &reply, jsontext.AllowDuplicateNames(false)); err != nil {
		return nil, fmt.Errorf("decode the node's reply: %w", err)
	}
	if len(reply.History) > maxHistoryRows {
		return nil, fmt.Errorf("the node returned more than %d mode changes", maxHistoryRows)
	}
	for _, r := range reply.History {
		if _, err := time.Parse(time.RFC3339Nano, r.At); err != nil {
			return nil, fmt.Errorf("the node sent a mode change with an unreadable time: %w", err)
		}
	}
	return reply.History, nil
}

func writeHistoryJSON(w io.Writer, o reviewCompareOptions, rows []historyRow) error {
	if rows == nil {
		rows = []historyRow{}
	}
	data, err := json.Marshal(historyReply{Bot: o.bot, Responsibility: o.responsibility, History: rows}, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("encode history: %w", err)
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

// printable drops control characters, so a reply can never steer the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func writeHistoryTable(w io.Writer, rows []historyRow) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SEQ\tAT\tFROM\tTO\tACTOR\tREVISION\tREASON")
	for _, r := range rows {
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%d\t%s\n", r.Sequence, r.At, printable(r.From), printable(r.To), printable(r.Actor), r.Revision, dashIfEmpty(printable(r.Reason)))
	}
	return tw.Flush()
}
