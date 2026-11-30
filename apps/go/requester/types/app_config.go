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
	externalModels     atomic.Pointer[[]ExternalModelDoc]
	ExternalHttpClient *http.Client
}

// GetExternalModels returns a snapshot of the currently active external models.
// It is safe for concurrent use by Temporal workflows and the refresh ticker.
func (a *App) GetExternalModels() []ExternalModelDoc {
	p := a.externalModels.Load()
	if p == nil {
		return nil
	}
	return *p
}

// SetExternalModels atomically replaces the cached active external models.
func (a *App) SetExternalModels(models []ExternalModelDoc) {
	a.externalModels.Store(&models)
}
