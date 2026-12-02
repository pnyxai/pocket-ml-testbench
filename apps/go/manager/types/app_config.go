package types

import (
	"sync/atomic"

	"packages/mongodb"
	"packages/pocket"

	"github.com/rs/zerolog"
	"go.temporal.io/sdk/client"
)

type App struct {
	Logger          *zerolog.Logger
	Config          *Config
	Mongodb         mongodb.MongoDb
	ExternalMongoDb mongodb.MongoDb
	PocketClient    *pocket.Client
	TemporalClient  client.Client
	externalModels  atomic.Pointer[[]ExternalModelDoc]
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
