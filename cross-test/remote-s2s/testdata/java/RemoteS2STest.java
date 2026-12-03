// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// Remote S2S (tacplus#204), Java leg: two sites in process, each with its own
// fake kernel (signing key, issuer, JWKS) and CA, over real TLS sockets.
// Site A's relay reaches site B's relay through the generated remote client
// (sm.remote()'s RemoteGrpcClients); site B serves the generated Relay
// wrapper behind the generated Authorizer, as its ServiceManager wires them.
// The declared peer is admitted; a wrong identity, a wrong peer and a wrong
// server certificate are refused. run.sh copies it into the generated model's
// test sources in the s2sm package, so it reaches the ServiceManager's
// package-private config conversion. The twin of
// testdata/rust/s2sm/remote_s2s_test.rs.
package com.example.relay.model.s2sm;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.example.relay.model.chassis.grpcserver.Authorizer;
import com.example.relay.model.chassis.key.ImmutableKey;
import com.example.relay.model.chassis.key.KeyHelpers;
import com.example.relay.model.chassis.servicemanager.Caller;
import com.example.relay.model.chassis.servicemanager.RemoteSites;
import com.example.relay.model.chassis.token.TokenWrapper;
import com.example.relay.model.s2sm.internal.grpc.clients.RemoteGrpcClients;
import com.example.relay.model.s2sm.internal.grpc.servers.svc.relay.Relay;
import com.example.relay.model.types.svc.relay.RelayOuterClass.Note;
import com.example.relay.model.types.sys.errors.ProtoException;
import com.example.relay.model.types.sys.grpcconfig.Grpcconfig.Config;
import com.example.relay.model.types.sys.grpcconfig.Grpcconfig.RemoteEndpoint;
import com.example.relay.model.types.sys.grpcconfig.Grpcconfig.RemoteSite;
import com.example.relay.model.types.sys.host.HostOuterClass.Host;
import com.example.relay.model.types.sys.jwk.JwkOuterClass;
import com.example.relay.model.types.sys.key.KeyOuterClass;
import com.example.relay.model.types.sys.x509.X509;
import io.grpc.Server;
import io.grpc.netty.shaded.io.grpc.netty.GrpcSslContexts;
import io.grpc.netty.shaded.io.grpc.netty.NettyServerBuilder;
import io.grpc.netty.shaded.io.netty.handler.ssl.SslContextBuilder;
import io.grpc.netty.shaded.io.netty.handler.ssl.SslProvider;
import java.math.BigInteger;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.PrivateKey;
import java.security.cert.X509Certificate;
import java.security.spec.ECGenParameterSpec;
import java.util.ArrayList;
import java.util.Base64;
import java.util.Date;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.BiFunction;
import org.bouncycastle.asn1.x500.X500Name;
import org.bouncycastle.asn1.x509.BasicConstraints;
import org.bouncycastle.asn1.x509.Extension;
import org.bouncycastle.asn1.x509.GeneralName;
import org.bouncycastle.asn1.x509.GeneralNames;
import org.bouncycastle.cert.X509v3CertificateBuilder;
import org.bouncycastle.cert.jcajce.JcaX509CertificateConverter;
import org.bouncycastle.cert.jcajce.JcaX509v3CertificateBuilder;
import org.bouncycastle.operator.jcajce.JcaContentSignerBuilder;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

class RemoteS2STest {

    private final List<Server> servers = new ArrayList<>();
    private final List<RemoteSites> registries = new ArrayList<>();

    @AfterEach
    void tearDown() {
        servers.forEach(Server::shutdownNow);
        registries.forEach(RemoteSites::close);
    }

    static long nowSecs() {
        return System.currentTimeMillis() / 1000;
    }

    static KeyPair ecKeys() throws Exception {
        KeyPairGenerator g = KeyPairGenerator.getInstance("EC");
        g.initialize(new ECGenParameterSpec("secp256r1"));
        return g.generateKeyPair();
    }

    static String pem(X509Certificate cert) throws Exception {
        return "-----BEGIN CERTIFICATE-----\n"
                + Base64.getMimeEncoder(64, new byte[] {'\n'}).encodeToString(cert.getEncoded())
                + "\n-----END CERTIFICATE-----\n";
    }

    /** A serving certificate chain and its key. */
    record Serving(X509Certificate[] chain, PrivateKey key) {}

    /** One site: its own kernel (signing key and issuer), trust domain and CA. */
    static final class Site {
        final String name;
        final String td;
        final String issuer;
        final ImmutableKey kernel;
        final KeyPair caKeys;
        final X509Certificate ca;
        final String caPem;
        final AtomicLong serial = new AtomicLong(100);

