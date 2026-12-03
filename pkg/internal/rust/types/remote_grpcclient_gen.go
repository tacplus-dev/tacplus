// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/strutil"
	"github.com/tacplus-dev/tacplus/pkg/internal/consts"
)

// generateRustRemoteGrpcClients writes remote_grpc_clients.rs, the remote
// client group (tacplus#204):
//
//	sm.s2s_remote().{target}().{client}(site)
//
// Each client is the target's ordinary typed client over a channel to the
// site's configured endpoint (TLS verified against that site's CAs and trust
// domain) and a token provider minting the caller's own external token for
// "remote:<site>:<target>". It never shares a connection or a token with the
// local group.
func generateRustRemoteGrpcClients(remoteServices []ServiceInfo) error {
	if len(remoteServices) == 0 {
		return nil
	}
	config := remoteServices[0].Config
	smDir := filepath.Join(config.OutputDir, config.GetSmPrefix(), "internal", "grpc", "clients")
	if err := os.MkdirAll(smDir, 0755); err != nil {
		return fmt.Errorf("failed to create %s: %w", smDir, err)
	}

	nameCount := make(map[string]int)
	for _, svc := range remoteServices {
		nameCount[svc.ServiceName]++
	}
	targets := RemoteTargetServices(remoteServices)
	byTarget := make(map[string][]ServiceInfo)
	for _, svc := range remoteServices {
		t := resolveMeshTarget(svc)
		byTarget[t] = append(byTarget[t], svc)
	}

	var buf strings.Builder
	buf.WriteString(header.GeneratedHeader(consts.LangRust, "remote_grpc_clients"))
	buf.WriteString(`
//! Remote S2S clients (tacplus#204): sm.s2s_remote().{target}().{client}(site).

use std::sync::Arc;

use servicemanager::remote_site::RemoteSites;

`)
	first := remoteServices[0]
	firstSnake := strutil.StripPackagePrefix(tonicServiceModuleName(first.ServiceName), first.PackageName)
	fmt.Fprintf(&buf, "pub use super::%s::%s::%s::TokenProvider;\n\n", first.ParentDir, first.PackageName, firstSnake)
	buf.WriteString("/// A factory: (site, target service) -> the token provider for the audience\n")
	buf.WriteString("/// \"remote:<site>:<target>\".\n")
	buf.WriteString("pub type RemoteTokenProviderFor = Arc<dyn Fn(&str, &str) -> Option<TokenProvider> + Send + Sync>;\n\n")

	for _, svc := range remoteServices {
		svcSnake := strutil.StripPackagePrefix(tonicServiceModuleName(svc.ServiceName), svc.PackageName)
		_, clientName := grpcClientNames(svc, nameCount)
		orig := svc.ServiceName + "GrpcClient"
		if clientName != orig {
			fmt.Fprintf(&buf, "use super::%s::%s::%s::%s as %s;\n", svc.ParentDir, svc.PackageName, svcSnake, orig, clientName)
		} else {
			fmt.Fprintf(&buf, "use super::%s::%s::%s::%s;\n", svc.ParentDir, svc.PackageName, svcSnake, orig)
		}
	}

	buf.WriteString(`
/// The remote client group: one accessor per remote target.
pub struct RemoteGrpcClients {
    sites: Arc<RemoteSites>,
    token_for: RemoteTokenProviderFor,
}

impl RemoteGrpcClients {
    pub fn new(sites: Arc<RemoteSites>, token_for: RemoteTokenProviderFor) -> Self {
        Self { sites, token_for }
    }

    /// The configured remote sites.
    pub fn remote_sites(&self) -> &Arc<RemoteSites> {
        &self.sites
    }
`)
	for _, t := range targets {
		fmt.Fprintf(&buf, "\n    /// Clients of %q at another site.\n", t.ServiceID)
		fmt.Fprintf(&buf, "    pub fn %s(&self) -> %s<'_> {\n        %s { group: self }\n    }\n", t.AccessorName, t.StructName, t.StructName)
	}
	buf.WriteString("}\n")

	for _, t := range targets {
		fmt.Fprintf(&buf, "\n/// Clients of %q at another site.\n", t.ServiceID)
		fmt.Fprintf(&buf, "pub struct %s<'a> {\n    group: &'a RemoteGrpcClients,\n}\n", t.StructName)
		fmt.Fprintf(&buf, "\nimpl %s<'_> {\n", t.StructName)
		fmt.Fprintf(&buf, "    /// The configured sites with an endpoint for %q.\n", t.ServiceID)
		fmt.Fprintf(&buf, "    pub fn sites(&self) -> Vec<String> {\n        self.group.sites.sites_serving(%q)\n    }\n", t.ServiceID)
		for _, svc := range byTarget[t.ServiceID] {
			fieldName, clientName := grpcClientNames(svc, nameCount)
			fmt.Fprintf(&buf, `
    /// The %s client of %q at site, a configured site name. NOT_FOUND, before
    /// anything is sent, for a site that is not configured or has no endpoint
    /// for it.
    pub fn %s(&self, site: &str) -> Result<%s, tonic::Status> {
        let cp = self.group.sites.channel(site, %q)?;
        Ok(%s::new(cp, (self.group.token_for)(site, %q)))
    }
`, svc.ServiceName, t.ServiceID, fieldName, clientName, t.ServiceID, clientName, t.ServiceID)
		}
		buf.WriteString("}\n")
	}

	path := filepath.Join(smDir, "remote_grpc_clients.rs")
	if err := os.WriteFile(path, []byte(buf.String()), 0644); err != nil {
		return fmt.Errorf("failed to write remote gRPC clients: %w", err)
	}
	return nil
}

// RemoteTargetServices returns the deduplicated remote targets (tacplus#204)
// for the remote client group and the SM template.
func RemoteTargetServices(remoteServices []ServiceInfo) []TargetServiceInfo {
	seen := make(map[string]bool)
	var targets []TargetServiceInfo
	for _, svc := range remoteServices {
		target := resolveMeshTarget(svc)
		if seen[target] {
			continue
		}
		seen[target] = true
		safe := strings.ReplaceAll(target, "-", "_")
		targets = append(targets, TargetServiceInfo{
			ServiceID:    target,
			StructName:   strutil.ToPascalCase(safe) + "RemoteClients",
			FieldName:    strutil.ToSnakeCase(safe) + "_remote_clients",
			AccessorName: strutil.ToSnakeCase(safe),
		})
	}
	return targets
}
