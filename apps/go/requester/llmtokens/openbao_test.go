package llmtokens

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDropExpired_KeepsOnlyLiveEntries(t *testing.T) {
	now := time.Now()
	r := &OpenBaoResolver{cache: map[string]cached{
		"expired": {value: "a", expires: now.Add(-time.Second)},
		"at-ttl":  {value: "b", expires: now},
		"live":    {value: "c", expires: now.Add(time.Second)},
	}}

	r.dropExpired(now)

	assert.Equal(t, map[string]cached{"live": {value: "c", expires: now.Add(time.Second)}}, r.cache)
}
