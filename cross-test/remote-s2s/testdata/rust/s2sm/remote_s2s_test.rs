// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// Remote S2S (tacplus#204), Rust leg: two sites in process, each with its own
// fake kernel (signing key, issuer, JWKS) and CA, over real TLS sockets.
// Site A's relay reaches site B's relay through the generated remote client
// (sm.s2s_remote()'s RemoteGrpcClients); site B serves the generated Relay
// wrapper behind the generated authorizer, as its ServiceManager wires them.
// The declared peer is admitted; a wrong identity, a wrong peer and a wrong
// server certificate are refused. run.sh appends it to s2sm/mod.rs as a test
// module, so it reaches the ServiceManager's own private TLS and auth seams.
use super::*;

use std::collections::HashMap as Map;

use base64::Engine as _;
use key::keys;
use rustls::pki_types::pem::PemObject;
use rustls::pki_types::PrivateKeyDer;
use servicemanager::remote_site::{remote_audience, JwksFetch, RemoteSites, SiteConfig};

use crate::s2sm::internal::grpc::clients::remote_grpc_clients::{RemoteGrpcClients, RemoteTokenProviderFor};
use crate::s2sm::internal::grpc::servers::svc::relay::relay as relay_server;
use crate::types::svc::relay::relay::Note;

fn now_secs() -> i64 {
    std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_secs() as i64
}

fn pem_text(label: &str, der: &[u8]) -> String {
    let b64 = base64::engine::general_purpose::STANDARD.encode(der);
    let mut out = format!("-----BEGIN {}-----\n", label);
    for line in b64.as_bytes().chunks(64) {
        out.push_str(std::str::from_utf8(line).unwrap());
        out.push('\n');
    }
    out.push_str(&format!("-----END {}-----\n", label));
    out
}

fn public_of(key: &keys::ImmutableKey) -> keys::ImmutablePublicKey {
    let spki = match key.public_key() {
        keys::PublicKey::Ed25519(k) => {
            let mut der = vec![0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00];
            der.extend_from_slice(k.as_bytes());
            der
        }
        keys::PublicKey::EcP256(k) => k.to_spki_der().expect("SPKI"),
        _ => unreachable!("Ed25519 or P-256"),
    };
    keys::ImmutablePublicKey::from_pem(
        key.id().to_string(),
        &base64::engine::general_purpose::STANDARD.encode(pem_text("PUBLIC KEY", &spki)),
    )
    .expect("public key")
}

/// One site: its own kernel (signing key and issuer), trust domain and CA.
struct Site {
    name: &'static str,
    td: &'static str,
    issuer: String,
    kernel: keys::ImmutableKey,
    ca: x509::ImmutableCertChain,
    ca_pem: String,
}

impl Site {
    fn new(name: &'static str, td: &'static str) -> Self {
        let _ = rustls::crypto::ring::default_provider().install_default();
        let kernel = keys::generate_ed25519_key().expect("kernel key");
        let ca_key = keys::generate_ec_p256_key().expect("CA key");
        let bootstrap = x509::ImmutableCertChain::for_self_signing(ca_key.clone())
            .self_sign(&format!("{}-ca", name), now_secs() + 86_400, x509::x509::X509KeyUsage::CertSign, &[])
            .expect("self-sign");
        let ca_cert = x509::ImmutableCertChain::new(vec![bootstrap], Some(ca_key.clone()))
            .expect("bootstrap chain")
            .sign(&x509::x509::X509CertRequest {
                public_key: Some(public_of(&ca_key)),
                exp: now_secs() + 86_400,
                key_usage: x509::x509::X509KeyUsage::CertSign,
                issuer: format!("{}-ca", name),
                is_ca: true,
                path_len_constraint: 0,
                ..Default::default()
            })
            .expect("sign the CA");
        let ca_pem = ca_cert.to_pem().expect("CA PEM");
        let ca = x509::ImmutableCertChain::new(vec![ca_cert], Some(ca_key)).expect("CA chain");
        Site { name, td, issuer: format!("https://kernel.{}", td), kernel, ca, ca_pem }
    }

    fn spiffe(&self, path: &str) -> String {
        format!("spiffe://{}/system/services/{}", self.td, path)
    }

    /// A serving certificate naming `service` in this site's trust domain.
    fn serving(&self, service: &str) -> Arc<rustls::sign::CertifiedKey> {
        let key = keys::generate_ec_p256_key().expect("leaf key");
        let cert = self
            .ca
            .sign(&x509::x509::X509CertRequest {
                public_key: Some(public_of(&key)),
                exp: now_secs() + 86_400,
                key_usage: x509::x509::X509KeyUsage::DigitalSignature,
                ext_key_usage: vec![x509::x509::X509ExtKeyUsage::ServerAuth],
                issuer: service.to_string(),
                uri_sans: vec![self.spiffe(service)],
                ..Default::default()
            })
            .expect("sign the leaf");
        let chain_pem = format!("{}{}", cert.to_pem().expect("leaf PEM"), self.ca_pem);
        let key_pem = String::from_utf8(key.pem_bytes().to_vec()).expect("key PEM");
        let _ = PrivateKeyDer::from_pem_slice(key_pem.as_bytes()).expect("a private key");
        certified_key_from_pem(&chain_pem, &key_pem).expect("certified key")
    }

