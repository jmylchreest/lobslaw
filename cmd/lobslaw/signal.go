package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"rsc.io/qr"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/node"
	"github.com/jmylchreest/lobslaw/internal/sandbox"
	"github.com/jmylchreest/lobslaw/internal/signalcli"
	"github.com/jmylchreest/lobslaw/pkg/config"
)

// signalLinkTimeout bounds the wait for the owner to scan the code.
const signalLinkTimeout = 10 * time.Minute

// defaultSignalDeviceName is how the phone lists the linked device.
const defaultSignalDeviceName = "lobslaw"

// qrQuietZone is the light border, in modules, a QR reader needs.
const qrQuietZone = 4

func dispatchSignal(args []string) bool {
	idx := findSubcmd(args, "signal")
	if idx < 0 {
		return false
	}
	rest := args[idx+1:]
	if len(rest) == 0 || rest[0] != "link" {
		exitWith("usage: lobslaw signal link [--config path] [--device-name name]")
	}
	// The one exit, after signalLink's deferred cleanup has run.
	if err := signalLink(rest[1:]); err != nil {
		exitWith("signal link: " + err.Error())
	}
	return true
}

// signalLink links signal-cli to the bot number as a secondary device.
// It runs signal-cli exactly as the node does, confined and reaching
// only Signal's hosts, through an egress proxy of its own. Run it on the
// node that will hold the data directory, with the channel not running.
func signalLink(args []string) error {
	fs := newFlagSet("signal link", flag.ExitOnError)
	cfgPath := fs.String("config", envOr("LOBSLAW_CONFIG", ""), "path to config.toml")
	deviceName := fs.String("device-name", defaultSignalDeviceName, "name the phone shows for this linked device")
	_ = fs.Parse(args)
	if *cfgPath == "" {
		return errors.New("--config (or LOBSLAW_CONFIG) required")
	}
	cfg, err := config.Load(config.LoadOptions{Path: *cfgPath})
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	ch, ok := signalChannel(cfg)
	if !ok {
		return errors.New(`no [[gateway.channels]] entry with type = "signal"`)
	}
	dataDir, forbidden, err := node.SignalPaths(cfg, ch)
	if err != nil {
		return err
	}
	if dataDir, err = signalcli.PrepareDataDir(dataDir, forbidden); err != nil {
		return err
	}
	install, err := signalcli.ResolveInstall(ch.SignalCLI)
	if err != nil {
		return err
	}
	protection, err := signalcli.Protect(install, dataDir)
	if err != nil {
		return err
	}
	defer protection.Release()
	if err := node.SignalLinkPreflight(cfg, resolvePolicyDirs(nil, cfg)); err != nil {
		return err
	}
	sandbox.SetRequired(cfg.Sandbox.Require)

	log := slog.Default()
	// Under the data directory, which no tool can reach, rather than
	// /tmp, where a tool could swap the socket while linking runs.
	sockDir, err := os.MkdirTemp(dataDir, "link-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(sockDir) }()
	prov, err := egress.NewSmokescreenProvider(egress.SmokescreenConfig{
		ACL:           egress.Rules{Roles: map[string][]string{egress.SignalRole: egress.SignalServiceHosts}},
		UpstreamProxy: cfg.Security.EgressUpstreamProxy,
		UDSPath:       filepath.Join(sockDir, "egress.sock"),
		Logger:        log,
	})
	if err != nil {
		return fmt.Errorf("egress proxy: %w", err)
	}
	defer func() { _ = prov.Stop(context.Background()) }()

	spawn, err := signalcli.ExecSpawner(signalcli.SpawnConfig{
		Install:    install,
		DataDir:    dataDir,
		ProxyURL:   prov.SubprocessUDSProxyURL(egress.SignalRole),
		Protection: protection,
		Log:        log,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, signalLinkTimeout)
	defer cancel()
	linked, err := signalcli.Link(ctx, spawn, dataDir, *deviceName, ch.Account, log, func(uri string) {
		printLinkCode(os.Stdout, uri)
	})
	if err != nil {
		return err
	}
	if ch.Account != "" {
		_, _ = fmt.Fprintf(os.Stdout, "\nLinked to %s, the channel's account.\n", linked.Number)
		return nil
	}
	_, _ = fmt.Fprintf(os.Stdout, "\nLinked to %s. Set it on the signal channel:\n\n  account = %q\n", linked.Number, linked.Number)
	return nil
}

// signalChannel is the config's signal channel. Only one is supported:
// one bot number, one signal-cli.
func signalChannel(cfg *config.Config) (config.GatewayChannelConfig, bool) {
	for _, ch := range cfg.Gateway.Channels {
		if ch.Type == "signal" {
			return ch, true
		}
	}
	return config.GatewayChannelConfig{}, false
}

func printLinkCode(w io.Writer, uri string) {
	_, _ = fmt.Fprintln(w, "On the phone that holds the bot number, open Signal > Settings > Linked devices > Link new device, and scan:")
	_, _ = fmt.Fprintln(w)
	if code, err := qr.Encode(uri, qr.M); err == nil {
		_, _ = io.WriteString(w, renderQR(code))
	}
	_, _ = fmt.Fprintf(w, "\nOr open this link on that phone:\n\n  %s\n\nWaiting up to %s for the phone to accept...\n", uri, signalLinkTimeout)
}

// renderQR draws code two modules to a character, light modules as
// block glyphs, the way qrencode's UTF8 output does: on a dark terminal
// the code reads as dark on light, which is what phone readers expect.
func renderQR(code *qr.Code) string {
	light := func(x, y int) bool {
		return x < 0 || y < 0 || x >= code.Size || y >= code.Size || !code.Black(x, y)
	}
	var b strings.Builder
	for y := -qrQuietZone; y < code.Size+qrQuietZone; y += 2 {
		for x := -qrQuietZone; x < code.Size+qrQuietZone; x++ {
			top, bottom := light(x, y), light(x, y+1)
			switch {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteByte(' ')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