        Site(String name, String td) throws Exception {
            this.name = name;
            this.td = td;
            this.issuer = "https://kernel." + td;
            this.kernel = ImmutableKey.from(KeyHelpers.newEd25519Key());
            this.caKeys = ecKeys();
            X500Name cn = new X500Name("CN=" + name + "-ca");
            X509v3CertificateBuilder b = new JcaX509v3CertificateBuilder(cn, BigInteger.ONE,
                    new Date(System.currentTimeMillis() - 60_000), new Date(System.currentTimeMillis() + 86_400_000L),
                    cn, caKeys.getPublic());
            b.addExtension(Extension.basicConstraints, true, new BasicConstraints(true));
            this.ca = new JcaX509CertificateConverter().getCertificate(
                    b.build(new JcaContentSignerBuilder("SHA256withECDSA").build(caKeys.getPrivate())));
            this.caPem = pem(ca);
        }

        String spiffe(String path) {
            return "spiffe://" + td + "/system/services/" + path;
        }

        /** A serving certificate naming {@code service} in this site's trust domain. */
        Serving serving(String service) throws Exception {
            KeyPair keys = ecKeys();
            X509v3CertificateBuilder b = new JcaX509v3CertificateBuilder(new X500Name("CN=" + name + "-ca"),
                    BigInteger.valueOf(serial.incrementAndGet()),
                    new Date(System.currentTimeMillis() - 60_000), new Date(System.currentTimeMillis() + 86_400_000L),
                    new X500Name("CN=" + service), keys.getPublic());
            b.addExtension(Extension.subjectAlternativeName, false, new GeneralNames(
                    new GeneralName(GeneralName.uniformResourceIdentifier, spiffe(service))));
            X509Certificate leaf = new JcaX509CertificateConverter().getCertificate(
                    b.build(new JcaContentSignerBuilder("SHA256withECDSA").build(caKeys.getPrivate())));
            return new Serving(new X509Certificate[] {leaf, ca}, keys.getPrivate());
        }

        JwkOuterClass.Jwk jwk() {
            byte[] spki = kernel.getPublicKey().getEncoded();
            byte[] raw = new byte[32];
            System.arraycopy(spki, spki.length - 32, raw, 0, 32);
            return JwkOuterClass.Jwk.newBuilder()
                    .setKid(kernel.getProto().getId())
                    .setKty(KeyOuterClass.KeyType.KEY_TYPE_OKP)
                    .setAlg(kernel.getAlg())
                    .setCrv("Ed25519")
                    .setX(Base64.getUrlEncoder().withoutPadding().encodeToString(raw))
                    .build();
        }

        String jwksUri() {
            return "https://" + td + "/.well-known/jwks.json";
        }

        String jwksJson() {
            JwkOuterClass.Jwk j = jwk();
            return "{\"keys\":[{\"kty\":\"OKP\",\"alg\":\"" + j.getAlg() + "\",\"kid\":\"" + j.getKid()
                    + "\",\"use\":\"sig\",\"crv\":\"Ed25519\",\"x\":\"" + j.getX() + "\"}]}";
        }

        /** This site as another site configures it. */
        RemoteSites.SiteConfig asRemote(Map<String, String> endpoints) {
            return new RemoteSites.SiteConfig(name, td, issuer, jwksUri(), caPem, endpoints);
        }

        /** An external token this site's kernel mints for {@code sub} and {@code aud}. */
        String external(String sub, String aud, java.util.function.Consumer<TokenWrapper> customize) {
            TokenWrapper tok = TokenWrapper.create()
                    .setIssuer(issuer)
                    .setAudience(aud)
                    .setSubject(sub)
                    .setNamespace("/system")
                    .setTokenUse("external")
                    .setIssuedAt(nowSecs())
                    .setExpiration(nowSecs() + 600);
            customize.accept(tok);
            tok.sign(kernel);
            return tok.getBase64();
        }

        /** A local service token this site's kernel mints for {@code sub}, for {@code aud}. */
        String local(String sub, String aud) {
            TokenWrapper tok = TokenWrapper.create()
                    .setIssuer(issuer)
                    .setAudience(aud)
                    .setSubject(sub)
                    .setSubType("service")
                    .setNamespace("/system")
                    .setExpiration(nowSecs() + 600);
            tok.sign(kernel);
            return tok.getBase64();
        }
    }

    static RemoteSites.JwksFetch fetchFrom(Site... sites) {
        Map<String, String> docs = new HashMap<>();
        for (Site s : sites) {
            docs.put(s.jwksUri(), s.jwksJson());
        }
        return (uri, roots) -> {
            String doc = docs.get(uri);
            if (doc == null) {
                throw new IllegalStateException("no JWKS at " + uri);
            }
            return doc;
        };
    }

