// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// Remote S2S (tacplus#204), Go leg: two sites in process, each with its own
// fake kernel (signing key, issuer, JWKS) and CA, over real TLS sockets. Site
// A's relay reaches site B's relay through the generated remote client group
// (sm.Remote()); site B serves the generated Relay wrapper behind the
// generated authorizer, as its ServiceManager wires them. The declared peer is
// admitted; a wrong identity, a wrong peer and a wrong server certificate are
// refused. The twin of remote_s2s_test.rs; run.sh copies it into the
// generated s2sm package.
package sm

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	stdx509 "crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"example.com/relay/tacplus/model/chassis/grpcserver"
	wrapperJwk "example.com/relay/tacplus/model/chassis/jwk"
	keylib "example.com/relay/tacplus/model/chassis/key"
	"example.com/relay/tacplus/model/chassis/remotesite"
	"example.com/relay/tacplus/model/chassis/servicemanager"
	tokenlib "example.com/relay/tacplus/model/chassis/token"
	smremote "example.com/relay/tacplus/model/s2sm/grpc/clients/remote"
	relay_fe "example.com/relay/tacplus/model/s2sm/grpc/servers/svc/relay"
	relay_pb "example.com/relay/tacplus/model/types/svc/relay"
	grpcconfig_pb "example.com/relay/tacplus/model/types/sys/grpcconfig"
	host_pb "example.com/relay/tacplus/model/types/sys/host"
	jwk_pb "example.com/relay/tacplus/model/types/sys/jwk"
	key_pb "example.com/relay/tacplus/model/types/sys/key"
	x509_pb "example.com/relay/tacplus/model/types/sys/x509"
)

// site is one site: its own kernel (signing key and issuer), trust domain and CA.
type site struct {
	name, td, issuer string
	kernel           *keylib.ImmutableKey
	caKey            *ecdsa.PrivateKey
	ca               *stdx509.Certificate
	caPEM            string
}

func newSite(t *testing.T, name, td string) *site {
	t.Helper()
	pk, err := keylib.NewEd25519Key()
	if err != nil {
		t.Fatal(err)
	}
	kernel, err := keylib.NewImmutableKey(pk)
	if err != nil {
		t.Fatal(err)
	}
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &stdx509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name + "-ca"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: stdx509.KeyUsageCertSign,
	}
	der, err := stdx509.CreateCertificate(rand.Reader, tmpl, tmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := stdx509.ParseCertificate(der)
	return &site{name: name, td: td, issuer: "https://kernel." + td, kernel: kernel, caKey: caKey, ca: ca,
		caPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
}

func (s *site) spiffe(path string) string {
	return fmt.Sprintf("spiffe://%s/system/services/%s", s.td, path)
}

// serving is a serving certificate naming service in this site's trust domain.
func (s *site) serving(t *testing.T, service string) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	uri, _ := url.Parse(s.spiffe(service))
	tmpl := &stdx509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: service},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: stdx509.KeyUsageDigitalSignature, ExtKeyUsage: []stdx509.ExtKeyUsage{stdx509.ExtKeyUsageServerAuth},
		URIs: []*url.URL{uri},
	}
	der, err := stdx509.CreateCertificate(rand.Reader, tmpl, s.ca, &key.PublicKey, s.caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der, s.ca.Raw}, PrivateKey: key}
}

func (s *site) jwksURI() string { return "https://" + s.td + "/.well-known/jwks.json" }

