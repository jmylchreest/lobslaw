package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/pkg/config"
)

func dispatchLogin(args []string) bool {
	idx := findSubcmd(args, "login")
	if idx < 0 {
		return false
	}
	lobslawLogin(args[idx+1:])
	return true
}

func lobslawLogin(args []string) {
	fs := newFlagSet("login", flag.ExitOnError)
	cfgPath := fs.String("config", envOr("LOBSLAW_CONFIG", ""), "path to config.toml")
	user := fs.String("user", "", "[[user]] id; must match the token's enrolled user")
	token := fs.String("token", os.Getenv("LOBSLAW_LOGIN_TOKEN"), "Bearer JWT for the enrolled user (or LOBSLAW_LOGIN_TOKEN)")
	_ = fs.Parse(args)
	if strings.TrimSpace(*token) == "" {
		exitWith("login: --token or LOBSLAW_LOGIN_TOKEN containing an enrolled JWT is required")
	}
	if *cfgPath == "" {
		exitWith("login: --config (or LOBSLAW_CONFIG) required")
	}
	cfg, err := config.Load(config.LoadOptions{Path: *cfgPath})
	if err != nil {
		exitWith(fmt.Sprintf("login: load config: %v", err))
	}
	port := cfg.Gateway.HTTPPort
	if port == 0 {
		port = config.DefaultGatewayHTTPPort
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/v1/session/code", port)
	body := "{}"
	if strings.TrimSpace(*user) != "" {
		b, _ := json.Marshal(map[string]string{"user": strings.TrimSpace(*user)})
		body = string(b)
	}
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		exitWith(fmt.Sprintf("login: %v", err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(*token))
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		exitWith(fmt.Sprintf("login: cannot reach the node at %s — is it running?\n%v", url, err))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(raw))
		var parsed struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &parsed) == nil && parsed.Error != "" {
			msg = parsed.Error
		}
		exitWith(fmt.Sprintf("login: %s", msg))
	}
	var out struct {
		Code      string `json:"code"`
		UserID    string `json:"user_id"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Code == "" {
		exitWith("login: node replied without a code")
	}
	pretty := out.Code
	if len(pretty)%4 == 0 {
		groups := make([]string, 0, len(pretty)/4)
		for i := 0; i < len(pretty); i += 4 {
			groups = append(groups, pretty[i:i+4])
		}
		pretty = strings.Join(groups, " ")
	}
	_, _ = fmt.Fprintf(os.Stdout, "Sign-in code for %s (expires in %ds):\n\n  %s\n\nEnter it in the console. It works once.\n",
		out.UserID, out.ExpiresIn, pretty)
}
