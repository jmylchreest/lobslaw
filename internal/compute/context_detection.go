package compute

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

const (
	contextProbeTimeout  = 2 * time.Second
	contextProbeInterval = 30 * time.Second
	// Re-probe a stored window so a restarted server's new --ctx-size takes effect.
	contextRecheckInterval = 5 * time.Minute
	maxContextProbeBytes   = 1 << 20
	// Allow multi-million-token windows while rejecting absurd metadata.
	maxDetectedContextTokens = 10_000_000
)

type contextWindowDetection struct {
	client *LLMClient
	tokens atomic.Int32
}

// StartContextDetection starts background probes for eligible entries at node start.
// The caller supplies the node's lifetime. Dispatch only reads the cached result.
func (r *ProviderRegistry) StartContextDetection(ctx context.Context, reserve int) {
	if r == nil {
		return
	}
	for _, entry := range r.List() {
		if entry.contextDetection != nil {
			go entry.contextDetection.run(ctx, entry.Label, reserve, contextProbeInterval, contextRecheckInterval)
		}
	}
}

func (d *contextWindowDetection) run(ctx context.Context, label string, reserve int, retry, recheck time.Duration) {
	warned, found, lost := false, false, false
	for ctx.Err() == nil {
		probeCtx, cancel := context.WithTimeout(ctx, contextProbeTimeout)
		window := d.client.probeContextWindow(probeCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		switch {
		case reserve > 0 && window > reserve:
			// Rechecks may see a restarted server's new window; report only real changes.
			if old := d.tokens.Swap(int32(window)); (found || lost) && old != int32(window) {
				d.client.log.Info("compute: context window changed", "provider", label, "from", old, "to", window)
			}
			found, lost, warned = true, false, false
		case found && window == 0:
			// A failed recheck keeps the last good window; only debugging needs to know.
			d.client.log.Debug("compute: context window probe failed; keeping last value", "provider", label)
		default:
			// A window too small to fit anything is a real reading: drop it and go back to the faster retry.
			found, lost = false, lost || found
			d.tokens.Store(0)
			if !warned {
				reason := "no usable context window metadata for the configured model"
				if reserve <= 0 {
					reason = "compute.context.response_reserve_tokens must be positive"
				} else if window > 0 {
					reason = "detected window does not exceed compute.context.response_reserve_tokens"
				}
				d.client.log.Warn("compute: context fitting inactive; set context_tokens for this provider",
					"provider", label, "reason", reason)
				warned = true
			}
		}
		interval := retry
		if found {
			interval = recheck
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (c *LLMClient) probeContextWindow(ctx context.Context) int {
	endpoint, err := url.Parse(c.endpoint)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || c.model == "" {
		return 0
	}
	base, ok := strings.CutSuffix(endpoint.EscapedPath(), ChatCompletionsPath)
	if !ok {
		return 0
	}
	propsBase, versioned := strings.CutSuffix(base, "/v1")
	modelsBase := base
	if !versioned {
		modelsBase += "/v1"
	}

	// Keep the provider's transport (egress and TLS), jar and timeout.
	// A metadata endpoint must answer directly, even if chat follows redirects.
	client := *c.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var models struct {
		Data []struct {
			ID   string `json:"id"`
			Meta struct {
				Tokens int `json:"n_ctx"`
			} `json:"meta"`
		} `json:"data"`
	}
	singleMatch := false
	if c.getContextMetadata(ctx, &client, *endpoint, modelsBase+"/models", &models) && models.Data != nil {
		matches, window := 0, 0
		for _, model := range models.Data {
			if model.ID == c.model {
				matches++
				window = model.Meta.Tokens
			}
		}
		if matches != 1 {
			return 0
		}
		if plausibleContextWindow(window) {
			return window
		}
		singleMatch = len(models.Data) == 1
	}

	var props struct {
		ModelAlias string `json:"model_alias"`
		Default    struct {
			Tokens int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if c.getContextMetadata(ctx, &client, *endpoint, propsBase+"/props", &props) &&
		(props.ModelAlias == c.model || (props.ModelAlias == "" && singleMatch)) &&
		plausibleContextWindow(props.Default.Tokens) {
		return props.Default.Tokens
	}
	return 0
}

func plausibleContextWindow(tokens int) bool {
	return tokens > 0 && tokens <= maxDetectedContextTokens
}

func (c *LLMClient) getContextMetadata(ctx context.Context, client *http.Client, endpoint url.URL, path string, target any) bool {
	// path comes from EscapedPath and literal suffixes. Keep escaped prefixes intact.
	endpoint.Path, _ = url.PathUnescape(path)
	endpoint.RawPath = path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxContextProbeBytes+1))
	return err == nil && len(body) <= maxContextProbeBytes && json.Unmarshal(body, target) == nil
}