func (s *site) jwks(t *testing.T) []byte {
	pub := s.kernel.PublicKey().(ed25519.PublicKey)
	b, err := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "OKP", "alg": "EdDSA", "kid": s.kernel.Proto().Id, "use": "sig", "crv": "Ed25519",
		"x": base64.RawURLEncoding.EncodeToString(pub),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// asRemote is this site as another site configures it.
func (s *site) asRemote(endpoints map[string]string) remotesite.SiteConfig {
	return remotesite.SiteConfig{Name: s.name, TrustDomain: s.td, Issuer: s.issuer, JwksURI: s.jwksURI(),
		TrustedCAsPEM: s.caPEM, Endpoints: endpoints}
}

// external is a token this site's kernel mints for sub and aud.
func (s *site) external(t *testing.T, sub, aud string, customize func(*tokenlib.TokenWrapper)) string {
	t.Helper()
	tok := tokenlib.NewImmutableToken(nil).SetIssuer(s.issuer).SetAudience(aud).SetSubject(sub).
		SetNamespace("/system").SetTokenUse("external").SetExpiration(time.Now().Add(10 * time.Minute).Unix())
	if customize != nil {
		customize(tok)
	}
	if err := tok.Sign(s.kernel); err != nil {
		t.Fatal(err)
	}
	return tok.GetBase64()
}

// local is a local service token this site's kernel mints for service.
func (s *site) local(t *testing.T, service string) string {
	t.Helper()
	tok := tokenlib.NewImmutableToken(nil).SetIssuer(s.issuer).SetAudience("relay").SetSubject(service).
		SetSubType("service").SetNamespace("/system").SetExpiration(time.Now().Add(10 * time.Minute).Unix())
	if err := tok.Sign(s.kernel); err != nil {
		t.Fatal(err)
	}
	return tok.GetBase64()
}

func fetchFrom(t *testing.T, sites ...*site) remotesite.JwksFetch {
	docs := map[string][]byte{}
	for _, s := range sites {
		docs[s.jwksURI()] = s.jwks(t)
	}
	return func(_ context.Context, uri, _ string) ([]byte, error) {
		if d, ok := docs[uri]; ok {
			return d, nil
		}
		return nil, fmt.Errorf("no JWKS at %s", uri)
	}
}

// echo answers Get with the verified caller's subject.
type echo struct{}

func (echo) Get(_ context.Context, caller *servicemanager.Caller, req *relay_pb.Note) (*relay_pb.Note, error) {
	sub := ""
	if caller != nil && caller.Token() != nil {
		sub = caller.Token().GetSubject()
	}
	return &relay_pb.Note{M: req.GetM() + "|" + sub}, nil
}

func (echo) Ping(_ context.Context, _ *servicemanager.Caller, req *relay_pb.Note) (*relay_pb.Note, error) {
	return req, nil
}

// serve serves relay at s as its ServiceManager does: the generated wrapper
// behind the generated authorizer (its own kernel's keys, the remote sites it
// admits from) and its enforcing interceptors, over TLS with cert.
func serve(t *testing.T, s *site, remote []remotesite.SiteConfig, fetch remotesite.JwksFetch, cert tls.Certificate) string {
	t.Helper()
	auth, err := grpcserver.NewAuthorizer(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	sites, err := remotesite.New(s.name, remote, fetch)
	if err != nil {
		t.Fatal(err)
	}
	sites.RefreshAll(context.Background())
	auth.SetRemoteSites(sites)
	// The site's own kernel's keys, as the authorizer's JWK view delivers them.
	ownJwk, err := wrapperJwk.NewImmutableJwk(&jwk_pb.Jwk{
		Kid: s.kernel.Proto().Id, Kty: key_pb.KeyType_KEY_TYPE_OKP, Crv: "Ed25519", Alg: "EdDSA",
		X: base64.RawURLEncoding.EncodeToString(s.kernel.PublicKey().(ed25519.PublicKey)),
	})
	if err != nil {
		t.Fatal(err)
	}
	auth.JwkCache().Load([]*wrapperJwk.ImmutableJwk{ownJwk})
	relay_fe.RegisterRelayMethodAuth(auth)
	wrapper := relay_fe.NewRelay(echo{})
	wrapper.SetAuthorizeFunc(auth.Authorize)
	wrapper.SetAuthenticateFunc(auth.Authenticate)
	wrapper.SetAuthenticateAtOrBelowFunc(auth.AuthenticateAtOrBelow)
	srv := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13})),
		grpc.UnaryInterceptor(auth.EnforcingUnaryInterceptor()),
	)
	if err := wrapper.RegisterServices(srv); err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

// clientsAtA is site A's remote client group, reaching server as site "b",
// each call carrying the token mint makes for (site, target).
func clientsAtA(t *testing.T, server remotesite.SiteConfig, mint func(site, target string) string) *smremote.Clients {
	t.Helper()
	sites, err := remotesite.New("a", []remotesite.SiteConfig{server}, fetchFrom(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sites.Close)
	c := smremote.New(func(site, target string) func() (string, error) {
		tok := mint(site, target)
		return func() (string, error) { return tok, nil }
	})
	c.SetSites(sites)
	return c
}

func note() *relay_pb.Note { return &relay_pb.Note{M: "hello"} }

func requireRefused(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s must be refused", what)
	}
	if c := status.Code(err); c != codes.Unauthenticated && c != codes.PermissionDenied {
		t.Fatalf("%s: want UNAUTHENTICATED or PERMISSION_DENIED, got %v: %v", what, c, err)
	}
}

