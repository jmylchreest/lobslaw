package config

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jmylchreest/lobslaw/pkg/types"
)

// GatewayServiceConfig keeps machine credentials separate from human authentication.
type GatewayServiceConfig struct {
	Name     string   `koanf:"name"`
	TokenRef string   `koanf:"token_ref"`
	MayPost  []string `koanf:"may_post"`
	Kinds    []string `koanf:"kinds"`
}

// GatewayService retains only a digest so resolved credentials cannot enter config views.
type GatewayService struct {
	Config    GatewayServiceConfig
	TokenHash [sha256.Size]byte `json:"-"`
}

var serviceNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// ValidateGatewayServices checks grants without resolving tokens, which may live in a vault.
func ValidateGatewayServices(services []GatewayServiceConfig) error {
	names := make(map[string]bool, len(services))
	for _, service := range services {
		if len(service.Name) > MaxServiceNameBytes || !serviceNamePattern.MatchString(service.Name) || names[service.Name] {
			return fmt.Errorf("%w: gateway.services requires unique lowercase service names of at most %d bytes", types.ErrInvalidConfig, MaxServiceNameBytes)
		}
		names[service.Name] = true
		if len(service.MayPost) == 0 || len(service.Kinds) == 0 {
			return fmt.Errorf("%w: gateway service %q requires non-empty may_post and kinds", types.ErrInvalidConfig, service.Name)
		}
		for _, bot := range service.MayPost {
			if strings.TrimSpace(bot) == "" || strings.ContainsAny(bot, "/:*\\") || strings.TrimSpace(bot) != bot {
				return fmt.Errorf("%w: gateway service %q requires explicit bot ids", types.ErrInvalidConfig, service.Name)
			}
		}
		for _, kind := range service.Kinds {
			if !slices.Contains([]string{"task", "question", "answer", "result", "fyi"}, kind) {
				return fmt.Errorf("%w: gateway service %q has an unknown inbox kind", types.ErrInvalidConfig, service.Name)
			}
		}
		if scheme, rest, ok := strings.Cut(service.TokenRef, ":"); !ok || scheme == "" || rest == "" {
			return fmt.Errorf("%w: gateway service %q requires a scheme:ref token_ref", types.ErrInvalidConfig, service.Name)
		}
	}
	return nil
}

// ResolveGatewayServices validates every grant before publishing any new credentials.
func ResolveGatewayServices(services []GatewayServiceConfig, resolve func(string) (string, error)) ([]GatewayService, error) {
	if err := ValidateGatewayServices(services); err != nil {
		return nil, err
	}
	out := make([]GatewayService, 0, len(services))
	hashes := make(map[[sha256.Size]byte]bool, len(services))
	for _, service := range services {
		token, err := resolve(service.TokenRef)
		if err != nil {
			return nil, fmt.Errorf("%w: gateway service %q token_ref could not be resolved", types.ErrInvalidConfig, service.Name)
		}
		if len(token) < MinServiceTokenBytes || strings.TrimSpace(token) == "" {
			return nil, fmt.Errorf("%w: gateway service %q token must contain at least %d bytes", types.ErrInvalidConfig, service.Name, MinServiceTokenBytes)
		}
		hash := sha256.Sum256([]byte(token))
		if hashes[hash] {
			return nil, fmt.Errorf("%w: gateway services must use distinct tokens", types.ErrInvalidConfig)
		}
		hashes[hash] = true
		service.MayPost = slices.Clone(service.MayPost)
		service.Kinds = slices.Clone(service.Kinds)
		out = append(out, GatewayService{Config: service, TokenHash: hash})
	}
	return out, nil
}