    fn jwk(&self) -> jwk::ImmutableJwk {
        let x = match self.kernel.public_key() {
            keys::PublicKey::Ed25519(ed) => base64::engine::general_purpose::URL_SAFE_NO_PAD.encode(ed.as_bytes()),
            _ => unreachable!(),
        };
        jwk::ImmutableJwk::new(jwk::jwk::Jwk {
            kty: "OKP".into(),
            alg: Some("EdDSA".into()),
            kid: self.kernel.id().to_string(),
            key_use: Some("sig".into()),
            n: None,
            e: None,
            crv: Some("Ed25519".into()),
            x: Some(x),
            y: None,
            exp: None,
            created: None,
        })
        .expect("jwk")
    }

    fn jwks_uri(&self) -> String {
        format!("https://{}/.well-known/jwks.json", self.td)
    }

    fn jwks_json(&self) -> String {
        serde_json::json!({ "keys": [serde_json::to_value(self.jwk().jwk()).unwrap()] }).to_string()
    }

    /// This site as another site configures it.
    fn as_remote(&self, endpoints: &[(&str, std::net::SocketAddr)]) -> SiteConfig {
        SiteConfig {
            name: self.name.into(),
            trust_domain: self.td.into(),
            issuer: self.issuer.clone(),
            jwks_uri: self.jwks_uri(),
            trusted_cas_pem: self.ca_pem.clone(),
            endpoints: endpoints.iter().map(|(s, a)| (s.to_string(), a.to_string())).collect(),
        }
    }

    /// An external token this site's kernel mints for `sub` and `aud`.
    fn external(&self, sub: &str, aud: &str, customize: impl FnOnce(&mut token::Token)) -> String {
        let mut tok = token::Token::new();
        tok.set_issuer(self.issuer.as_str()).unwrap();
        tok.set_audience(aud).unwrap();
        tok.set_subject(sub).unwrap();
        tok.set_namespace("/system").unwrap();
        tok.set_token_use("external").unwrap();
        tok.set_issued_at(now_secs()).unwrap();
        tok.set_expiration(now_secs() + 600).unwrap();
        customize(&mut tok);
        tok.sign(&self.kernel).unwrap();
        tok.base64().unwrap().to_string()
    }
}

fn fetch_from(sites: &[&Site]) -> JwksFetch {
    let docs: Map<String, String> = sites.iter().map(|s| (s.jwks_uri(), s.jwks_json())).collect();
    Arc::new(move |uri, _roots| {
        let doc = docs.get(&uri).cloned();
        Box::pin(async move { doc.ok_or_else(|| format!("no JWKS at {}", uri)) })
    })
}

/// Echoes the verified caller's subject.
struct Echo;

#[tonic::async_trait]
impl relay_server::RelayHandler for Echo {
    async fn get(&self, caller: Option<&servicemanager::auth::Caller>, req: Note) -> Result<Note, tonic::Status> {
        let sub = caller.and_then(|c| c.token().subject().map(str::to_string)).unwrap_or_default();
        Ok(Note { m: format!("{}|{}", req.m, sub), ..Default::default() })
    }
    async fn ping(&self, _caller: Option<&servicemanager::auth::Caller>, req: Note) -> Result<Note, tonic::Status> {
        Ok(req)
    }
}

fn free_addr() -> std::net::SocketAddr {
    std::net::TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap()
}

/// Serves relay at `site` as its ServiceManager does: the generated wrapper
/// behind the generated authorizer (its own kernel's keys, the remote sites it
/// admits from) and the auth enforcing layer, over TLS with `serving`.
async fn serve(site: &Site, remote: Vec<SiteConfig>, fetch: JwksFetch, serving: Arc<rustls::sign::CertifiedKey>) -> std::net::SocketAddr {
    let authorizer = Arc::new(GrpcAuthorizer::with_seeded_jwks(vec![site.jwk()]));
    relay_server::register_method_auth(&authorizer);
    let sites = Arc::new(RemoteSites::new(site.name, remote, fetch).expect("remote sites"));
    sites.refresh_all().await;
    authorizer.set_remote_sites(sites);
    let wrapper = relay_server::ValidationWrapper::new(Arc::new(Echo));
    wrapper
        .set_authorize_func(Some(Arc::new(AuthorizerAdapter { authorizer: authorizer.clone() })))
        .await;
    let addr = free_addr();
    let store = Arc::new(std::sync::RwLock::new(Some(serving)));
    let incoming = reloading_tls_incoming(addr, store).await.expect("listen");
    tokio::spawn(async move {
        let _ = tonic::transport::Server::builder()
            .layer(grpcserver::authorizer::AuthEnforcingLayer::new(authorizer))
            .add_service(crate::types::svc::relay::relay_server::RelayServer::new(wrapper))
            .serve_with_incoming(incoming)
            .await;
    });
    addr
}

