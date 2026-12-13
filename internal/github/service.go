// Package github reads GitHub App repositories using each user's own credentials.
// It also provides bounded writes through the same user connection.
package github

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/egress"
	"github.com/jmylchreest/lobslaw/internal/identity"
	"github.com/jmylchreest/lobslaw/internal/lifecycle"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/oauth"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/config"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

// Credentials stores and issues each user's GitHub connection credentials.
type Credentials interface {
	// Get reads a stored connection credential.
	Get(context.Context, string, string) (*memory.PlaintextCredential, error)
	// Put saves a connection credential.
	Put(context.Context, *memory.PlaintextCredential) error
	// Delete removes a connection credential.
	Delete(context.Context, string, string) error
	// Issue provides a valid token, refreshing it when needed.
	Issue(context.Context, string, string, memory.TokenRefresher) (*memory.SkillIssue, error)
}

// Config configures the GitHub connector and its dependencies.
type Config struct {
	MaxDiffBytes int
	Include      []string
	Exclude      []string
	ClientID     string
	ClientSecret string
	APIBaseURL   string
	Client       *http.Client
	Credentials  Credentials
	Audit        func(context.Context, types.AuditEntry) error
	// RepositoryAccess may narrow the node scope with caller policy, never widen it.
	RepositoryAccess func(context.Context, string) error
}

// Service manages GitHub connections and read-only API access.
// Explicit write methods require a reconnected credential and audit callback.
type Service struct {
	cfg        Config
	client     *http.Client
	provider   oauth.ProviderConfig
	background *lifecycle.Group
	mu         sync.Mutex
	flows      map[string]*pendingFlow
	owners     map[string]*ownerLock
}

type ownerLock struct {
	mu    sync.Mutex
	users int
}

type pendingFlow struct {
	cancel  context.CancelFunc
	state   FlowState
	expires time.Time
}

// FlowState describes a short-lived device authorisation result.
type FlowState string

const (
	FlowPending   FlowState = "pending"
	FlowConnected FlowState = "connected"
	FlowDenied    FlowState = "denied"
	FlowExpired   FlowState = "expired"
	FlowFailed    FlowState = "failed"
)

// ConnectInfo contains the URL and code for device authorisation.
type ConnectInfo struct {
	URL  string `json:"url"`
	Code string `json:"code"`
}

// Status describes the user's GitHub connection.
type Status struct {
	Flow        FlowState `json:"flow,omitempty"`
	Connected   bool      `json:"connected"`
	WriteAccess bool      `json:"write_access,omitempty"`
	Pending     bool      `json:"pending"`
	Login       string    `json:"login,omitempty"`
}

// New creates a GitHub connector.
func New(cfg Config) (*Service, error) {
	if err := (config.GitHubConfig{
		MaxDiffBytes: cfg.MaxDiffBytes,
		Enabled:      true,
		ClientID:     cfg.ClientID,
		APIBaseURL:   cfg.APIBaseURL,
		Include:      cfg.Include,
		Exclude:      cfg.Exclude,
	}).Validate(); err != nil {
		return nil, err
	}
	if cfg.MaxDiffBytes == 0 {
		cfg.MaxDiffBytes = MaxDiffBytes
	}
	cfg.Include = slices.Clone(cfg.Include)
	cfg.Exclude = slices.Clone(cfg.Exclude)
	if cfg.Credentials == nil {
		return nil, errors.New("github: credential service required")
	}
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = config.DefaultGitHubAPIBaseURL
	}
	if cfg.Client == nil {
		cfg.Client = egress.For(EgressRole).HTTPClient()
	}
	client := *cfg.Client
	client.Timeout = requestTimeout
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if client.Transport == nil {
		client.Transport = egress.For(EgressRole).HTTPClient().Transport
	}
	client.Transport = headerTransport{base: client.Transport}
	p := oauth.GitHub()
	p.ClientID, p.DefaultScopes, p.HTTPClient = cfg.ClientID, nil, &client
	return &Service{
		cfg:        cfg,
		client:     &client,
		provider:   p,
		background: lifecycle.NewGroup(slog.Default()),
		flows:      make(map[string]*pendingFlow),
		owners:     make(map[string]*ownerLock),
	}, nil
}

// Close cancels pending connections and waits for background work.
func (s *Service) Close(ctx context.Context) error { return s.background.Stop(ctx) }

