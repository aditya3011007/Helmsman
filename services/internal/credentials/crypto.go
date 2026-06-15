// Package credentials decrypts stored credential secrets on the worker
// (Sprint 11 / S11-04, ADR-030). It is the Go counterpart of the gateway's
// credentials/crypto.ts: AES-256-GCM, key = base64 of 32 bytes from
// CREDENTIALS_ENCRYPTION_KEY, stored blob = nonce(12) || ciphertext || tag(16).
//
// Decrypted plaintext is held only transiently to inject into an outbound
// request; it is never logged, returned, or persisted to node_runs (the worker
// redacts the credential reference from the stored input — see the processor).
package credentials

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"fmt"
	"os"
)

// EnvKey is the environment variable holding the base64-encoded 32-byte key.
// Must match the gateway's CREDENTIALS_ENCRYPTION_KEY (same value, shared).
const EnvKey = "CREDENTIALS_ENCRYPTION_KEY"

const (
	nonceBytes = 12
	keyBytes   = 32
)

// loadKey resolves + validates the 32-byte key from the environment.
func loadKey() ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(os.Getenv(EnvKey))
	if err != nil {
		return nil, fmt.Errorf("credentials: %s is not valid base64: %w", EnvKey, err)
	}
	if len(raw) != keyBytes {
		return nil, fmt.Errorf("credentials: %s must decode to %d bytes, got %d", EnvKey, keyBytes, len(raw))
	}
	return raw, nil
}

// Decrypt reverses the gateway's encryptSecret: blob = nonce || ciphertext ||
// tag. Returns an error on a short blob or a failed GCM auth (tampering).
//
// Go's gcm.Open expects the ciphertext argument to be ciphertext||tag (which is
// what Node's getAuthTag-appended layout gives us once the nonce is stripped).
func Decrypt(blob []byte) (string, error) {
	key, err := loadKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("credentials: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("credentials: new gcm: %w", err)
	}
	if len(blob) < nonceBytes+gcm.Overhead() {
		return "", fmt.Errorf("credentials: ciphertext blob too short (%d bytes)", len(blob))
	}
	nonce := blob[:nonceBytes]
	ciphertext := blob[nonceBytes:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("credentials: decrypt failed (tampered or wrong key): %w", err)
	}
	return string(plaintext), nil
}
