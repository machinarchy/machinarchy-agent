package transport

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"testing"
)

func TestClientCertificateHoldsIdentityKey(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	certificate, err := clientCertificate(key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	public, ok := parsed.PublicKey.(ed25519.PublicKey)
	if !ok || !public.Equal(key.Public()) {
		t.Fatal("certificate does not hold the identity key")
	}
	if err := parsed.CheckSignature(parsed.SignatureAlgorithm, parsed.RawTBSCertificate, parsed.Signature); err != nil {
		t.Fatalf("certificate is not self-signed: %v", err)
	}
}

func TestDialRefusesInvalidIdentityKey(t *testing.T) {
	_, err := Dial(Options{ServerURL: "https://127.0.0.1:1", IdentityKey: ed25519.PrivateKey("short")})
	if err == nil {
		t.Fatal("invalid identity key accepted")
	}
}