/// Site A's remote clients, reaching `server` as site "b", each call
/// carrying the token `mint` makes for (site, target).
fn clients_at_a(server: SiteConfig, mint: impl Fn(&str, &str) -> String + Send + Sync + 'static) -> RemoteGrpcClients {
    let sites = Arc::new(RemoteSites::new("a", vec![server], fetch_from(&[])).expect("site a's view"));
    let mint = Arc::new(mint);
    let tp_for: RemoteTokenProviderFor = Arc::new(move |site: &str, target: &str| {
        let tok = mint(site, target);
        Some(Arc::new(move || {
            let tok = tok.clone();
            Box::pin(async move { Ok(tok) })
                as Pin<Box<dyn Future<Output = Result<String, Box<dyn std::error::Error + Send + Sync>>> + Send>>
        }) as TokenProvider)
    });
    RemoteGrpcClients::new(sites, tp_for)
}

fn note() -> Note {
    Note { m: "hello".into(), ..Default::default() }
}

/// Site B serving relay, admitting site A's relay; returns B and its address.
async fn site_b_admitting(a: &Site, b_td: &'static str) -> (Site, std::net::SocketAddr) {
    let b = Site::new("b", b_td);
    let addr = serve(&b, vec![a.as_remote(&[])], fetch_from(&[a]), b.serving("relay")).await;
    (b, addr)
}

fn refused(status: &tonic::Status, what: &str) {
    assert!(
        matches!(status.code(), tonic::Code::Unauthenticated | tonic::Code::PermissionDenied),
        "{what}: want UNAUTHENTICATED or PERMISSION_DENIED, got {:?}: {}",
        status.code(),
        status.message()
    );
}

