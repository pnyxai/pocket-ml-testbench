package types

import "go.mongodb.org/mongo-driver/bson/primitive"

const ExternalSupplierIdentifier = "external_"
const ExternalServiceName = "external"

// ExternalModelDoc holds data from the 'external_models' collection
type ExternalModelDoc struct {
	ModelKey          string                   `bson:"model_key" json:"model_key"`
	TimeBetweenRelays float64                  `bson:"time_between_relays" json:"time_between_relays"`
	ActiveProvider    string                   `bson:"active_provider" json:"active_provider"`
	Providers         map[string]ProviderModel `bson:"providers" json:"providers"`
}

// ProviderModel holds data from the 'providers' sub-collection
type ProviderModel struct {
	ModelName   string `bson:"model_name" json:"model_name"`
	MaxModelLen int64  `bson:"max_model_len" json:"max_model_len"`
}

// ExternalProviderDoc holds data from the 'external_providers' collection
type ExternalProviderDoc struct {
	ProviderKey     string              `bson:"provider_key" json:"provider_key"`
	Active          bool                `bson:"active" json:"active"`
	EndpointBaseURL string              `bson:"endpoint_base_url" json:"endpoint_base_url"`
	AuthType        string              `bson:"auth_type" json:"auth_type"` // "bearer"
	Name            string              `bson:"name" json:"name"`
	KeyID           *primitive.ObjectID `bson:"key_id" json:"key_id"`
}

// ProviderKeyDoc holds data from the 'provider_keys' collection
type ProviderKeyDoc struct {
	ID  primitive.ObjectID `bson:"_id" json:"_id"`
	Key string             `bson:"key" json:"key"`
}

// ExternalBinding is the pre-resolved, non-secret metadata needed to relay to
// an external supplier. The model and provider details are refreshed into a
// process-level cache so the relayer activity can do a local lookup instead of
// querying the database for every relay.
//
// The provider key (the actual secret) is intentionally excluded. Only its
// KeyID is included, so the relayer activity can fetch the secret from the keys
// database at relay time without it ever being written to workflow history.
type ExternalBinding struct {
	SupplierAddress   string              `json:"supplier_address"`
	ModelKey          string              `json:"model_key"`
	ProviderKey       string              `json:"provider_key"`
	ModelName         string              `json:"model_name"`
	EndpointBaseURL   string              `json:"endpoint_base_url"`
	AuthType          string              `json:"auth_type"`
	TimeBetweenRelays float64             `json:"time_between_relays"`
	KeyID             *primitive.ObjectID `json:"key_id,omitempty"`
}
