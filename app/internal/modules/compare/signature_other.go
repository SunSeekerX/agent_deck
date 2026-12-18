//go:build !windows

package compare

func verifySignature(_ []byte) string { return "unavailable" }
