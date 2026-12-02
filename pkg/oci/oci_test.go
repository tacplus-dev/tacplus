// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package oci

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

// fakeRegistry serves repo's tags behind a Bearer challenge naming its token
// endpoint at realmPath and service, as ghcr.io (/token) and Artifact Registry
// (/v2/token) do. The token comes back in tokenField ("token" or
// "access_token"); when wantToken is set, it is handed out only to a request
// carrying wantToken as basic auth.
func fakeRegistry(t *testing.T, repo, realmPath, service, tokenField string, tags map[string]string, wantToken string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="http://%s%s",service="%s"`, r.Host, realmPath, service))
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
	mux.HandleFunc(realmPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("scope") != "repository:"+repo+":pull" || q.Get("service") != service {
			http.Error(w, "bad scope or service", http.StatusBadRequest)
			return
		}
		if wantToken != "" {
			if u, p, ok := r.BasicAuth(); !ok || u != "x-access-token" || p != wantToken {
				http.Error(w, "denied", http.StatusForbidden)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]string{tokenField: "pull"})
	})
	mux.HandleFunc("/v2/"+repo+"/manifests/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.Header.Get("Authorization") != "Bearer pull" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		d, ok := tags[r.URL.Path[len("/v2/"+repo+"/manifests/"):]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Docker-Content-Digest", d)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestDigest(t *testing.T) {
	srv := fakeRegistry(t, "acme/kernel", "/token", "ghcr.io", "token", map[string]string{"0.4.3": digest}, "")
	got, err := Digest(srv.Client(), srv.URL, "acme/kernel", "0.4.3", "")
	if err != nil || got != digest {
		t.Fatalf("Digest = %q, %v; want %q", got, err, digest)
	}
	if _, err := Digest(srv.Client(), srv.URL, "acme/kernel", "0.4.4", ""); !errors.Is(err, ErrNotPublished) {
		t.Fatalf("missing tag err = %v, want ErrNotPublished", err)
	}
}

// Artifact Registry's challenge names another realm and service, and its
// token endpoint answers with access_token: the client follows the challenge
// rather than assuming ghcr.io's.
func TestDigestFollowsTheChallenge(t *testing.T) {
	srv := fakeRegistry(t, "acme-ci/releases/kernel", "/v2/token", "us-central1-docker.pkg.dev", "access_token",
		map[string]string{"0.4.3": digest}, "")
	got, err := Digest(srv.Client(), srv.URL, "acme-ci/releases/kernel", "0.4.3", "")
	if err != nil || got != digest {
		t.Fatalf("Digest = %q, %v; want %q", got, err, digest)
	}
}

// A registry that asks for no token: the manifest is asked for with none.
func TestDigestOpenRegistry(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/{$}", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("/v2/acme/kernel/manifests/0.4.3", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected credentials", http.StatusBadRequest)
			return
		}
		w.Header().Set("Docker-Content-Digest", digest)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	got, err := Digest(srv.Client(), srv.URL, "acme/kernel", "0.4.3", "")
	if err != nil || got != digest {
		t.Fatalf("Digest = %q, %v; want %q", got, err, digest)
	}
}

// A private package: the pull token is granted only for the GitHub token.
func TestDigestPrivatePackageSendsTheToken(t *testing.T) {
	srv := fakeRegistry(t, "acme/kernel", "/token", "ghcr.io", "token", map[string]string{"0.4.3": digest}, "secret")
	if _, err := Digest(srv.Client(), srv.URL, "acme/kernel", "0.4.3", ""); !errors.Is(err, ErrDenied) {
		t.Fatalf("anonymous pull of a private package err = %v, want ErrDenied", err)
	}
	// A token that may not read the package: ghcr.io grants a pull token, then
	// refuses the manifest.
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="http://%s/token",service="ghcr.io"`, r.Host))
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "pull"})
	})
	mux.HandleFunc("/v2/acme/kernel/manifests/0.4.3", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "denied", http.StatusForbidden)
	})
	denied := httptest.NewServer(mux)
	defer denied.Close()
	if _, err := Digest(denied.Client(), denied.URL, "acme/kernel", "0.4.3", "weak"); !errors.Is(err, ErrDenied) {
		t.Fatalf("refused pull err = %v, want ErrDenied", err)
	}
	got, err := Digest(srv.Client(), srv.URL, "acme/kernel", "0.4.3", "secret")
	if err != nil || got != digest {
		t.Fatalf("Digest with token = %q, %v; want %q", got, err, digest)
	}
}

// A challenge the client cannot answer is an error that says what it was.
func TestDigestUnknownChallenge(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Negotiate`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if _, err := Digest(srv.Client(), srv.URL, "acme/kernel", "0.4.3", ""); err == nil {
		t.Fatal("an unknown challenge must fail")
	}
}

func TestParseChallenge(t *testing.T) {
	for _, tc := range []struct {
		in, scheme string
		params     map[string]string
	}{
		{`Bearer realm="https://ghcr.io/token",service="ghcr.io",scope="repository:user/image:pull"`, "bearer",
			map[string]string{"realm": "https://ghcr.io/token", "service": "ghcr.io", "scope": "repository:user/image:pull"}},
		{`Bearer realm="https://us-central1-docker.pkg.dev/v2/token", service="us-central1-docker.pkg.dev"`, "bearer",
			map[string]string{"realm": "https://us-central1-docker.pkg.dev/v2/token", "service": "us-central1-docker.pkg.dev"}},
		{`Basic realm="Registry Realm"`, "basic", map[string]string{"realm": "Registry Realm"}},
	} {
		scheme, params := parseChallenge(tc.in)
		if scheme != tc.scheme || fmt.Sprint(params) != fmt.Sprint(tc.params) {
			t.Errorf("parseChallenge(%s) = %q, %v; want %q, %v", tc.in, scheme, params, tc.scheme, tc.params)
		}
	}
}
