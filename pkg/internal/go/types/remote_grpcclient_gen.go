// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/strutil"
	"github.com/tacplus-dev/tacplus/pkg/internal/consts"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// remoteTargetLabel is the label a remote client reaches its target by: the
// site's endpoint key and the <label> of its token's audience
// "remote:<site>:<label>". A trait's or vservice's surface is reached at its
// host.
func remoteTargetLabel(svc ServiceInfo) string {
	if svc.HostLabel != "" {
		return svc.HostLabel
	}
	return svc.PackageName
}

// generateRemoteGrpcClients generates the remote client group (tacplus#204),
// <sm>/grpc/clients/remote/remote.go:
//
//	sm.Remote().{Target}().{Service}Client(site)
//
// Each client is the target's ordinary typed client over a connection to the
// site's configured endpoint (TLS verified against that site's CAs and trust
// domain) and a token provider minting the caller's own external token for
// "remote:<site>:<target>". It never shares a connection or a token with the
// local group. The typed client of a remote target the local group does not
// already generate is generated here.
func generateRemoteGrpcClients(config *tactype.Config, remote, local []ServiceInfo, inputDir string) error {
	if len(remote) == 0 {
		return nil
	}
	descriptorParser, err := parser.NewDescriptorParser(inputDir)
	if err != nil {
		return fmt.Errorf("failed to create descriptor parser: %w", err)
	}
	for _, svc := range remote {
		generated := false
		for _, l := range local {
			if l.ProtoFile == svc.ProtoFile && l.ServiceName == svc.ServiceName {
				generated = true
				break
			}
		}
		if generated {
			continue
		}
		protoInfo, err := descriptorParser.ConvertToProtoInfo(svc.ProtoFile)
		if err != nil {
			return fmt.Errorf("failed to parse %s: %w", svc.ProtoFile, err)
		}
		targetLayer := parser.ClientTargetLayer(descriptorParser, protoInfo.Package+"."+svc.ServiceName)
		if err := generateGrpcClient(svc, protoInfo, targetLayer); err != nil {
			return fmt.Errorf("failed to generate remote gRPC client for %s: %w", svc.ServiceName, err)
		}
	}

	type target struct {
		label string
		svcs  []ServiceInfo
	}
	var targets []*target
	byLabel := map[string]*target{}
	for _, svc := range remote {
		label := remoteTargetLabel(svc)
		t, ok := byLabel[label]
		if !ok {
			t = &target{label: label}
			byLabel[label] = t
			targets = append(targets, t)
		}
		t.svcs = append(t.svcs, svc)
	}

	var b strings.Builder
	b.WriteString(header.GeneratedHeader(consts.LangGo, "remote"))
	b.WriteString(`
// Package remote is the remote S2S client group (tacplus#204):
// sm.Remote().{Target}().{Service}Client(site).
package remote

import (
	"sync/atomic"

	"` + config.ModuleBasePath + `/chassis/remotesite"
	protoerrors "` + config.ModuleBasePath + `/types/sys/errors"
`)
	seen := map[string]bool{}
	for _, svc := range remote {
		alias := svc.PackageName + "_gc"
		if seen[alias] {
			continue
		}
		seen[alias] = true
		fmt.Fprintf(&b, "\t%s %q\n", alias, config.ModuleBasePath+"/"+config.GetSmPrefix()+"/grpc/clients/"+svc.ParentDir+"/"+svc.ImportDirName())
	}
	b.WriteString(`)

// TokenProviderFor returns the token provider for (site, target service): the
// caller's own external token for the audience "remote:<site>:<target>".
type TokenProviderFor func(site, target string) func() (string, error)

// Clients is the remote client group: one accessor per remote target.
type Clients struct {
	sites    atomic.Pointer[remotesite.Sites]
	tokenFor TokenProviderFor
}

// New returns the group. Its sites are set once the ServiceManager has read
// remote_sites (SetSites); until then every client fails, UNAVAILABLE.
func New(tokenFor TokenProviderFor) *Clients {
	return &Clients{tokenFor: tokenFor}
}

// SetSites installs the configured remote sites.
func (c *Clients) SetSites(sites *remotesite.Sites) {
	c.sites.Store(sites)
}

// Sites returns the configured remote sites, nil before they are read.
func (c *Clients) Sites() *remotesite.Sites {
	return c.sites.Load()
}

func (c *Clients) loaded() (*remotesite.Sites, error) {
	sites := c.sites.Load()
	if sites == nil {
		return nil, protoerrors.NewErrUnavailable(nil, "remote sites are not read yet")
	}
	return sites, nil
}
`)
	for _, t := range targets {
		typeName := strutil.ToPascalCase(strings.ReplaceAll(t.label, "-", "_")) + "Clients"
		fmt.Fprintf(&b, `
// %s returns the clients of %q at another site.
func (c *Clients) %s() *%s {
	return &%s{c: c}
}

// %s holds the clients of %q at another site.
type %s struct {
	c *Clients
}

// Sites lists the configured sites with an endpoint for %q.
func (t *%s) Sites() []string {
	sites := t.c.sites.Load()
	if sites == nil {
		return nil
	}
	return sites.SitesServing(%q)
}
`, strutil.ToPascalCase(strings.ReplaceAll(t.label, "-", "_")), t.label, strutil.ToPascalCase(strings.ReplaceAll(t.label, "-", "_")), typeName, typeName,
			typeName, t.label, typeName, t.label, typeName, t.label)
		for _, svc := range t.svcs {
			alias := svc.PackageName + "_gc"
			client := svc.ServiceName + "Client"
			fmt.Fprintf(&b, `
// %s returns the %s client of %q at site, a configured site name. NotFound,
// before anything is sent, for a site that is not configured or has no
// endpoint for it.
func (t *%s) %s(site string) (*%s.%s, error) {
	sites, err := t.c.loaded()
	if err != nil {
		return nil, err
	}
	cc, err := sites.Conn(site, %q)
	if err != nil {
		return nil, err
	}
	return %s.New%s(cc, t.c.tokenFor(site, %q)), nil
}
`, client, svc.ServiceName, t.label, typeName, client, alias, client, t.label, alias, client, t.label)
		}
	}

	formatted, err := format.Source([]byte(b.String()))
	if err != nil {
		return fmt.Errorf("format remote clients: %w\n%s", err, b.String())
	}
	dir := filepath.Join(config.OutputDir, config.GetSmPrefix(), "grpc", "clients", "remote")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create %s: %w", dir, err)
	}
	path := filepath.Join(dir, "remote.go")
	if err := os.WriteFile(path, formatted, 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}
	zap.L().Info("Generated remote GrpcClients", zap.String("path", path))
	return nil
}
