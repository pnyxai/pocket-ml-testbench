package x

import (
	"testing"

	"requester/types"

	"github.com/stretchr/testify/assert"
)

func TestJoinExternalBindings(t *testing.T) {
	models := []types.ExternalModelDoc{
		{ModelKey: "ok", ActiveProvider: "p_ok", TimeBetweenRelays: 1.5,
			Providers: map[string]types.ProviderModel{"p_ok": {ModelName: "vendor/ok"}}},
		{ModelKey: "no_token", ActiveProvider: "p_no_token",
			Providers: map[string]types.ProviderModel{"p_no_token": {ModelName: "m"}}},
		{ModelKey: "inactive", ActiveProvider: "p_inactive",
			Providers: map[string]types.ProviderModel{"p_inactive": {ModelName: "m"}}},
		{ModelKey: "missing_provider", ActiveProvider: "p_missing",
			Providers: map[string]types.ProviderModel{"p_missing": {ModelName: "m"}}},
		{ModelKey: "unlisted", ActiveProvider: "p_ok",
			Providers: map[string]types.ProviderModel{"other": {ModelName: "m"}}},
	}
	providers := []types.ExternalProviderDoc{
		{ProviderKey: "p_ok", Active: true, EndpointBaseURL: "https://ok.example", AuthType: "bearer", AuthTokenId: "uuid-ok"},
		{ProviderKey: "p_no_token", Active: true, AuthType: "bearer"},
		{ProviderKey: "p_inactive", Active: false, AuthType: "bearer", AuthTokenId: "uuid-inactive"},
	}

	got := joinExternalBindings(models, providers)

	assert.Equal(t, map[string]types.ExternalBinding{
		"external_ok": {
			SupplierAddress:   "external_ok",
			ModelKey:          "ok",
			ProviderKey:       "p_ok",
			ModelName:         "vendor/ok",
			EndpointBaseURL:   "https://ok.example",
			AuthType:          "bearer",
			TimeBetweenRelays: 1.5,
			AuthTokenId:       "uuid-ok",
		},
	}, got)
}
