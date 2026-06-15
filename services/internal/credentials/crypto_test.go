package credentials_test

import (
	"encoding/base64"
	"testing"

	"github.com/helmsman/helmsman/internal/credentials"
)

// testKey matches the gateway's test key (base64 of 32 bytes).
const testKey = "kWdxT0dJta+Z0FWtlGDuqSotP92f7/9A1WONuTe99P4="

// nodeBlob was produced by the gateway's Node AES-256-GCM encryptSecret
// (nonce||ciphertext||tag) over "hello-cross-lang" with testKey — proving the
// Go worker decrypts exactly what the Node gateway encrypts.
const nodeBlob = "b2VsYE1pvNagaUPDnvUwHGizZWX2s88Q7XuUP9cRZwua29FOOhVpY4gF4gs="

func TestDecrypt_CrossLanguageFromNode(t *testing.T) {
	t.Setenv(credentials.EnvKey, testKey)
	blob, err := base64.StdEncoding.DecodeString(nodeBlob)
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	got, err := credentials.Decrypt(blob)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if got != "hello-cross-lang" {
		t.Errorf("decrypt = %q, want %q", got, "hello-cross-lang")
	}
}

func TestDecrypt_TamperedFails(t *testing.T) {
	t.Setenv(credentials.EnvKey, testKey)
	blob, _ := base64.StdEncoding.DecodeString(nodeBlob)
	blob[len(blob)-1] ^= 0xff // corrupt the tag
	if _, err := credentials.Decrypt(blob); err == nil {
		t.Error("expected decrypt of tampered blob to fail")
	}
}

func TestDecrypt_BadKeyRejected(t *testing.T) {
	t.Setenv(credentials.EnvKey, "too-short")
	blob, _ := base64.StdEncoding.DecodeString(nodeBlob)
	if _, err := credentials.Decrypt(blob); err == nil {
		t.Error("expected error for a non-32-byte key")
	}
}

func TestDecrypt_ShortBlobRejected(t *testing.T) {
	t.Setenv(credentials.EnvKey, testKey)
	if _, err := credentials.Decrypt([]byte{1, 2, 3}); err == nil {
		t.Error("expected error for a too-short blob")
	}
}
