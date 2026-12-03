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
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// resolveRemoteClientServices returns the services a remote S2S client
// (tacplus#204) reaches at another site: their typed client is generated, and
// the remote client group, never the local one, hands it out.
func resolveRemoteClientServices(config *tactype.Config, servicesInfo []ServiceInfo) []ServiceInfo {
	if len(config.RemoteGrpcS2SClients) == 0 {
		return nil
	}
	type key struct{ proto, svc string }
	wanted := make(map[key]bool)
	for _, e := range config.RemoteGrpcS2SClients {
		wanted[key{e.ProtoFile, e.ServiceName}] = true
	}
	var result []ServiceInfo
	for _, svc := range servicesInfo {
		if wanted[key{svc.ProtoFile, svc.ServiceName}] {
			result = append(result, svc)
		}
	}
	return result
}

// javaRemoteTarget is the label a remote client reaches at another site, the
// <label> of its audience "remote:<site>:<label>": the remote entry's target
// service when set, else the service's host label or package.
func javaRemoteTarget(config *tactype.Config, svc ServiceInfo) string {
	target := svc.PackageName
	if svc.HostLabel != "" {
		target = svc.HostLabel
	}
	for _, e := range config.RemoteGrpcS2SClients {
		if javaGrpcEntryMatches(e, svc.ProtoFile, svc.PackageName) && e.TargetService != "" {
			return e.TargetService
		}
	}
	return target
}

// javaRemoteTargetInfo is one remote target of the remote client group.
type javaRemoteTargetInfo struct {
	ServiceID    string // the target's label, e.g. "relay"
	ClassName    string // its nested class, e.g. "RelayRemoteClients"
	FieldName    string // its field in the group, e.g. "relayRemote"
	AccessorName string // its accessor, e.g. "relay"
}

// javaRemoteTargets returns the deduplicated remote targets, in order.
func javaRemoteTargets(config *tactype.Config, remoteServices []ServiceInfo) []javaRemoteTargetInfo {
	seen := make(map[string]bool)
	var targets []javaRemoteTargetInfo
	for _, svc := range remoteServices {
		target := javaRemoteTarget(config, svc)
		if seen[target] {
			continue
		}
		seen[target] = true
		safe := strings.ReplaceAll(target, "-", "_")
		accessor := strutil.ToLowerCamelCase(safe)
		targets = append(targets, javaRemoteTargetInfo{
			ServiceID:    target,
			ClassName:    strutil.ToPascalCase(safe) + "RemoteClients",
			FieldName:    accessor + "Remote",
			AccessorName: accessor,
		})
	}
	return targets
}

