// Package llmtokens reads LLM provider tokens from OpenBao by id.
//
// Each testbench token is stored in the KV v2 mount "secret" at
// llm-tokens/testbench/<id>, field "value", and its id is stored in the
// external_providers document as auth_token_id. The requester reads the token here with its own
// role (ml-testbench), whose policy reads only llm-tokens/testbench/*; the key
// never travels in the database or in workflow history.
package llmtokens

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	k8sauth "github.com/openbao/openbao/api/auth/kubernetes/v2"
	"github.com/openbao/openbao/api/v2"
	"github.com/rs/zerolog"
)

const (
	kvMount    = "secret"
	pathPrefix = "llm-tokens/testbench/"
	valueField = "value"

	// cacheTTL bounds how long a revoked token can still be used by this
	// replica, and how often each live token is read from OpenBao.
	cacheTTL = time.Minute

	// OpenBao standbys answer reads from their own copy, which lags the
	// leader: measured in k3d (2026-12-04), a read right after a write
	// returned not-found 4 times in 40 through the Service, and never after
	// 1 s. So not-found is retried for notFoundGrace before it means revoked.
	notFoundGrace = 2 * time.Second
	notFoundRetry = 250 * time.Millisecond

	loginBackoffMin = time.Second
	loginBackoffMax = 30 * time.Second
)

var (
	// ErrRevoked means OpenBao has no token at that id: it was revoked, or
	// never existed.
	ErrRevoked = errors.New("llm token revoked or unknown")
	// ErrUnavailable means OpenBao could not answer: not logged in yet, or
	// failing after the client's own retries.
	ErrUnavailable = errors.New("llm token store unavailable")
)

type cached struct {
	value   string
	expires time.Time
}

// OpenBaoResolver resolves token ids against OpenBao. It logs in once in the
// background (Kubernetes auth), renews, and logs in again at max TTL; it never
// logs in per request.
type OpenBaoResolver struct {
	client *api.Client
	kv     *api.KVv2
	role   string
	logger *zerolog.Logger
	ready  atomic.Bool

	mu    sync.Mutex
	cache map[string]cached
}

// NewOpenBaoResolver builds a resolver for addr and role and starts its login
// loop.
func NewOpenBaoResolver(ctx context.Context, addr, role string, logger *zerolog.Logger) (*OpenBaoResolver, error) {
	cfg := api.DefaultConfig()
	if cfg.Error != nil {
		return nil, cfg.Error
	}
	cfg.Address = addr // DefaultConfig falls back to https://127.0.0.1:8200
	client, err := api.NewClient(cfg)
	if err != nil {
		return nil, err
	}
	client.ClearToken() // only the login loop authenticates this client
	r := &OpenBaoResolver{
		client: client,
		kv:     client.KVv2(kvMount),
		role:   role,
		logger: logger,
		cache:  map[string]cached{},
	}
	go r.run(ctx)
	go r.sweep(ctx)
	return r, nil
}

// Resolve returns the token stored at id. A hit younger than cacheTTL is served
// from memory; misses and failures are never cached.
func (r *OpenBaoResolver) Resolve(ctx context.Context, id string) (string, error) {
	now := time.Now()
	r.mu.Lock()
	if c, ok := r.cache[id]; ok && now.Before(c.expires) {
		r.mu.Unlock()
		return c.value, nil
	}
	r.mu.Unlock()

	if !r.ready.Load() {
		return "", ErrUnavailable
	}
	secret, err := r.kv.Get(ctx, pathPrefix+id)
	for deadline := now.Add(notFoundGrace); errors.Is(err, api.ErrSecretNotFound) && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return "", ErrUnavailable
		case <-time.After(notFoundRetry):
		}
		secret, err = r.kv.Get(ctx, pathPrefix+id)
	}
	if errors.Is(err, api.ErrSecretNotFound) {
		r.forget(id)
		return "", ErrRevoked
	}
	if err != nil {
		// The SDK error holds the path and OpenBao's reply, never a token.
		r.logger.Warn().Err(err).Str("llm_token_id", id).Msg("LLM token read failed")
		return "", ErrUnavailable
	}
	value, ok := secret.Data[valueField].(string)
	if !ok || value == "" {
		return "", fmt.Errorf("llm token %s has no %q field", id, valueField)
	}

	r.mu.Lock()
	r.cache[id] = cached{value: value, expires: now.Add(cacheTTL)}
	r.mu.Unlock()
	return value, nil
}

// sweep drops expired entries every cacheTTL, so a key whose id no provider
// names any more does not stay in memory.
func (r *OpenBaoResolver) sweep(ctx context.Context) {
	ticker := time.NewTicker(cacheTTL)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			r.dropExpired(now)
		}
	}
}

func (r *OpenBaoResolver) dropExpired(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, c := range r.cache {
		if !now.Before(c.expires) {
			delete(r.cache, id)
		}
	}
}

func (r *OpenBaoResolver) forget(id string) {
	r.mu.Lock()
	delete(r.cache, id)
	r.mu.Unlock()
}

func (r *OpenBaoResolver) run(ctx context.Context) {
	backoff := loginBackoffMin
	for ctx.Err() == nil {
		secret, err := r.login(ctx)
		if err != nil {
			r.ready.Store(false)
			r.logger.Warn().Err(err).Dur("retry_in", backoff).Msg("OpenBao login failed, retrying")
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, loginBackoffMax)
			continue
		}
		backoff = loginBackoffMin
		r.client.SetToken(secret.Auth.ClientToken)
		r.ready.Store(true)
		r.logger.Info().Int("ttl_seconds", secret.Auth.LeaseDuration).Msg("OpenBao logged in")
		r.keepAlive(ctx, secret)
	}
	r.ready.Store(false)
}

// login rebuilds the auth method every time: the SDK reads the ServiceAccount
// token file when it is built, and the projected token rotates.
func (r *OpenBaoResolver) login(ctx context.Context) (*api.Secret, error) {
	auth, err := k8sauth.NewKubernetesAuth(r.role)
	if err != nil {
		return nil, err
	}
	secret, err := r.client.Auth().Login(ctx, auth)
	if err == nil && (secret == nil || secret.Auth == nil) {
		err = errors.New("login returned no auth data")
	}
	return secret, err
}

func (r *OpenBaoResolver) keepAlive(ctx context.Context, secret *api.Secret) {
	watcher, err := r.client.NewLifetimeWatcher(&api.LifetimeWatcherInput{Secret: secret})
	if err != nil {
		r.logger.Error().Err(err).Msg("Cannot watch the OpenBao login, logging in again")
		return
	}
	go watcher.Start()
	defer watcher.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case err := <-watcher.DoneCh():
			if err != nil {
				r.logger.Warn().Err(err).Msg("OpenBao renewal failed, logging in again")
			}
			return
		case <-watcher.RenewCh():
		}
	}
}
