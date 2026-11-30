package client

import (
	"path/filepath"

	"example.com/publicapi/internal/inner"
)

// SocketName is the socket's file name.
const SocketName = "engine.sock"

// Socket uses the internal package inside its body only, as the real
// client's Socket does: nothing in its signature is internal.
func Socket() string {
	return filepath.Join(inner.Dir(), SocketName)
}