func runRemoteCases(t *testing.T, bTD string) {
	a := newSite(t, "a", "a.example")
	b := newSite(t, "b", bTD)
	addr := serve(t, b, []remotesite.SiteConfig{a.asRemote(nil)}, fetchFrom(t, a), b.serving(t, "relay"))
	bCfg := b.asRemote(map[string]string{"relay": addr})
	ctx := context.Background()

	clients := clientsAtA(t, bCfg, func(site, target string) string {
		return a.external(t, a.spiffe("relay"), remotesite.Audience(site, target), nil)
	})
	if got := clients.Relay().Sites(); len(got) != 1 || got[0] != "b" {
		t.Fatalf("Sites() = %v", got)
	}
	rc, err := clients.Relay().RelayClient("b")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := rc.Get(ctx, note())
	if err != nil {
		t.Fatalf("the declared peer is admitted: %v", err)
	}
	if want := "hello|" + a.spiffe("relay"); resp.GetM() != want {
		t.Fatalf("the handler sees %q, want %q", resp.GetM(), want)
	}
	_, err = rc.Ping(ctx, note())
	requireRefused(t, "Ping, narrowed to stratum", err)

	if _, err := clients.Relay().RelayClient("c"); status.Code(err) != codes.NotFound {
		t.Fatalf("an unknown site: want NOT_FOUND before sending, got %v", err)
	}

	cases := map[string]string{
		"another service of site A":   a.external(t, a.spiffe("stratum"), remotesite.Audience("b", "relay"), nil),
		"a workload of relay":         a.external(t, a.spiffe("relay/workloads/pigeon-01"), remotesite.Audience("b", "relay"), nil),
		"a user":                      a.external(t, a.spiffe("relay"), remotesite.Audience("b", "relay"), func(tw *tokenlib.TokenWrapper) { tw.SetSubType("user") }),
		"a token for another site":    a.external(t, a.spiffe("relay"), remotesite.Audience("c", "relay"), nil),
		"a token for another service": a.external(t, a.spiffe("relay"), remotesite.Audience("b", "other"), nil),
		"an unknown site's key":       newSite(t, "c", "c.example").external(t, a.spiffe("relay"), remotesite.Audience("b", "relay"), nil),
		"a local token of site A":     a.local(t, "relay"),
	}
	if b.td != a.td {
		// In one trust domain both sites' relay is the same identity; across
		// two, site A's kernel cannot assert site B's.
		cases["site A's key asserting site B's relay"] = a.external(t, b.spiffe("relay"), remotesite.Audience("b", "relay"), nil)
	}
	for what, tok := range cases {
		tok := tok
		c := clientsAtA(t, bCfg, func(string, string) string { return tok })
		rc, err := c.Relay().RelayClient("b")
		if err != nil {
			t.Fatal(err)
		}
		_, err = rc.Get(ctx, note())
		requireRefused(t, what, err)
	}

	// Site B's own kernel's local stratum is still admitted locally: the
	// remote path takes nothing from the local one.
	localTok := b.local(t, "stratum")
	c := clientsAtA(t, bCfg, func(string, string) string { return localTok })
	rc, _ = c.Relay().RelayClient("b")
	if _, err := rc.Ping(ctx, note()); err != nil {
		t.Fatalf("a local caller is admitted as before: %v", err)
	}
}

func TestRemoteS2SAnotherTrustDomain(t *testing.T) { runRemoteCases(t, "b.example") }

func TestRemoteS2SSameTrustDomainOtherKeys(t *testing.T) { runRemoteCases(t, "a.example") }

func TestRemoteS2SClientRefusesAWrongServerCertificate(t *testing.T) {
	a := newSite(t, "a", "a.example")
	b := newSite(t, "b", "b.example")
	c := newSite(t, "c", "c.example")
	mint := func(site, target string) string {
		return a.external(t, a.spiffe("relay"), remotesite.Audience(site, target), nil)
	}
	for what, cert := range map[string]tls.Certificate{
		"a certificate for another service of site B": b.serving(t, "other"),
		"a certificate from another site's CA":        c.serving(t, "relay"),
	} {
		addr := serve(t, b, []remotesite.SiteConfig{a.asRemote(nil)}, fetchFrom(t, a), cert)
		clients := clientsAtA(t, b.asRemote(map[string]string{"relay": addr}), mint)
		rc, err := clients.Relay().RelayClient("b")
		if err != nil {
			t.Fatal(err)
		}
		_, err = rc.Get(context.Background(), note())
		if code := status.Code(err); code == codes.OK || code == codes.PermissionDenied || code == codes.Unauthenticated {
			t.Fatalf("%s: the TLS handshake must fail before the server answers, got %v", what, err)
		}
	}
}

func TestRemoteS2SConfigReadsSites(t *testing.T) {
	b := newSite(t, "b", "b.example")
	cfg := &grpcconfig_pb.Config{
		SiteName: "a",
		RemoteSites: []*grpcconfig_pb.RemoteSite{{
			Name: "b", TrustDomain: "b.example", Issuer: b.issuer, JwksUri: b.jwksURI(),
			TrustedCas: []*x509_pb.X509Cert{{Base64: base64.RawURLEncoding.EncodeToString([]byte(b.caPEM))}},
			Endpoints:  []*grpcconfig_pb.RemoteEndpoint{{Service: "relay", Address: &host_pb.Host{Host: "relay.b.example", Port: 443}}},
		}},
	}
	own, sites := remotesite.FromConfig(cfg)
	if own != "a" || len(sites) != 1 || sites[0].Endpoints["relay"] != "relay.b.example:443" {
		t.Fatalf("FromConfig = %q %+v", own, sites)
	}
	reg, err := remotesite.New(own, sites, fetchFrom(t, b))
	if err != nil {
		t.Fatalf("a valid site: %v", err)
	}
	if got := reg.SitesServing("relay"); len(got) != 1 || got[0] != "b" {
		t.Fatalf("SitesServing = %v", got)
	}
}