    /** Echoes the verified caller's subject. */
    static final class Echo implements Relay.RelayHandler {
        @Override
        public Note get(Caller caller, Note request) {
            String sub = caller == null ? "" : caller.getSubject();
            return Note.newBuilder().setM(request.getM() + "|" + sub).build();
        }

        @Override
        public Note ping(Caller caller, Note request) {
            return request;
        }
    }

    /**
     * Serves relay at {@code site} as its ServiceManager does: the generated
     * wrapper behind the generated Authorizer (its own kernel's keys, the remote
     * sites it admits from), with the header capture interceptor, over TLS with
     * {@code serving}.
     */
    String serve(Site site, List<RemoteSites.SiteConfig> remote, RemoteSites.JwksFetch fetch, Serving serving) throws Exception {
        JwkOuterClass.Jwk jwk = site.jwk();
        Authorizer authorizer = new Authorizer(sink -> sink.update(Map.of(jwk.getKid(), jwk)));
        Relay.registerMethodAuth(authorizer);
        RemoteSites sites = new RemoteSites(site.name, remote, fetch);
        registries.add(sites);
        sites.refreshAll();
        authorizer.setRemoteSites(sites);
        Relay wrapper = new Relay(new Echo(), authorizer);
        NettyServerBuilder builder = NettyServerBuilder.forAddress(new InetSocketAddress("127.0.0.1", 0))
                .sslContext(GrpcSslContexts.configure(SslContextBuilder.forServer(serving.key(), serving.chain()),
                        SslProvider.JDK).build())
                .intercept(Authorizer.headerCaptureInterceptor());
        wrapper.registerServices(builder);
        Server server = builder.build().start();
        servers.add(server);
        return "127.0.0.1:" + server.getPort();
    }

    /**
     * Site A's remote clients, reaching {@code server} as site "b", each call
     * carrying the token {@code mint} makes for (site, target).
     */
    RemoteGrpcClients clientsAtA(RemoteSites.SiteConfig server, BiFunction<String, String, String> mint) {
        RemoteSites sites = new RemoteSites("a", List.of(server), fetchFrom());
        registries.add(sites);
        return new RemoteGrpcClients(sites, (site, target) -> {
            String tok = mint.apply(site, target);
            return () -> tok;
        });
    }

    static Note note() {
        return Note.newBuilder().setM("hello").build();
    }

    static void refused(ProtoException e, String what) {
        assertTrue(e.getCode() == ProtoException.UNAUTHENTICATED || e.getCode() == ProtoException.PERMISSION_DENIED,
                what + ": want UNAUTHENTICATED or PERMISSION_DENIED, got " + e.getCode() + ": " + e.getMessage());
    }

    void runCases(String bTd) throws Exception {
        Site a = new Site("a", "a.example");
        Site b = new Site("b", bTd);
        String addr = serve(b, List.of(a.asRemote(Map.of())), fetchFrom(a), b.serving("relay"));
        RemoteSites.SiteConfig bCfg = b.asRemote(Map.of("relay", addr));

        // The declared peer: site A's relay, its own token for remote:b:relay.
        RemoteGrpcClients clients = clientsAtA(bCfg,
                (site, target) -> a.external(a.spiffe("relay"), RemoteSites.remoteAudience(site, target), t -> { }));
        assertEquals(List.of("b"), clients.relay().sites());
        Note resp = clients.relay().relayClient("b").get(note());
        assertEquals("hello|" + a.spiffe("relay"), resp.getM(), "the handler sees site A's relay");

        // An rpc that narrows its auth_services to local callers refuses it.
        refused(assertThrows(ProtoException.class, () -> clients.relay().relayClient("b").ping(note())),
                "Ping, narrowed to stratum");

        // A site that is not configured fails before anything is sent.
        ProtoException unknown = assertThrows(ProtoException.class, () -> clients.relay().relayClient("c"));
        assertEquals(ProtoException.NOT_FOUND, unknown.getCode());

        // Wrong identity and wrong peer: each token below is refused by site B.
        String remoteB = RemoteSites.remoteAudience("b", "relay");
        Map<String, String> cases = new LinkedHashMap<>();
        cases.put("another service of site A", a.external(a.spiffe("stratum"), remoteB, t -> { }));
        cases.put("a workload of relay", a.external(a.spiffe("relay/workloads/pigeon-01"), remoteB, t -> { }));
        cases.put("a user", a.external(a.spiffe("relay"), remoteB, t -> t.setSubType("user")));
        cases.put("a token for another site", a.external(a.spiffe("relay"), RemoteSites.remoteAudience("c", "relay"), t -> { }));
        cases.put("a token for another service", a.external(a.spiffe("relay"), RemoteSites.remoteAudience("b", "other"), t -> { }));
        cases.put("an unknown site's key", new Site("c", "c.example").external(a.spiffe("relay"), remoteB, t -> { }));
        cases.put("a local token of site A", a.local("relay", "relay"));
        if (!b.td.equals(a.td)) {
            // In one trust domain both sites' relay is the same identity; across
            // two, site A's kernel cannot assert site B's.
            cases.put("site A's key asserting site B's relay", a.external(b.spiffe("relay"), remoteB, t -> { }));
        }
        for (Map.Entry<String, String> c : cases.entrySet()) {
            RemoteGrpcClients cl = clientsAtA(bCfg, (site, target) -> c.getValue());
            refused(assertThrows(ProtoException.class, () -> cl.relay().relayClient("b").get(note()), c.getKey()),
                    c.getKey());
        }

        // Site B's own kernel's local stratum is still admitted locally: the
        // remote path takes nothing from the local one.
        String local = b.local("stratum", "relay");
        RemoteGrpcClients localClients = clientsAtA(bCfg, (site, target) -> local);
        assertEquals("hello", localClients.relay().relayClient("b").ping(note()).getM(),
                "a local caller is admitted as before");
    }

