//go:build !windows

package secrets

func protectToken(token string) ([]byte, error) { return []byte(token), nil }

func unprotectToken(data []byte) (string, error) { return string(data), nil }
