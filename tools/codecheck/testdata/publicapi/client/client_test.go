package client

import "example.com/publicapi/internal/inner"

// Helper is exported, but a test file is never read.
func Helper() inner.T { return inner.T{} }
