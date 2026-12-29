package oauth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/jmylchreest/lobslaw/internal/httpbody"
)

// postTokenForm owns the shared token POST; callers keep grant checks, so status/body return.
func postTokenForm(ctx context.Context, p ProviderConfig, form url.Values, operation string) (*TokenResponse, int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		p.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	client := p.httpClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("oauth: %s POST: %w", operation, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := httpbody.Read(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("oauth: read %s body: %w", operation, err)
	}
	var out TokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, 0, nil, fmt.Errorf("oauth: parse %s response: %w", operation, err)
	}
	// Status and body return to callers: grant-specific errors must beat the status check.
	return &out, resp.StatusCode, body, nil
}
