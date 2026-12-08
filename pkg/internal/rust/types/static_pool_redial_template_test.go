// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/templates"
)

// tacplus#1249: new_static stopped dialing once one bootstrap endpoint
// connected, so an endpoint whose first dial failed never got a channel: the
// ping loop skipped it and do_select_active could not pick it, and it could
// not take over when the connected one failed. new_static now starts a redial
// loop that dials every channel-less endpoint on the connect backoff until it
// has one, then reselects the active endpoint. The behaviour is proven by the
// generated servicemanager crate's own tests (cargo test -p servicemanager in
// the current-generation gate); this pins the wiring in the template.
func TestRustStaticPoolRedialsEndpointsDownAtStartup(t *testing.T) {
	src, err := templates.FS.ReadFile("rust/chassis/servicemanager/src/connection.rs.tmpl")
	if err != nil {
		t.Fatalf("read rust service connection template: %v", err)
	}
	connection := string(src)

	start := strings.Index(connection, "pub async fn new_static(")
	end := strings.Index(connection, "pub fn new_dynamic(")
	if start < 0 || end < start {
		t.Fatalf("missing new_static")
	}
	static := connection[start:end]
	background := strings.Index(static, "// Start background tasks:")
	if background < 0 {
		t.Fatalf("new_static: missing its background tasks")
	}
	for _, want := range []string{
		"tasks.push(tokio::spawn(Self::redial_static(",
		"Duration::from_secs(CONNECT_INITIAL_BACKOFF_SECS),",
		"connect_max_backoff,",
		"ec.dial(v).await?;",
		"let _ = ec.ping().await;",
	} {
		if i := strings.Index(static, want); i < background {
			t.Fatalf("new_static's background tasks must redial the endpoints down at startup; missing %q", want)
		}
	}

	redialStart := strings.Index(connection, "async fn redial_static<")
	if redialStart < 0 {
		t.Fatalf("missing redial_static")
	}
	redial := connection[redialStart:]
	redial = redial[:strings.Index(redial, "\n    }\n")]
	for _, want := range []string{
		"if ec.read().await.channel.is_none() {",
		"if pending.is_empty() {\n                return;",
		"crate::backoff::jitter_reconnect_backoff(backoff)",
		"match dial(target.clone()).await {",
		"*ec.write().await = dialed;",
		"Self::do_select_active(&eps, &active_idx).await;",
		"backoff = std::cmp::min(backoff.saturating_mul(2), max);",
	} {
		if !strings.Contains(redial, want) {
			t.Fatalf("redial_static missing %q:\n%s", want, redial)
		}
	}

	for _, want := range []string{
		"async fn static_endpoint_down_at_startup_joins_and_takes_over() {",
		"async fn static_pool_fully_connected_redials_nothing() {",
	} {
		if !strings.Contains(connection, want) {
			t.Fatalf("servicemanager chassis tests missing %q", want)
		}
	}
}
