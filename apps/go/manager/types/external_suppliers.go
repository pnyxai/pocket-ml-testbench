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
