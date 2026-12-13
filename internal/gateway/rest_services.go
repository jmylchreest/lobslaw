package gateway

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/turn"
	"github.com/jmylchreest/lobslaw/pkg/auth"
	"github.com/jmylchreest/lobslaw/pkg/config"
	pb "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

var errServiceCredential = errors.New("forbidden")

type serviceCredential struct {
	config.GatewayService
	mu     sync.Mutex
	window time.Time
	posts  int
}

func (s *Server) ReloadServices(services []config.GatewayService) {
	s.servicesMu.Lock()
	defer s.servicesMu.Unlock()
	next := make([]*serviceCredential, 0, len(services))
	for _, service := range services {
		credential := &serviceCredential{GatewayService: service}
		credential.Config.MayPost = slices.Clone(service.Config.MayPost)
		credential.Config.Kinds = slices.Clone(service.Config.Kinds)
		for _, previous := range s.services {
			if previous.Config.Name == service.Config.Name && previous.Config.TokenRef == service.Config.TokenRef && previous.TokenHash == service.TokenHash && slices.Equal(previous.Config.MayPost, service.Config.MayPost) && slices.Equal(previous.Config.Kinds, service.Config.Kinds) {
				credential = previous
			}
		}
		next = append(next, credential)
	}
	s.services = next
}

func (s *Server) serviceForToken(token string) *serviceCredential {
	hash := sha256.Sum256([]byte(token))
	s.servicesMu.RLock()
	defer s.servicesMu.RUnlock()
	var matched *serviceCredential
	// Every candidate, including misses, compares equal-sized digests without an early exit.
	for _, service := range s.services {
		if subtle.ConstantTimeCompare(hash[:], service.TokenHash[:]) == 1 {
			matched = service
		}
	}
	return matched
}

func (s *serviceCredential) retryAfter(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.window.IsZero() || !now.Before(s.window.Add(servicePostWindow)) {
		s.window, s.posts = now, 0
	}
	if s.posts >= servicePostLimit {
		return s.window.Add(servicePostWindow).Sub(now)
	}
	s.posts++
	return 0
}

func serviceInboxBot(r *http.Request) (string, bool) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/v1/bots/")
	bot, suffix, found := strings.Cut(rest, "/")
	return bot, ok && found && bot != "" && bot != "." && bot != ".." && suffix == "inbox" && r.URL.RawPath == ""
}

func (s *Server) serviceBoundary(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := auth.ExtractBearer(r.Header.Get("Authorization"))
		service := s.serviceForToken(token)
		bot, inbox := serviceInboxBot(r)
		if service == nil {
			// Failed inbox bearers never fall back to a cookie or anonymous owner attribution.
			if inbox && token != "" {
				if _, err := s.authenticate(r, true); err != nil {
					s.auditServicePost("unknown", bot, "", "invalid_token")
					s.jsonErr(w, http.StatusForbidden, "forbidden")
					return
				}
			}
			next.ServeHTTP(w, r)
			return
		}
		if !inbox || r.Method != http.MethodPost || r.Header.Get("Upgrade") != "" {
			s.auditServicePost(service.Config.Name, bot, "", "route_forbidden")
			s.jsonErr(w, http.StatusForbidden, "forbidden")
			return
		}
		s.handleServiceInbox(w, r, bot, service)
	})
}

func (s *Server) auditServicePost(name, bot, kind, reason string) {
	s.log.Info("service inbox post", "service", name, "bot", bot, "kind", kind, "reason", reason)
}

func (s *Server) handleServiceInbox(w http.ResponseWriter, r *http.Request, botID string, service *serviceCredential) {
	reason, kind := "invalid_body", ""
	defer func() { s.auditServicePost(service.Config.Name, botID, kind, reason) }()
	if !slices.Contains(service.Config.MayPost, botID) {
		reason = "bot_forbidden"
		s.jsonErr(w, http.StatusForbidden, "forbidden")
		return
	}
	var body console.InboxInput
	if !s.decodeConsoleJSON(w, r, &body) {
		return
	}
	kind = body.Kind
	if !slices.Contains([]string{"task", "question", "answer", "result", "fyi"}, kind) {
		kind = "unknown"
	}
	if !slices.Contains(service.Config.Kinds, kind) {
		reason = "kind_forbidden"
		s.jsonErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if strings.TrimSpace(body.Body) == "" || len(body.Body) > memory.MaxInboxBody {
		s.jsonErr(w, http.StatusBadRequest, "invalid inbox body")
		return
	}
	// Holding the read lock through admission fences requests decoded before a reload.
	s.servicesMu.RLock()
	defer s.servicesMu.RUnlock()
	if !slices.Contains(s.services, service) {
		reason = "revoked"
		s.jsonErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if retry := service.retryAfter(time.Now()); retry > 0 {
		reason = "rate_limited"
		w.Header().Set("Retry-After", strconv.FormatInt(int64((retry+time.Second-1)/time.Second), 10))
		s.jsonErr(w, http.StatusTooManyRequests, "rate limited")
		return
	}
	if s.cfg.Bots == nil || s.cfg.Inbox == nil || !s.teamsReady() {
		reason = "unavailable"
		s.jsonErr(w, http.StatusServiceUnavailable, "inbox unavailable")
		return
	}
	bot, err := s.cfg.Bots.Get(r.Context(), botID)
	if err != nil || !bot.GetEnabled() || bot.GetOwner() == "" {
		reason = "bot_forbidden"
		s.jsonErr(w, http.StatusForbidden, "forbidden")
		return
	}
	sender := "service:" + service.Config.Name
	item, err := s.cfg.Inbox.Post(r.Context(), &pb.BotInboxItem{
		Recipient: botID, Sender: sender, RequestedBy: sender,
		TaskClaims: turn.ClaimsToProto(&types.Claims{UserID: "bot:" + botID}),
		Kind:       pb.InboxKind(pb.InboxKind_value["INBOX_KIND_"+strings.ToUpper(kind)]),
		Subject:    body.Subject, Body: body.Body, Priority: body.Priority,
		SharedConversation: new(true), UntrustedExposure: true, ExposureClassified: true,
		ConnectorProvenance: turn.ProvenanceUnknown,
	})
	if err != nil {
		reason = "post_failed"
		s.jsonErr(w, inboxStatusFor(err), "inbox post failed")
		return
	}
	reason = "accepted"
	respondJSON(w, http.StatusCreated, console.InboxViewOf(item, true))
}

func (s *Server) validateUserToken(token string) (*types.Claims, error) {
	if s.serviceForToken(token) != nil {
		return nil, errServiceCredential
	}
	claims, err := s.cfg.JWTValidator.Validate(token)
	if err == nil && strings.HasPrefix(claims.UserID, "service:") {
		return nil, errServiceCredential
	}
	return claims, err
}
