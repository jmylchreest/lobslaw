package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/compute"
	"github.com/jmylchreest/lobslaw/internal/secrets"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

type initHob struct {
	Issuer  string
	JWKSURL string
	Subject string
}

type initModelPreset struct {
	name, label, endpoint, driver string
	local                         bool
}

var initModelPresets = []initModelPreset{
	{name: "OpenRouter (multiple model vendors)", label: "openrouter", endpoint: "https://openrouter.ai/api/v1/chat/completions"},
	{name: "OpenAI", label: "openai", endpoint: "https://api.openai.com/v1/chat/completions"},
	{name: "Anthropic", label: "anthropic", endpoint: "https://api.anthropic.com/v1/messages", driver: compute.DriverAnthropic},
	{name: "Ollama on this machine", label: "ollama", endpoint: "http://127.0.0.1:11434/v1/chat/completions", local: true},
	{name: "Custom OpenAI-compatible endpoint", label: "custom"},
}

var (
	initProviderLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	initEnvName       = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

type initWizard struct {
	in  *bufio.Scanner
	out io.Writer
	err error
}

const (
	initKeyEnv       = "Environment variable (including a secret injected by your service or container)"
	initKeyFile      = "Mounted secret file"
	initKeyBitwarden = "Bitwarden"
	initKeyOP        = "1Password"
)

func (w *initWizard) collect(ans *initAnswers) error {
	_, _ = fmt.Fprintln(w.out, "Set up Lobslaw on this node. Choose a model that supports tool calling.")
	_, _ = fmt.Fprintln(w.out, "The first model handles chat. Additional models are available for explicit routing or failover.")
	for w.err == nil {
		p := w.model(ans)
		if w.err != nil {
			return w.err
		}
		ans.Providers = append(ans.Providers, p)
		if !w.yes("Add another model?") {
			break
		}
	}
	ans.SoulName = w.ask("Assistant name", "assistant", nil)
	if w.yes("Set up the authenticated Hob web workspace?") {
		_, _ = fmt.Fprintln(w.out, "Hob includes a coordinator, specialist hobs, an Inbox, and Files. You can choose specialists after signing in.")
		_, _ = fmt.Fprintln(w.out, "Use an identity provider signing key set dedicated to this deployment. Enter the issuer, signing-key URL and account subject, never the token itself.")
		ans.Hob = &initHob{
			Issuer:  w.ask("JWT issuer (iss claim)", "", nonEmptyInitValue),
			JWKSURL: w.ask("HTTPS signing-key URL (JWKS)", "", initHTTPSURL),
			Subject: w.ask("Account subject (JWT sub claim)", "", nonEmptyInitValue),
		}
	}
	return w.err
}

func (w *initWizard) model(ans *initAnswers) config.ProviderConfig {
	names := make([]string, 0, len(initModelPresets))
	for _, preset := range initModelPresets {
		names = append(names, preset.name)
	}
	preset := initModelPresets[w.choose("Model provider", names)]
	label := w.ask("Model label", nextInitLabel(ans.Providers, preset.label), func(value string) error {
		if !initProviderLabel.MatchString(value) {
			return errors.New("use lowercase letters, digits, hyphens or underscores")
		}
		if initLabelUsed(ans.Providers, value) {
			return errors.New("choose a different label for this model")
		}
		return nil
	})
	p := config.ProviderConfig{
		Label: label, Driver: preset.driver, Endpoint: preset.endpoint,
		Model: w.ask("Exact model ID from your provider", "", nonEmptyInitValue), TrustTier: types.TrustPublic,
	}
	if preset.local {
		p.TrustTier = types.TrustLocal
		_, _ = fmt.Fprintln(w.out, "Start Ollama and pull this model first. The node must be allowed to reach 127.0.0.1:11434; see the generated config.")
		return p
	}
	if preset.endpoint == "" {
		p.APIKeyRef = w.credential(ans, preset.label, true)
		validate := initHTTPURL
		if p.APIKeyRef != "" {
			validate = initHTTPSURL
		}
		p.Endpoint = w.ask("Chat completions endpoint URL", "", validate)
		return p
	}
	p.APIKeyRef = w.credential(ans, preset.label, false)
	return p
}

func (w *initWizard) credential(ans *initAnswers, presetLabel string, allowNone bool) string {
	choices := []string{initKeyEnv, initKeyFile, initKeyBitwarden, initKeyOP}
	if allowNone {
		choices = append(choices, "No API key")
	}
	switch choices[w.choose("Where should Lobslaw read the API key?", choices)] {
	case initKeyEnv:
		name := w.ask("Environment variable name (not its value)", strings.ToUpper(presetLabel)+"_API_KEY", func(value string) error {
			if !initEnvName.MatchString(value) {
				return errors.New("enter an environment variable name")
			}
			return nil
		})
		return "env:" + name
	case initKeyFile:
		path := w.ask("Absolute path to the mounted secret", "", func(value string) error {
			if !filepath.IsAbs(value) {
				return errors.New("enter an absolute path")
			}
			return nil
		})
		return "file:" + path
	case initKeyBitwarden:
		_, _ = fmt.Fprintln(w.out, "The bw CLI must be installed and unlocked for the account running Lobslaw.")
		return w.vaultRef(ans, "bw", secrets.DriverBitwarden, "Bitwarden item name or ID")
	case initKeyOP:
		_, _ = fmt.Fprintln(w.out, "The op CLI must have access to the vault from the account running Lobslaw.")
		return w.vaultRef(ans, "op", secrets.DriverOnePassword, "1Password reference (vault/item/field or op://vault/item/field)")
	default:
		return ""
	}
}

func (w *initWizard) vaultRef(ans *initAnswers, label, driver, question string) string {
	if !slices.ContainsFunc(ans.Secrets, func(p config.SecretProviderConfig) bool { return p.Label == label }) {
		ans.Secrets = append(ans.Secrets, config.SecretProviderConfig{Label: label, Driver: driver})
	}
	path := w.ask(question, "", func(value string) error {
		if driver == secrets.DriverOnePassword {
			parts := strings.Split(strings.TrimPrefix(value, "op://"), "/")
			if len(parts) != 3 || slices.Contains(parts, "") {
				return errors.New("enter the vault, item and field from the 1Password secret reference")
			}
		}
		return nonEmptyInitValue(value)
	})
	if driver == secrets.DriverOnePassword {
		path = strings.TrimPrefix(path, "op://")
	}
	return label + ":" + path
}

func (w *initWizard) ask(question, fallback string, validate func(string) error) string {
	for w.err == nil {
		if fallback != "" {
			_, _ = fmt.Fprintf(w.out, "%s [%s]: ", question, fallback)
		} else {
			_, _ = fmt.Fprintf(w.out, "%s: ", question)
		}
		if !w.in.Scan() {
			w.err = w.in.Err()
			if w.err == nil {
				w.err = errors.New("setup ended before all answers were collected")
			}
			break
		}
		answer := strings.TrimSpace(w.in.Text())
		if answer == "" {
			answer = fallback
		}
		if validate != nil {
			if err := validate(answer); err != nil {
				_, _ = fmt.Fprintln(w.out, err)
				continue
			}
		}
		return answer
	}
	return ""
}

func (w *initWizard) choose(question string, options []string) int {
	if w.err != nil {
		return 0
	}
	_, _ = fmt.Fprintln(w.out, question)
	for i, option := range options {
		_, _ = fmt.Fprintf(w.out, "  %d. %s\n", i+1, option)
	}
	var selected int
	w.ask("Choose", "1", func(value string) error {
		number, err := strconv.Atoi(value)
		if err != nil || number < 1 || number > len(options) {
			return fmt.Errorf("choose a number from 1 to %d", len(options))
		}
		selected = number - 1
		return nil
	})
	return selected
}

func (w *initWizard) yes(question string) bool {
	answer := w.ask(question+" (y/n)", "n", func(value string) error {
		switch strings.ToLower(value) {
		case "y", "n", "yes", "no":
			return nil
		default:
			return errors.New("enter yes or no")
		}
	})
	return strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")
}

func initLabelUsed(providers []config.ProviderConfig, label string) bool {
	return slices.ContainsFunc(providers, func(p config.ProviderConfig) bool { return p.Label == label })
}

func nextInitLabel(providers []config.ProviderConfig, label string) string {
	candidate := label
	for i := 2; initLabelUsed(providers, candidate); i++ {
		candidate = fmt.Sprintf("%s-%d", label, i)
	}
	return candidate
}

func nonEmptyInitValue(value string) error {
	if value == "" {
		return errors.New("a value is required")
	}
	return nil
}

func initHTTPURL(value string) error {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("enter an absolute HTTP(S) URL without credentials, a query string or a fragment")
	}
	return nil
}

func initHTTPSURL(value string) error {
	if err := initHTTPURL(value); err != nil || !strings.HasPrefix(value, "https://") {
		return errors.New("enter an absolute HTTPS URL without credentials, a query string or a fragment")
	}
	return nil
}

func validInitSecretRef(value string) bool {
	scheme, path, _ := strings.Cut(value, ":")
	return scheme == "env" && initEnvName.MatchString(path) || scheme == "file" && filepath.IsAbs(path)
}
