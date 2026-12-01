package types

import (
	"net/http"
	"sync/atomic"

	"packages/mongodb"

	"github.com/rs/zerolog"
	"go.temporal.io/sdk/client"

	"packages/pocket"
)

type App struct {
	Logger             *zerolog.Logger
	Config             *Config
	TemporalClient     client.Client
	PocketClient       *pocket.Client
	Mongodb            mongodb.MongoDb
	ExternalMongoDb    mongodb.MongoDb
	KeysMongodb        mongodb.MongoDb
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
