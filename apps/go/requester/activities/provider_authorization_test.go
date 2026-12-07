package activities

import (
	"context"
	"errors"
	"testing"
	"time"

	"requester/llmtokens"
	"requester/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"
)

type fakeResolver struct {
	key      string
	err      error
	gotID    string
	deadline time.Time
	calls    int
}

func (f *fakeResolver) Resolve(ctx context.Context, id string) (string, error) {
	f.calls++
	f.gotID = id
	f.deadline, _ = ctx.Deadline()
	return f.key, f.err
}

func bearerBinding() types.ExternalBinding {
	return types.ExternalBinding{
		SupplierAddress: "external_some-model",
		ProviderKey:     "some_provider",
		AuthType:        "bearer",
		AuthTokenId:     "5f0c6d1e-0000-4000-8000-000000000001",
	}
}

func applicationError(t *testing.T, err error) *temporal.ApplicationError {
	t.Helper()
	var appErr *temporal.ApplicationError
	require.True(t, errors.As(err, &appErr), "want a temporal application error, got %T: %v", err, err)
	return appErr
}

func TestProviderAuthorization_BearerFromResolver(t *testing.T) {
	resolver := &fakeResolver{key: "sk-secret"}

	got, err := providerAuthorization(context.Background(), resolver, bearerBinding())

	require.NoError(t, err)
	assert.Equal(t, "Bearer sk-secret", got)
	assert.Equal(t, "5f0c6d1e-0000-4000-8000-000000000001", resolver.gotID)
	assert.WithinDuration(t, time.Now().Add(llmTokenResolveTimeout), resolver.deadline, time.Second)
}

func TestProviderAuthorization_Failures(t *testing.T) {
	cases := []struct {
		name         string
		binding      func() types.ExternalBinding
		resolverErr  error
		wantType     string
		nonRetryable bool
		wantCalls    int
	}{
		{"revoked", bearerBinding, llmtokens.ErrRevoked, "LLMTokenRevoked", true, 1},
		{"unavailable", bearerBinding, llmtokens.ErrUnavailable, "LLMTokenUnavailable", false, 1},
		{"stored value unusable", bearerBinding, errors.New(`llm token x has no "value" field`), "LLMTokenInvalid", true, 1},
		{"no auth_token_id", func() types.ExternalBinding {
			b := bearerBinding()
			b.AuthTokenId = ""
			return b
		}, nil, "BadParams", true, 0},
		{"unsupported auth_type", func() types.ExternalBinding {
			b := bearerBinding()
			b.AuthType = "oauth"
			return b
		}, nil, "BadParams", true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolver := &fakeResolver{key: "sk-secret", err: tc.resolverErr}

			got, err := providerAuthorization(context.Background(), resolver, tc.binding())

			assert.Empty(t, got)
			appErr := applicationError(t, err)
			assert.Equal(t, tc.wantType, appErr.Type())
			assert.Equal(t, tc.nonRetryable, appErr.NonRetryable())
			assert.Equal(t, tc.wantCalls, resolver.calls)
			assert.NotContains(t, err.Error(), "sk-secret")
		})
	}
}

func TestProviderAuthorization_NoResolverIsNonRetryable(t *testing.T) {
	_, err := providerAuthorization(context.Background(), nil, bearerBinding())

	appErr := applicationError(t, err)
	assert.True(t, appErr.NonRetryable())
}
