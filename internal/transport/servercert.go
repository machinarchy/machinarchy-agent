package transport

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// verifyPinnedOrAuthority makes config accept a server whose certificate a
// pinned controller key signed, or one that is valid for host in the usual way
// (system roots and config.RootCAs).
//
// Go cannot be told of the first kind, so its own check is switched off and
// verifyServer does the whole check in its place. The handshake still proves
// that the server holds the key of its certificate.
func verifyPinnedOrAuthority(config *tls.Config, host string, keys []ed25519.PublicKey) {
	roots := config.RootCAs
	config.NextProtos = []string{agentv1.PinnedALPN} // gRPC adds h2
	config.InsecureSkipVerify = true                 // #nosec G402 -- VerifyConnection does the whole check.
	config.VerifyConnection = func(state tls.ConnectionState) error {
		return verifyServer(state.PeerCertificates, roots, host, keys, time.Now())
	}
}

// verifyServer checks the certificate chain the server sent. A certificate with
// the gateway name is judged by the pinned keys alone: no authority can vouch
// for it, and nothing else is tried after a failure.
func verifyServer(chain []*x509.Certificate, roots *x509.CertPool, host string, keys []ed25519.PublicKey, now time.Time) error {
	if len(chain) == 0 || host == "" {
		return errors.New("the server's certificate cannot be checked: no certificate or no host name")
	}
	leaf := chain[0]
	gateway := func(name string) bool { return strings.EqualFold(name, agentv1.GatewayCertificateName) }
	if !slices.ContainsFunc(leaf.DNSNames, gateway) {
		intermediates := x509.NewCertPool()
		for _, certificate := range chain[1:] {
			intermediates.AddCert(certificate)
		}
		_, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: intermediates, CurrentTime: now})
		return err
	}
	signed := func(key ed25519.PublicKey) bool {
		issuer := &x509.Certificate{PublicKey: key, PublicKeyAlgorithm: x509.Ed25519}
		return issuer.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) == nil
	}
	if !slices.ContainsFunc(keys, signed) {
		return errors.New("this is another server: no pinned controller key signed its certificate; check the server URL and the pinned keys")
	}
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return errors.New("the server's certificate is not valid at this time: check this host's clock")
	}
	return nil
}