func credentialContext(ctx context.Context) (context.Context, string, error) {
	id, ok := turn.IdentityFrom(ctx)
	if !ok || id.Principal == "" || id.Shared {
		return nil, "", errors.New("github: authenticated private conversation required")
	}
	if id.Principal.IsBot() {
		if id.BotID == "" || id.Principal != identity.Bot(id.BotID) || id.BotOwner == "" || !strings.HasPrefix(string(id.BotOwner), identity.KindUser+":") {
			return nil, "", errors.New("github: bot owner required")
		}
		id.Principal = id.BotOwner
		ctx = turn.WithIdentity(ctx, id)
	}
	sum := sha256.Sum256([]byte(id.Principal))
	return ctx, hex.EncodeToString(sum[:]), nil
}

func managementContext(ctx context.Context) (context.Context, string, error) {
	id, _ := turn.IdentityFrom(ctx)
	if id.BotID != "" || id.Principal.IsBot() {
		return nil, "", errors.New("github: account setup is human-only")
	}
	return credentialContext(ctx)
}

// lockOwner serialises flow changes and credential writes for one owner.
// Count waiters as well as holders so a lock stays shared until all users leave.
func (s *Service) lockOwner(key string) func() {
	s.mu.Lock()
	lock := s.owners[key]
	if lock == nil {
		lock = &ownerLock{}
		s.owners[key] = lock
	}
	lock.users++
	s.mu.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		s.mu.Lock()
		lock.users--
		if lock.users == 0 {
			delete(s.owners, key)
		}
		s.mu.Unlock()
	}
}

// Begin starts human authorisation; only the URL and user code leave the service.
func (s *Service) Begin(ctx context.Context, notify func(string)) (ConnectInfo, error) {
	ctx, key, err := managementContext(ctx)
	if err != nil {
		return ConnectInfo{}, err
	}
	flowCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), maxFlowLifetime)
	f := &pendingFlow{cancel: cancel, state: FlowPending, expires: time.Now().Add(maxFlowLifetime)}
	unlock := s.lockOwner(key)
	s.mu.Lock()
	// Sweep only when full, so the lock is normally held for one entry.
	if len(s.flows) >= maxPendingFlows && s.flows[key] == nil {
		for subject, old := range s.flows {
			if old.state != FlowPending && !time.Now().Before(old.expires) {
				delete(s.flows, subject)
			}
		}
	}
	if len(s.flows) >= maxPendingFlows && s.flows[key] == nil {
		s.mu.Unlock()
		unlock()
		cancel()
		return ConnectInfo{}, errors.New("github: too many pending connections; try again later")
	}
	if old := s.flows[key]; old != nil {
		old.cancel()
	}
	s.flows[key] = f
	s.mu.Unlock()
	unlock()
	da, err := oauth.StartDeviceAuth(ctx, s.provider, nil)
	if err != nil || da.ExpiresIn <= 0 || da.ExpiresIn > int(maxFlowLifetime/time.Second) || da.VerificationLink() != "https://github.com/login/device" {
		s.finish(key, f, FlowFailed)
		return ConnectInfo{}, errors.New("github: could not start device authorisation; retry /github connect")
	}
	s.mu.Lock()
	current := s.flows[key] == f
	s.mu.Unlock()
	if !current {
		cancel()
		return ConnectInfo{}, errors.New("github: connection attempt cancelled")
	}
	if !s.background.Go(flowCtx, func(ctx context.Context) { s.poll(ctx, key, f, da, notify) }) {
		s.finish(key, f, FlowFailed)
		return ConnectInfo{}, errors.New("github: connector is shutting down")
	}
	return ConnectInfo{URL: da.VerificationLink(), Code: da.UserCode}, nil
}

func (s *Service) finish(key string, f *pendingFlow, state FlowState) {
	f.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.flows[key] == f && f.state == FlowPending {
		f.state, f.expires = state, time.Now().Add(flowResultTTL)
	}
}

func (s *Service) poll(ctx context.Context, key string, f *pendingFlow, da *oauth.DeviceAuthResponse, notify func(string)) {
	defer s.finish(key, f, FlowFailed)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(da.ExpiresIn)*time.Second)
	defer cancel()
	tok, err := oauth.PollUntilGrant(ctx, s.provider, da)
	state := FlowFailed
	message := "GitHub authorisation failed. Use /github connect to try again."
	switch {
	case errors.Is(err, oauth.ErrAccessDenied):
		state = FlowDenied
		message = "GitHub authorisation was denied. Use /github connect to try again."
	case errors.Is(err, oauth.ErrExpiredToken), errors.Is(err, context.DeadlineExceeded):
		state = FlowExpired
		message = "GitHub authorisation expired. Use /github connect to try again."
	case errors.Is(err, context.Canceled):
		return
	case err == nil:
		message, state = s.complete(ctx, key, f, tok)
	}
	notifyResult := !errors.Is(ctx.Err(), context.Canceled)
	s.finish(key, f, state)
	if notify != nil && notifyResult {
		notify(message)
	}
}

