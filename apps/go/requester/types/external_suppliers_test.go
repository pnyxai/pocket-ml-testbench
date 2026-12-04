package types

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
)

// external_providers documents are hand-written (see scripts/mongodb-loader),
// so auth_token_id may be set, null or absent; the last two must both decode
// to "" so the binding is skipped.
func TestExternalProviderDoc_DecodesAuthTokenId(t *testing.T) {
	cases := []struct {
		name string
		doc  bson.M
		want string
	}{
		{"set", bson.M{"provider_key": "p", "auth_token_id": "uuid-1"}, "uuid-1"},
		{"null", bson.M{"provider_key": "p", "auth_token_id": nil}, ""},
		{"absent", bson.M{"provider_key": "p"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := bson.Marshal(tc.doc)
			require.NoError(t, err)
			var got ExternalProviderDoc
			require.NoError(t, bson.Unmarshal(raw, &got))
			assert.Equal(t, tc.want, got.AuthTokenId)
		})
	}
}
