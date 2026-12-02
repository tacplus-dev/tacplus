// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// Package oci looks up an image tag's digest on a container registry through
// the distribution API: GET /v2/, answer the WWW-Authenticate challenge it
// returns (a Bearer token from the realm it names, as ghcr.io and Artifact
// Registry hand out), then HEAD the tag's manifest.
package oci

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var (
	// ErrNotPublished is returned when the registry has no such tag.
	ErrNotPublished = errors.New("not published")
	// ErrDenied is returned when the registry refuses the pull: a private
	// package asked for without a token that may read it.
	ErrDenied = errors.New("pull access denied")
)

// Digest returns the digest (sha256:...) of repo:tag on the registry at base
// (https://ghcr.io, https://us-central1-docker.pkg.dev), repo being the path
// under the host (tacplus-dev/tacplus/build). With an empty token the pull is
// anonymous, as a public pull is; a token (a GitHub token with read:packages,
// for a private ghcr.io package) is sent as basic auth to the challenge's
// realm, or to the registry itself under a Basic challenge. A missing tag is
// ErrNotPublished; a refused pull, ErrDenied.
func Digest(client *http.Client, base, repo, tag, token string) (string, error) {
	auth, err := authorize(client, base, repo, token)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest(http.MethodHead, base+"/v2/"+repo+"/manifests/"+url.PathEscape(tag), nil)
	if err != nil {
		return "", err
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	req.Header.Set("Accept", strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", "))
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return "", ErrNotPublished
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", ErrDenied
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	digest := resp.Header.Get("Docker-Content-Digest")
	if !strings.HasPrefix(digest, "sha256:") {
		return "", fmt.Errorf("the registry returned no digest")
	}
	return digest, nil
}

// authorize asks the registry at base how to authenticate (GET /v2/) and
// returns the Authorization header a pull of repo carries: none for a registry
// that asks for nothing, a Bearer token from the challenge's realm, or basic
// auth with token.
func authorize(client *http.Client, base, repo, token string) (string, error) {
	resp, err := client.Get(base + "/v2/")
	if err != nil {
		return "", err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return "", nil
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return "", fmt.Errorf("registry API check: HTTP %d", resp.StatusCode)
	}
	challenge := resp.Header.Get("WWW-Authenticate")
	scheme, params := parseChallenge(challenge)
	switch scheme {
	case "bearer":
		return bearer(client, params, repo, token)
	case "basic":
		if token == "" {
			return "", ErrDenied
		}
		req := &http.Request{Header: http.Header{}}
		req.SetBasicAuth("x-access-token", token)
		return req.Header.Get("Authorization"), nil
	}
	return "", fmt.Errorf("the registry's challenge %q is not one this client answers", challenge)
}

// bearer fetches a pull token for repo from the realm a Bearer challenge
// names.
func bearer(client *http.Client, params map[string]string, repo, token string) (string, error) {
	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Scheme == "" || realm.Host == "" {
		return "", fmt.Errorf("the registry's challenge names no usable realm (%q)", params["realm"])
	}
	q := realm.Query()
	q.Set("scope", "repository:"+repo+":pull")
	if s := params["service"]; s != "" {
		q.Set("service", s)
	}
	realm.RawQuery = q.Encode()
	req, err := http.NewRequest(http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", err
	}
	if token != "" {
		req.SetBasicAuth("x-access-token", token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	var tok struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	err = json.NewDecoder(resp.Body).Decode(&tok)
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", ErrDenied
	}
	if tok.Token == "" {
		tok.Token = tok.AccessToken
	}
	if resp.StatusCode != http.StatusOK || err != nil || tok.Token == "" {
		return "", fmt.Errorf("no registry token (HTTP %d)", resp.StatusCode)
	}
	return "Bearer " + tok.Token, nil
}

// parseChallenge splits a WWW-Authenticate header into its scheme (lower
// case) and its auth-params: Bearer realm="…",service="…".
func parseChallenge(h string) (string, map[string]string) {
	scheme, rest, _ := strings.Cut(strings.TrimSpace(h), " ")
	params := map[string]string{}
	for rest = strings.TrimSpace(rest); rest != ""; {
		key, after, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		key = strings.ToLower(strings.TrimSpace(key))
		after = strings.TrimSpace(after)
		var val string
		if strings.HasPrefix(after, `"`) {
			end := strings.Index(after[1:], `"`)
			if end < 0 {
				break
			}
			val, after = after[1:1+end], after[2+end:]
		} else {
			val, after, _ = strings.Cut(after, ",")
			val = strings.TrimSpace(val)
			after = "," + after
		}
		params[key] = val
		rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(after), ","))
	}
	return strings.ToLower(scheme), params
}
