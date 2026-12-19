package envfilter

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type sample struct {
	DB   int    `env:"SAMPLE_DB"`
	TLS  bool   `env:"SAMPLE_TLS"`
	Host string `env:"SAMPLE_HOST"`
	On   *bool  `env:"SAMPLE_ON"`
}

func TestApply(t *testing.T) {
	t.Setenv("SAMPLE_DB", "abc")
	t.Setenv("SAMPLE_TLS", "maybe")
	t.Setenv("SAMPLE_HOST", "h")
	t.Setenv("SAMPLE_ON", "yes")

	cfg := &sample{DB: 3}
	err := Apply(cfg)
	require.ErrorIs(t, err, ErrInvalid)
	assert.Contains(t, err.Error(), "SAMPLE_DB, SAMPLE_ON, SAMPLE_TLS")
	assert.NotContains(t, err.Error(), "abc")
	assert.NotContains(t, err.Error(), "maybe")
	assert.Equal(t, 3, cfg.DB)
	assert.Equal(t, "h", cfg.Host)
	assert.Nil(t, cfg.On)
}

func TestApplyNoError(t *testing.T) {
	t.Setenv("SAMPLE_DB", "7")
	cfg := &sample{}
	require.NoError(t, Apply(cfg))
	assert.Equal(t, 7, cfg.DB)
}