func validToken(tok *oauth.TokenResponse) bool {
	return tok != nil && tok.AccessToken != "" && tok.RefreshToken != "" && tok.ExpiresIn > 0 && strings.EqualFold(tok.TokenType, "bearer")
}

func (s *Service) complete(ctx context.Context, key string, f *pendingFlow, tok *oauth.TokenResponse) (string, FlowState) {
	if !validToken(tok) {
		return "GitHub returned incomplete expiring credentials. Use /github connect to try again.", FlowFailed
	}
	var who struct {
		Login string `json:"login"`
	}
	if _, err := s.readJSON(ctx, "/user", tok.AccessToken, &who); err != nil || !validSegment(who.Login) {
		return "GitHub account could not be verified. Use /github connect to try again.", FlowFailed
	}
	data, _ := json.Marshal(Status{Connected: true, Login: who.Login, WriteAccess: true})
	unlock := s.lockOwner(key)
	defer unlock()
	s.mu.Lock()
	current := s.flows[key] == f
	s.mu.Unlock()
	if !current || ctx.Err() != nil {
		return "GitHub connection attempt cancelled.", FlowFailed
	}
	p := &memory.PlaintextCredential{
		Provider:      "github",
		Subject:       key,
		AccessToken:   tok.AccessToken,
		RefreshToken:  tok.RefreshToken,
		ExpiresAt:     time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second),
		Scopes:        []string{credentialScope},
		ConnectorData: data,
	}
	if err := s.cfg.Credentials.Put(ctx, p); err != nil {
		return "GitHub credentials could not be saved. Use /github connect to try again.", FlowFailed
	}
	return "Connected GitHub account: " + who.Login + ".", FlowConnected
}

// Status returns the user's connection and pending authorisation state.
func (s *Service) Status(ctx context.Context) (Status, error) {
	ctx, key, err := managementContext(ctx)
	if err != nil {
		return Status{}, err
	}
	s.mu.Lock()
	out := Status{}
	if f := s.flows[key]; f != nil {
		if f.state == FlowPending || time.Now().Before(f.expires) {
			out.Pending, out.Flow = f.state == FlowPending, f.state
		} else {
			delete(s.flows, key)
		}
	}
	s.mu.Unlock()
	p, err := s.cfg.Credentials.Get(ctx, "github", key)
	if memory.IsCredentialNotFound(err) {
		return out, nil
	}
	if err != nil {
		return out, errors.New("github: could not read connection status")
	}
	pending, flow := out.Pending, out.Flow
	if json.Unmarshal(p.ConnectorData, &out) != nil {
		return Status{}, errors.New("github: invalid connection status")
	}
	out.Pending, out.Flow = pending, flow
	return out, nil
}

// Disconnect cancels pending authorisation and removes stored credentials.
func (s *Service) Disconnect(ctx context.Context) error {
	ctx, key, err := managementContext(ctx)
	if err != nil {
		return err
	}
	unlock := s.lockOwner(key)
	defer unlock()
	s.mu.Lock()
	if f := s.flows[key]; f != nil {
		f.cancel()
		delete(s.flows, key)
	}
	s.mu.Unlock()
	if err := s.cfg.Credentials.Delete(ctx, "github", key); err != nil && !memory.IsCredentialNotFound(err) {
		return errors.New("github: could not remove credentials; retry disconnect")
	}
	return nil
}

func (s *Service) token(ctx context.Context) (string, error) {
	ctx, key, err := credentialContext(ctx)
	if err != nil {
		return "", err
	}
	issued, err := s.cfg.Credentials.Issue(ctx, "github", key, s.refresh)
	if err != nil || issued.AccessToken == "" || !issued.ExpiresAt.After(time.Now()) {
		return "", errors.New("github: connection unavailable or expired; connect with /github connect")
	}
	return issued.AccessToken, nil
}

func (s *Service) refresh(ctx context.Context, token string) (string, string, int, string, error) {
	p := s.provider
	p.ClientSecret = s.cfg.ClientSecret
	tok, err := oauth.RefreshToken(ctx, p, token)
	if err != nil || !validToken(tok) {
		return "", "", 0, "", errors.New("github: refresh failed; connect with /github connect")
	}
	return tok.AccessToken, tok.RefreshToken, tok.ExpiresIn, credentialScope, nil
}
