package transport_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/fakecontroller"
	"github.com/machinarchy/machinarchy-agent/internal/transport"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// authority returns a CA in PEM form and a server configuration with a
// certificate it signed for the given name and addresses, as a public or
// private authority would.
func authority(t *testing.T, name string, addresses ...net.IP) (*tls.Config, []byte) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "authority"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(3), NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		DNSNames: []string{name}, IPAddresses: addresses,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}}},
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
}

func TestServerCertificate(t *testing.T) {
	const token = "enroll-0123456789abcdef0123456789abcdef"
	first, second, other := testKey(1), testKey(4), testKey(5)
	pins := []ed25519.PublicKey{first.Public().(ed25519.PublicKey), second.Public().(ed25519.PublicKey)}
	hour := time.Hour

	pinned := func(signer ed25519.PrivateKey, name string, from, to time.Duration) *tls.Config {
		config, err := fakecontroller.NewPinnedTLS(signer, name, time.Now().Add(from), time.Now().Add(to))
		if err != nil {
			t.Fatal(err)
		}
		return config
	}
	loopback := net.IPv4(127, 0, 0, 1)
	older, olderCA := authority(t, "localhost", loopback)
	named, namedCA := authority(t, agentv1.GatewayCertificateName, loopback)
	upper, upperCA := authority(t, strings.ToUpper(agentv1.GatewayCertificateName), loopback)
	elsewhere, elsewhereCA := authority(t, "other.example")
	_, unrelatedCA := authority(t, "localhost", loopback)

	for name, tc := range map[string]struct {
		server *tls.Config
		ca     []byte
		want   string // part of the error; empty when the agent accepts
	}{
		"signed by the pinned key":        {server: pinned(first, agentv1.GatewayCertificateName, -hour, hour)},
		"signed by the second of two":     {server: pinned(second, agentv1.GatewayCertificateName, -hour, hour)},
		"pinned with a CA file as well":   {server: pinned(first, agentv1.GatewayCertificateName, -hour, hour), ca: unrelatedCA},
		"signed by another key":           {server: pinned(other, agentv1.GatewayCertificateName, -hour, hour), want: "another server"},
		"over":                            {server: pinned(first, agentv1.GatewayCertificateName, -2*hour, -hour), want: "clock"},
		"not valid yet":                   {server: pinned(first, agentv1.GatewayCertificateName, hour, 2*hour), want: "clock"},
		"the name from an authority":      {server: named, ca: namedCA, want: "another server"},
		"the name in other letters":       {server: upper, ca: upperCA, want: "another server"},
		"pinned key but another name":     {server: pinned(first, "localhost", -hour, hour), want: "x509"},
		"a trusted authority, other host": {server: elsewhere, ca: elsewhereCA, want: "x509"},
		"older server with its CA file":   {server: older, ca: olderCA},
		"older server without a CA file":  {server: older, want: "x509"},
		"older server with another CA":    {server: older, ca: unrelatedCA, want: "x509"},
	} {
		t.Run(name, func(t *testing.T) {
			controller, err := fakecontroller.Start(context.Background(), first, token, fakecontroller.WithTLS(tc.server))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(controller.Close)
			options := transport.Options{ServerURL: controller.URL(), ControllerKeys: pins}
			if tc.ca != nil {
				options.CAFile = filepath.Join(t.TempDir(), "ca.pem")
				if err := os.WriteFile(options.CAFile, tc.ca, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			agent := testKey(2)
			request, err := agentv1.Seal(agent, agentv1.KindRegisterRequest, &agentv1.RegisterRequest{
				ProtocolVersion: agentv1.ProtocolVersion, RequestID: "request-0001", EnrollmentToken: token,
				AgentPublicKey: agent.Public().(ed25519.PublicKey), AgentVersion: "test", Hostname: "host", OS: "linux", Architecture: "amd64",
				Capabilities: []string{agentv1.CapabilityRuntimeInfo}, SentAt: time.Now().UTC(),
			})
			if err != nil {
				t.Fatal(err)
			}
			client, err := transport.Dial(options)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close() }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err = client.Register(ctx, request)
			// A call made while the channel is still connecting fails before
			// any handshake result.
			for tc.want == "" && err != nil && ctx.Err() == nil {
				time.Sleep(10 * time.Millisecond)
				_, err = client.Register(ctx, request)
			}
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("want an error with %q, got %v", tc.want, err)
			}
		})
	}
}

// A controller chooses its own certificate by what the agent offers in ALPN.
func TestOffersPinnedProtocol(t *testing.T) {
	server, err := fakecontroller.NewPinnedTLS(testKey(1), agentv1.GatewayCertificateName, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	offered := make(chan []string, 1)
	server.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		select {
		case offered <- hello.SupportedProtos:
		default:
		}
		return nil, nil
	}
	controller, err := fakecontroller.Start(context.Background(), testKey(1), "enroll-0123456789abcdef0123456789abcdef", fakecontroller.WithTLS(server))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(controller.Close)
	client, err := transport.Dial(transport.Options{ServerURL: controller.URL()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	select {
	case protocols := <-offered:
		if !slices.Contains(protocols, agentv1.PinnedALPN) || !slices.Contains(protocols, "h2") {
			t.Fatalf("offered %v", protocols)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no handshake")
	}
}
