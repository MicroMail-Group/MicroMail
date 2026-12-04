package pqc

import (
	"bytes"
	"os"
	"testing"
)

func TestHybridEncryptionAndSignatures(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "micromail-pqc-test-*")
	if err != nil {
		t.Fatalf("tempdir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	kr, err := LoadOrGenerateKeyring(tempDir)
	if err != nil {
		t.Fatalf("LoadOrGenerateKeyring: %v", err)
	}

	// Reload from disk to verify persistence
	kr2, err := LoadOrGenerateKeyring(tempDir)
	if err != nil {
		t.Fatalf("reload keyring: %v", err)
	}

	// 1. Hybrid Encryption (X25519 + ML-KEM-768 + XChaCha20-Poly1305)
	plaintext := []byte("From: alice@grimmdev.fyi\r\nSubject: Quantum-safe test\r\n\r\nSecret mail body.")
	sealed, err := kr.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !IsEncrypted(sealed) || bytes.Contains(sealed, []byte("Secret mail body")) {
		t.Fatalf("expected encrypted envelope hiding plaintext")
	}

	opened, err := kr2.Decrypt(sealed)
	if err != nil {
		t.Fatalf("Decrypt with reloaded keyring: %v", err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Fatalf("decrypted mismatch: got %q, want %q", opened, plaintext)
	}

	// Tamper check
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := kr2.Decrypt(tampered); err == nil {
		t.Fatalf("expected authentication error on tampered ciphertext")
	}

	// Legacy plaintext passthrough
	legacy := []byte("legacy unencrypted eml")
	if got, err := kr2.Decrypt(legacy); err != nil || !bytes.Equal(got, legacy) {
		t.Fatalf("expected legacy plaintext passthrough, got %q (err: %v)", got, err)
	}

	// 2. Hybrid Signatures (Ed25519 + ML-DSA-65)
	msg := []byte("From:alice@grimmdev.fyi|To:bob@example.com|Subject:Test")
	sig, err := kr.Sign(msg)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if !kr2.Verify(msg, sig) {
		t.Fatalf("expected hybrid signature to verify")
	}
	if kr2.Verify([]byte("tampered"), sig) {
		t.Fatalf("expected tampered message to fail hybrid signature verification")
	}
}