// generateJavaRemoteGrpcClients writes RemoteGrpcClients.java, the remote
// client group (tacplus#204):
//
//	sm.remote().{target}().{client}Client(site)
//
// Each client is the target's ordinary typed client over a channel to the
// site's configured endpoint (TLS verified against that site's CAs and trust
// domain) and a token provider minting the caller's own external token for
// "remote:<site>:<target>". It never shares a connection or a token with the
// local group. clients are the generated typed clients of remoteServices, in
// the same order.
func generateJavaRemoteGrpcClients(config *tactype.Config, remoteServices []ServiceInfo, clients []generatedGrpcClientJava) error {
	if len(remoteServices) == 0 {
		return nil
	}
	pkg := config.JavaPackageBase + "." + config.GetSmPrefix() + ".internal.grpc.clients"
	dir := filepath.Join(config.OutputDir, "src", "main", "java", strings.ReplaceAll(pkg, ".", string(filepath.Separator)))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create %s: %w", dir, err)
	}
	typeRef := func(svc ServiceInfo) (string, error) {
		for _, c := range clients {
			if c.ProtoFile == svc.ProtoFile && c.ServiceName == svc.ServiceName {
				return c.FullPackage + "." + c.ClassName, nil
			}
		}
		return "", fmt.Errorf("remote S2S client of %s (%s) was not generated", svc.ServiceName, svc.ProtoFile)
	}

	targets := javaRemoteTargets(config, remoteServices)
	byTarget := make(map[string][]ServiceInfo)
	for _, svc := range remoteServices {
		t := javaRemoteTarget(config, svc)
		byTarget[t] = append(byTarget[t], svc)
	}

	var buf strings.Builder
	buf.WriteString(header.GeneratedHeader(consts.LangJava, "remote_grpc_clients"))
	fmt.Fprintf(&buf, `
package %s;

import %s.chassis.servicemanager.RemoteSites;
import %s.types.sys.errors.ProtoException;

import java.util.List;
import java.util.function.Supplier;

/**
 * Remote S2S clients (tacplus#204): {@code sm.remote().<target>().<client>Client(site)},
 * each client reaching its target at a configured remote site.
 *
 * <p>A client is the target's ordinary typed client over the site's own
 * channel (TLS to its configured endpoint, verified against that site's CAs
 * and trust domain) and a token provider for the caller's own external token
 * for {@code remote:<site>:<target>}. It never shares a connection or a token
 * with the local client group.
 */
public class RemoteGrpcClients {

    /**
     * A factory: (site, target service) -> the token provider for the audience
     * {@code remote:<site>:<target>}.
     */
    @FunctionalInterface
    public interface TokenProviderFor {
        Supplier<String> forSite(String site, String target);
    }

    private final Supplier<RemoteSites> sites;
    private final TokenProviderFor tokenFor;
`, pkg, config.JavaPackageBase, config.JavaPackageBase)
	for _, t := range targets {
		fmt.Fprintf(&buf, "    private final %s %s = new %s();\n", t.ClassName, t.FieldName, t.ClassName)
	}
	buf.WriteString(`
    /**
     * The group over {@code sites}, read at each call: the ServiceManager reads
     * remote_sites when it starts (run), after its runtime config is merged.
     */
    public RemoteGrpcClients(Supplier<RemoteSites> sites, TokenProviderFor tokenFor) {
        this.sites = sites;
        this.tokenFor = tokenFor;
    }

    /** The group over a fixed registry. */
    public RemoteGrpcClients(RemoteSites sites, TokenProviderFor tokenFor) {
        this(() -> sites, tokenFor);
    }

    /**
     * The configured remote sites. UNAVAILABLE before the ServiceManager has
     * read them: nothing is dialled without a site's trust bundle.
     */
    public RemoteSites remoteSites() {
        RemoteSites s = sites.get();
        if (s == null) {
            throw new ProtoException(ProtoException.UNAVAILABLE,
                    "remote sites are not configured yet: the ServiceManager reads them when it starts");
        }
        return s;
    }
`)
	for _, t := range targets {
		fmt.Fprintf(&buf, "\n    /** Clients of %q at another site. */\n", t.ServiceID)
		fmt.Fprintf(&buf, "    public %s %s() {\n        return %s;\n    }\n", t.ClassName, t.AccessorName, t.FieldName)
	}

	for _, t := range targets {
		fmt.Fprintf(&buf, "\n    /** Clients of %q at another site. */\n", t.ServiceID)
		fmt.Fprintf(&buf, "    public final class %s {\n", t.ClassName)
		fmt.Fprintf(&buf, "        private %s() {}\n\n", t.ClassName)
		fmt.Fprintf(&buf, "        /** The configured sites with an endpoint for %q. */\n", t.ServiceID)
		fmt.Fprintf(&buf, "        public List<String> sites() {\n            return remoteSites().sitesServing(%q);\n        }\n", t.ServiceID)
		svcs := byTarget[t.ServiceID]
		nameCount := make(map[string]int)
		for _, svc := range svcs {
			nameCount[javaGrpcClientAccessorName(svc.ServiceName)]++
		}
		for _, svc := range svcs {
			ref, err := typeRef(svc)
			if err != nil {
				return err
			}
			method := javaGrpcClientAccessorName(svc.ServiceName)
			if nameCount[method] > 1 {
				method = svc.PackageName + strings.ToUpper(method[:1]) + method[1:]
			}
			fmt.Fprintf(&buf, `
        /**
         * The %s client of %q at {@code site}, a configured site name.
         * NOT_FOUND, before anything is sent, for a site that is not configured
         * or has no endpoint for it.
         */
        public %s %sClient(String site) {
            return new %s(remoteSites().channel(site, %q), tokenFor.forSite(site, %q));
        }
`, svc.ServiceName, t.ServiceID, ref, method, ref, t.ServiceID, t.ServiceID)
		}
		buf.WriteString("    }\n")
	}
	buf.WriteString("}\n")

	path := filepath.Join(dir, "RemoteGrpcClients.java")
	if err := os.WriteFile(path, []byte(buf.String()), 0644); err != nil {
		return fmt.Errorf("failed to write remote gRPC clients: %w", err)
	}
	return nil
}