async fn run_cases(b_td: &'static str) {
    let a = Arc::new(Site::new("a", "a.example"));
    let (b, addr) = site_b_admitting(&a, b_td).await;
    let b_cfg = b.as_remote(&[("relay", addr)]);

    // The declared peer: site A's relay, its own token for remote:b:relay.
    let mint_a = a.clone();
    let clients = clients_at_a(b_cfg.clone(), move |site, target| {
        mint_a.external(&mint_a.spiffe("relay"), &remote_audience(site, target), |_| {})
    });
    assert_eq!(clients.relay().sites(), vec!["b".to_string()]);
    let resp = clients.relay().relay_client("b").expect("client").get(note()).await.expect("the declared peer is admitted");
    assert_eq!(resp.into_inner().m, format!("hello|{}", a.spiffe("relay")), "the handler sees site A's relay");

    // An rpc that narrows its auth_services to local callers refuses it.
    let st = clients.relay().relay_client("b").unwrap().ping(note()).await.expect_err("Ping admits no remote caller");
    refused(&st, "Ping, narrowed to stratum");

    // A site that is not configured fails before anything is sent.
    let st = clients.relay().relay_client("c").err().expect("unknown site");
    assert_eq!(st.code(), tonic::Code::NotFound);

    // Wrong identity and wrong peer: each token below is refused by site B.
    let mut cases: Vec<(&str, String)> = vec![
        ("another service of site A", a.external(&a.spiffe("stratum"), &remote_audience("b", "relay"), |_| {})),
        ("a workload of relay", a.external(&a.spiffe("relay/workloads/pigeon-01"), &remote_audience("b", "relay"), |_| {})),
        ("a user", a.external(&a.spiffe("relay"), &remote_audience("b", "relay"), |t| { t.set_sub_type("user").unwrap(); })),
        ("a token for another site", a.external(&a.spiffe("relay"), &remote_audience("c", "relay"), |_| {})),
        ("a token for another service", a.external(&a.spiffe("relay"), &remote_audience("b", "other"), |_| {})),
        ("an unknown site's key", Site::new("c", "c.example").external(&a.spiffe("relay"), &remote_audience("b", "relay"), |_| {})),
        ("a local token of site A", {
            let mut t = token::Token::new();
            t.set_issuer(a.issuer.as_str()).unwrap();
            t.set_audience("relay").unwrap();
            t.set_subject("relay").unwrap();
            t.set_sub_type("service").unwrap();
            t.set_namespace("/system").unwrap();
            t.set_expiration(now_secs() + 600).unwrap();
            t.sign(&a.kernel).unwrap();
            t.base64().unwrap().to_string()
        }),
    ];
    if b.td != a.td {
        // In one trust domain both sites' relay is the same identity; across
        // two, site A's kernel cannot assert site B's.
        cases.push(("site A's key asserting site B's relay", a.external(&b.spiffe("relay"), &remote_audience("b", "relay"), |_| {})));
    }
    for (what, tok) in cases {
        let clients = clients_at_a(b_cfg.clone(), move |_, _| tok.clone());
        let st = clients.relay().relay_client("b").unwrap().get(note()).await.expect_err(what);
        refused(&st, what);
    }

    // Site B's own kernel's local stratum is still admitted locally: the
    // remote path takes nothing from the local one.
    let local = {
        let mut t = token::Token::new();
        t.set_issuer(b.issuer.as_str()).unwrap();
        t.set_audience("relay").unwrap();
        t.set_subject("stratum").unwrap();
        t.set_sub_type("service").unwrap();
        t.set_namespace("/system").unwrap();
        t.set_expiration(now_secs() + 600).unwrap();
        t.sign(&b.kernel).unwrap();
        t.base64().unwrap().to_string()
    };
    let clients = clients_at_a(b_cfg.clone(), move |_, _| local.clone());
    clients.relay().relay_client("b").unwrap().ping(note()).await.expect("a local caller is admitted as before");
}

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn remote_s2s_another_trust_domain() {
    run_cases("b.example").await;
}

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn remote_s2s_same_trust_domain_other_keys() {
    run_cases("a.example").await;
}

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn remote_s2s_client_refuses_a_wrong_server_certificate() {
    let a = Arc::new(Site::new("a", "a.example"));
    let b = Site::new("b", "b.example");
    let mint = |a: Arc<Site>| move |site: &str, target: &str| a.external(&a.spiffe("relay"), &remote_audience(site, target), |_| {});

    // A server certificate for another service of site B.
    let addr = serve(&b, vec![a.as_remote(&[])], fetch_from(&[&a]), b.serving("other")).await;
    let clients = clients_at_a(b.as_remote(&[("relay", addr)]), mint(a.clone()));
    let st = clients.relay().relay_client("b").unwrap().get(note()).await.expect_err("wrong service certificate");
    assert!(!matches!(st.code(), tonic::Code::Ok | tonic::Code::PermissionDenied | tonic::Code::Unauthenticated),
        "the TLS handshake must fail, not reach the server: {:?}", st);

    // A server certificate from another site's CA and trust domain.
    let c = Site::new("c", "c.example");
    let addr = serve(&b, vec![a.as_remote(&[])], fetch_from(&[&a]), c.serving("relay")).await;
    let clients = clients_at_a(b.as_remote(&[("relay", addr)]), mint(a.clone()));
    let st = clients.relay().relay_client("b").unwrap().get(note()).await.expect_err("wrong trust domain certificate");
    assert!(!matches!(st.code(), tonic::Code::Ok | tonic::Code::PermissionDenied | tonic::Code::Unauthenticated),
        "the TLS handshake must fail, not reach the server: {:?}", st);
}

#[test]
fn remote_s2s_config_reads_sites() {
    use crate::types::sys::grpcconfig::grpcconfig::{RemoteEndpoint, RemoteSite};
    use crate::types::sys::host::host::Host;
    use crate::types::sys::x509::x509::X509Cert;
    let b = Site::new("b", "b.example");
    let cfg = Config {
        site_name: "a".into(),
        remote_sites: vec![RemoteSite {
            name: "b".into(),
            trust_domain: "b.example".into(),
            issuer: b.issuer.clone(),
            jwks_uri: b.jwks_uri(),
            trusted_cas: vec![X509Cert {
                base64: base64::engine::general_purpose::URL_SAFE_NO_PAD.encode(b.ca_pem.as_bytes()),
                ..Default::default()
            }],
            endpoints: vec![RemoteEndpoint {
                service: "relay".into(),
                address: Some(Host { host: "relay.b.example".into(), port: 443, ..Default::default() }),
                ..Default::default()
            }],
            ..Default::default()
        }],
        ..Default::default()
    };
    let sites = remote_site_configs(&cfg);
    assert_eq!(sites.len(), 1);
    assert_eq!(sites[0].endpoints.get("relay").map(String::as_str), Some("relay.b.example:443"));
    assert!(sites[0].trusted_cas_pem.contains("BEGIN CERTIFICATE"));
    let registry = RemoteSites::new(&cfg.site_name, sites, fetch_from(&[&b])).expect("a valid site");
    assert_eq!(registry.sites_serving("relay"), vec!["b".to_string()]);
}
