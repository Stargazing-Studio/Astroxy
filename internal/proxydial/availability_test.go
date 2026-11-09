package proxydial

import (
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVMessChaCha20KeyVector(t *testing.T) {
	assert.Equal(t, "4ae71336e44bf9bf79d2752e234818a5398d01fdf7934d1292c263d374778e1a", hex.EncodeToString(generateChacha20Poly1305Key(make([]byte, 16))))
}