    @Test
    void remoteS2SAnotherTrustDomain() throws Exception {
        runCases("b.example");
    }

    @Test
    void remoteS2SSameTrustDomainOtherKeys() throws Exception {
        runCases("a.example");
    }

    @Test
    void remoteS2SClientRefusesAWrongServerCertificate() throws Exception {
        Site a = new Site("a", "a.example");
        Site b = new Site("b", "b.example");
        BiFunction<String, String, String> mint =
                (site, target) -> a.external(a.spiffe("relay"), RemoteSites.remoteAudience(site, target), t -> { });

        // A server certificate for another service of site B.
        String addr = serve(b, List.of(a.asRemote(Map.of())), fetchFrom(a), b.serving("other"));
        RemoteGrpcClients clients = clientsAtA(b.asRemote(Map.of("relay", addr)), mint);
        ProtoException e = assertThrows(ProtoException.class,
                () -> clients.relay().relayClient("b").get(note()), "wrong service certificate");
        handshakeFailed(e);

        // A server certificate from another site's CA and trust domain.
        Site c = new Site("c", "c.example");
        String addrC = serve(b, List.of(a.asRemote(Map.of())), fetchFrom(a), c.serving("relay"));
        RemoteGrpcClients clientsC = clientsAtA(b.asRemote(Map.of("relay", addrC)), mint);
        ProtoException e2 = assertThrows(ProtoException.class,
                () -> clientsC.relay().relayClient("b").get(note()), "wrong trust domain certificate");
        handshakeFailed(e2);
    }

    /** The TLS handshake failed: the call never reached the server's authorizer. */
    static void handshakeFailed(ProtoException e) {
        assertNotEquals(ProtoException.PERMISSION_DENIED, e.getCode(), "the TLS handshake must fail: " + e.getMessage());
        assertNotEquals(ProtoException.UNAUTHENTICATED, e.getCode(), "the TLS handshake must fail: " + e.getMessage());
    }

    @Test
    void remoteS2SConfigReadsSites() throws Exception {
        Site b = new Site("b", "b.example");
        Config cfg = Config.newBuilder()
                .setSiteName("a")
                .addRemoteSites(RemoteSite.newBuilder()
                        .setName("b")
                        .setTrustDomain("b.example")
                        .setIssuer(b.issuer)
                        .setJwksUri(b.jwksUri())
                        .addTrustedCas(X509.X509Cert.newBuilder().setBase64(
                                Base64.getUrlEncoder().withoutPadding().encodeToString(b.caPem.getBytes(StandardCharsets.UTF_8))))
                        .addEndpoints(RemoteEndpoint.newBuilder()
                                .setService("relay")
                                .setAddress(Host.newBuilder().setHost("relay.b.example").setPort(443))))
                .build();
        List<RemoteSites.SiteConfig> sites = ServiceManager.remoteSiteConfigs(cfg);
        assertEquals(1, sites.size());
        assertEquals("relay.b.example:443", sites.get(0).endpoints.get("relay"));
        assertTrue(sites.get(0).trustedCasPem.contains("BEGIN CERTIFICATE"));
        RemoteSites registry = new RemoteSites(cfg.getSiteName(), sites, fetchFrom(b));
        registries.add(registry);
        assertEquals(List.of("b"), registry.sitesServing("relay"));
    }
}
