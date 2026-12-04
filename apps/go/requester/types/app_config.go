package types

import (
	"context"
	"net/http"
	"sync/atomic"

	"packages/mongodb"

	"github.com/rs/zerolog"
	"go.temporal.io/sdk/client"

	"packages/pocket"
)

// LLMTokenResolver returns the provider key stored under an id. The OpenBao
// implementation lives in package llmtokens; x.Initialize installs it.
type LLMTokenResolver interface {
	Resolve(ctx context.Context, id string) (string, error)
}

type App struct {
	Logger             *zerolog.Logger
	Config             *Config
	TemporalClient     client.Client
	PocketClient       *pocket.Client
	Mongodb            mongodb.MongoDb
	ExternalMongoDb    mongodb.MongoDb
	LLMTokens          LLMTokenResolver
	externalBindings   atomic.Pointer[map[string]ExternalBinding]
	ExternalHttpClient *http.Client
}

func (a *App) GetExternalBindings() map[string]ExternalBinding {
	p := a.externalBindings.Load()
	if p == nil {
		return nil
	}
	return *p
}

func (a *App) SetExternalBindings(bindings map[string]ExternalBinding) {
	a.externalBindings.Store(&bindings)
}
