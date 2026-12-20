// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/fsroot"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/spiffe"
)

const configSliceDeliveryPush = "CONFIG_SLICE_DELIVERY_PUSH"

// PushedConfigSlice is one tenant-scope (spec.config_slice) with delivery
// CONFIG_SLICE_DELIVERY_PUSH (tacplus#927): each tenant's record store pushes
// it to Owner over sys/configpush.proto, which carries it as SliceField.
type PushedConfigSlice struct {
	Owner           string // the owning service, (spec.config_slice).service_name
	SliceField      int32  // the owner's registered tenant_slice_field
	Package         string // the slice message's proto package
	MessageName     string
	MessageFullName string // Package.MessageName
	ProtoFile       string // the declaring file, relative to the proto dir
}

// isPushedSlice reports whether msg's (spec.config_slice) asks for push delivery.
func isPushedSlice(msg parser.MessageDescriptor) bool {
	return msg.Annotations["config_slice_delivery"].EnumValue == configSliceDeliveryPush
}

// PushedConfigSlices returns the pushed tenant slices dp declares, in file
// order, and refuses one the contract cannot carry: an owner with no
// registered tenant_slice_field (the number is the slice's identity between
// the record store's build and the owner's, so only the registry gives it,
// never a build), an owner that is tenant-owned (the push goes from a tenant
// to a /system service), and a second pushed slice for one owner (the owner's
// number names one). It never assigns a registry field.
func PushedConfigSlices(dp *parser.DescriptorParser, reg *ServiceRegistry) ([]PushedConfigSlice, error) {
	tenantOwned := parser.TenantOwnedServices(dp)
	files := dp.GetAllFiles()
	var out []PushedConfigSlice
	byOwner := map[string]PushedConfigSlice{}
	for _, relPath := range sortedFilePaths(files) {
		fileDesc := files[relPath]
		if IsInfraProtoFile(relPath, fileDesc) {
			continue
		}
		for _, msg := range fileDesc.Messages {
			if !isPushedSlice(msg) {
				continue
			}
			owner, ok, err := configSliceOwner(relPath, fileDesc, msg, configSliceScopeTenant)
			if err != nil {
				return nil, err
			}
			if !ok {
				// Another scope: configSliceOwner's caller for that scope refuses it.
				continue
			}
			full := fileDesc.Package + "." + msg.Name
			if tenantOwned[owner] {
				return nil, fmt.Errorf("%s: %s is a pushed tenant slice (CONFIG_SLICE_DELIVERY_PUSH) of %q, which is tenant-owned: a slice is pushed from a tenant to a /system service", relPath, full, owner)
			}
			if prev, dup := byOwner[owner]; dup {
				return nil, fmt.Errorf("%s: %q has two pushed slices, %s (%s) and %s: an owner's registered tenant_slice_field names one pushed slice", relPath, owner, prev.MessageFullName, prev.ProtoFile, full)
			}
			field, ok := reg.TenantSliceFieldIfPresent(owner)
			if !ok {
				return nil, fmt.Errorf("%s: %s is a pushed tenant slice (CONFIG_SLICE_DELIVERY_PUSH) of %q, which has no registered tenant_slice_field: it is the slice's identity on the wire between the record store and %s, so the registry gives it, never a build. In a checkout of the authority run\n  tacplus registry register %s --tenant-slice\nand merge it, then sync this registry", relPath, full, owner, owner, owner)
			}
			s := PushedConfigSlice{
				Owner:           owner,
				SliceField:      field,
				Package:         fileDesc.Package,
				MessageName:     msg.Name,
				MessageFullName: full,
				ProtoFile:       relPath,
			}
			byOwner[owner] = s
			out = append(out, s)
		}
	}
	return out, nil
}

// OwnedPushedConfigSlices returns the pushed tenant slices owner declares in
// flatProtoDir, the registry read from inputDir: what a build of owner serves.
func OwnedPushedConfigSlices(inputDir, flatProtoDir, owner string) ([]PushedConfigSlice, error) {
	reg, err := LoadServiceRegistry(inputDir)
	if err != nil {
		return nil, fmt.Errorf("pushed config slices: loading registry: %w", err)
	}
	dp, err := parser.NewDescriptorParser(flatProtoDir)
	if err != nil {
		return nil, fmt.Errorf("pushed config slices: %w", err)
	}
	pushed, err := PushedConfigSlices(dp, reg)
	if err != nil {
		return nil, err
	}
	var out []PushedConfigSlice
	for _, s := range pushed {
		if s.Owner == owner {
			out = append(out, s)
		}
	}
	return out, nil
}

// ConfigPushOwner is one owner a tenant's record store may push a slice to:
// its registered tenant_slice_field and its routing label.
type ConfigPushOwner struct {
	SliceField int32  `json:"sliceField"`
	Owner      string `json:"owner"`
}

// ConfigPushOwners returns every owner the registry read from inputDir gives
// a tenant_slice_field, self aside, in field order: the publisher's owners in
// a build of the record store self. The store's run never holds an owner's
// proto, so it cannot tell a pushed slice from a TenantConfig one: what the
// tenant writes for a field is what it pushes, and an owner that serves no
// ConfigPush refuses the stream.
func ConfigPushOwners(inputDir, self string) ([]ConfigPushOwner, error) {
	reg, err := LoadServiceRegistry(inputDir)
	if err != nil {
		return nil, fmt.Errorf("config push owners: loading registry: %w", err)
	}
	var out []ConfigPushOwner
	for _, e := range reg.TenantSlices() {
		if e.Name != self {
			out = append(out, ConfigPushOwner{SliceField: e.TenantSliceField, Owner: e.Name})
		}
	}
	return out, nil
}

// RecordStorePushOwners returns the publisher's owners for a build of the
// service self (its label; selfPackage its package), or none when self is no
// tenant's record store: a tenant-owned (spec.record_store), whose instance is
// one tenant's store, the only publisher a receiver admits.
func RecordStorePushOwners(inputDir, flatProtoDir, selfPackage, self string) ([]ConfigPushOwner, error) {
	if inputDir == "" || flatProtoDir == "" || selfPackage == "" || self == "" {
		return nil, nil
	}
	store, err := IsRecordStore(flatProtoDir, selfPackage)
	if err != nil || !store {
		return nil, err
	}
	dp, err := parser.NewDescriptorParser(flatProtoDir)
	if err != nil {
		return nil, fmt.Errorf("config push owners: %w", err)
	}
	if !parser.TenantOwnedServices(dp)[self] {
		return nil, nil
	}
	return ConfigPushOwners(inputDir, self)
}

// TenantSliceRecordPackage, TenantSliceRecordName and TenantSliceRecordProto
// name the sys record a (spec.record_store).config_push store holds its
// tenant's pushed slices in (tacplus#927), keyed by TenantSliceRecordKey.
const (
	TenantSliceRecordPackage = "configpush"
	TenantSliceRecordName    = "TenantSliceRecord"
	TenantSliceRecordProto   = "sys/configpush.proto"
	TenantSliceRecordKey     = "slice_field"
)

// tenantSliceRecordType is the sys record configpush.TenantSliceRecord as the
// record plane of a config_push store carries it: on the S2S half alone, its
// reads and watches using the trait audience, acked at the LOCAL floor.
// It is no (spec.record), so no other store, event bus or C2S reader carries it.
var tenantSliceRecordType = recordType{
	typeName:   TenantSliceRecordName,
	pkg:        TenantSliceRecordPackage,
	relPath:    TenantSliceRecordProto,
	key:        TenantSliceRecordKey,
	durability: "DURABILITY_LOCAL",
	keyType:    "int32",
	s2sOnly:    true,
}

var configPushWriterName = regexp.MustCompile(spiffe.SegmentPattern)

type configPushWriter struct {
	file, service      string
	endLine, endColumn int
	imports            []string
	actors             []string
}

func (w *configPushWriter) equal(other *configPushWriter) bool {
	if w == nil || other == nil {
		return w == other
	}
	return w.file == other.file && w.service == other.service && slices.Equal(w.actors, other.actors)
}

func resolveConfigPushWriter(files map[string]*parser.FileDescriptor, store *parser.FileDescriptor) (*configPushWriter, error) {
	grant := store.ConfigPushWriters
	if grant == nil {
		return nil, nil
	}
	var actors []string
	for _, actor := range grant.GetAuthActors() {
		if !configPushWriterName.MatchString(actor) {
			return nil, fmt.Errorf("config_push_writers: %q is not a named delegate", actor)
		}
		actors = append(actors, regexp.QuoteMeta(actor))
	}
	slices.Sort(actors)
	for _, path := range sortedFilePaths(files) {
		fd := files[path]
		for _, svc := range fd.Services {
			if fd.Package+"."+svc.Name != grant.GetC2SService() {
				continue
			}
			host := svc.HostLabel
			if host == "" {
				host = fd.ServiceName
			}
			if !svc.IsC2S || !svc.AuthEntitledUsers || host != store.ServiceName || !parser.IsTenantRouted(fd, &svc, map[string]bool{store.ServiceName: true}) {
				return nil, fmt.Errorf("config_push_writers: %s must be a tenant-routed, entitled C2S service hosted by %q", grant.GetC2SService(), store.ServiceName)
			}
			return &configPushWriter{
				file: path, service: svc.Name, imports: fd.Imports, actors: slices.Compact(actors),
				endLine: svc.EndLine, endColumn: svc.EndColumn,
			}, nil
		}
	}
	return nil, fmt.Errorf("config_push_writers: C2S service %q not found", grant.GetC2SService())
}

// closingBrace converts protoc's source span to a byte offset. Protoc counts
// bytes within a line and expands tabs to eight-column stops.
func (w *configPushWriter) closingBrace(text string) int {
	line, col := 0, 0
	for i := 0; i < len(text); i++ {
		if line == w.endLine && col == w.endColumn-1 && text[i] == '}' {
			return i
		}
		switch text[i] {
		case '\n':
			line++
			col = 0
		case '\t':
			col += 8 - col%8
		default:
			col++
		}
	}
	return -1
}

func (w *configPushWriter) methods() string {
	policy := "principal: RPC_PRINCIPAL_USER, flags: [RPC_FLAG_AUTH_ENTITLED_USERS, RPC_FLAG_TENANT_EXPLICIT_GRANT]"
	if len(w.actors) > 0 {
		policy += ", auth_actors: " + authServicesLiteral(w.actors)
	}
	var methods strings.Builder
	// Get is the read an update or delete takes its expected_revision from
	// (tacplus#1275); it carries no durability floor.
	for _, op := range []struct {
		verb, description, key string
		write                  bool
	}{
		{"Create", "Create an absent slice record.", "item." + TenantSliceRecordKey, true},
		{"Update", "Replace the settings of an existing slice record at the revision it names.", "item." + TenantSliceRecordKey, true},
		{"Delete", "Remove the slice record at the revision it names and publish its absence at the acknowledged revision.", TenantSliceRecordKey, true},
		{"Get", "Read the slice record and the revision an update or delete must name.", TenantSliceRecordKey, false},
	} {
		durability := ""
		if op.write {
			durability = tenantSliceRecordType.durability
		}
		fmt.Fprintf(&methods, `  // %s
  rpc %[2]sTenantSliceRecord(configpush.%[2]sTenantSliceRecordRequest) returns (configpush.%[2]sTenantSliceRecordResponse) {
    option (spec.rpc) = {%[3]s, route_field: "target_tenant"};
    option (spec.record_entry) = %[4]s;
  }
`, op.description, op.verb, policy, entryBinding(tenantSliceRecordType, "", durability, op.key, ""))
	}
	return methods.String()
}

// Insert from the end of the file, before adding the import, so the source
// spans stay valid even when one file declares writers for multiple hosts.
func appendConfigPushWriterRPCs(dir string, writers []*configPushWriter) error {
	path := filepath.Join(dir, writers[0].file)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(data)
	slices.SortFunc(writers, func(a, b *configPushWriter) int {
		return cmp.Or(cmp.Compare(b.endLine, a.endLine), cmp.Compare(b.endColumn, a.endColumn))
	})
	for _, w := range writers {
		at := w.closingBrace(text)
		if at < 0 {
			return fmt.Errorf("%s: cannot locate config_push_writers service %s", w.file, w.service)
		}
		text = text[:at] + "\n" + w.methods() + text[at:]
	}
	data = []byte(text)
	if !slices.Contains(writers[0].imports, TenantSliceRecordProto) {
		data = injectImports(data, []string{fmt.Sprintf("import %q;", TenantSliceRecordProto)})
	}
	return fsroot.WriteFile(dir, path, data, 0644)
}

// AppendClientRPCsToProtos expands a store's writer before MCP discovery and
// the entitlement rescan, so its client and grant use the same RPC descriptor.
func AppendClientRPCsToProtos(dir, inputDir string) ([]string, error) {
	var modified []string
	declared, err := protoDirMayContain(dir, "config_push_writers")
	if err != nil {
		return nil, err
	}
	if declared {
		dp, err := parser.NewDescriptorParser(dir)
		if err != nil {
			return nil, err
		}
		planes, err := collectRecordQueryPlanes(dp)
		if err != nil {
			return nil, err
		}
		if err := validateRecordStoreConfigPush(dp, planes); err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		byFile := map[string][]*configPushWriter{}
		for _, plane := range planes {
			w := plane.configPushWriter
			if w == nil || seen[plane.host] {
				continue
			}
			seen[plane.host] = true
			if len(byFile[w.file]) == 0 {
				modified = append(modified, w.file)
			}
			byFile[w.file] = append(byFile[w.file], w)
		}
		for _, file := range modified {
			if err := appendConfigPushWriterRPCs(dir, byFile[file]); err != nil {
				return nil, err
			}
		}
	}
	carriers, err := AppendMcpCarrierRpcsToProtos(dir, inputDir)
	return append(modified, carriers...), err
}

// validateRecordStoreConfigPush refuses a (spec.record_store).config_push
// the generated feed cannot serve: on a store that is no tenant's (only a
// tenant-owned store's instance is one tenant's, the publisher a receiver
// admits), or on a store no (spec.trait) hosts a record plane on (the record
// would have no write surface and no change feed to watch).
func validateRecordStoreConfigPush(dp *parser.DescriptorParser, planes []traitPlane) error {
	tenantOwned := parser.TenantOwnedServices(dp)
	files := dp.GetAllFiles()
	for _, relPath := range sortedFilePaths(files) {
		fd := files[relPath]
		if !fd.RecordStore || !fd.RecordStorePush || fd.ServiceName == "" {
			continue
		}
		if !tenantOwned[fd.ServiceName] {
			return fmt.Errorf("%s: %q declares (spec.record_store).config_push but is not tenant-owned: only a tenant's record store ((spec.service).tenant_owned) publishes its tenant's pushed config slices", relPath, fd.ServiceName)
		}
		hosted := slices.ContainsFunc(planes, func(p traitPlane) bool { return p.host == fd.ServiceName })
		if !hosted {
			return fmt.Errorf("%s: %q declares (spec.record_store).config_push but no (spec.trait) hosts its record plane: configpush.TenantSliceRecord would have no write surface and no change feed", relPath, fd.ServiceName)
		}
	}
	return nil
}

// ConfigPushFeedPlane is the record plane a config_push store's generated
// feed watches configpush.TenantSliceRecord on: the S2S service the trait
// emits (S2SService) in the trait's proto package (Package), declared in
// ProtoFile.
type ConfigPushFeedPlane struct {
	Package    string
	S2SService string
	ProtoFile  string
}

// RecordStoreConfigPushFeed returns the plane a build of the service self
// (its label; selfPackage its package) feeds its publisher from, or nil when
// self declares no (spec.record_store).config_push. A store that hosts more
// than one plane carries the record on each; the feed watches the first, in
// file order. flatProtoDir is read before the plane is injected, so it holds
// the trait declarations alone.
func RecordStoreConfigPushFeed(flatProtoDir, selfPackage, self string) (*ConfigPushFeedPlane, error) {
	if flatProtoDir == "" || selfPackage == "" || self == "" {
		return nil, nil
	}
	dp, err := parser.NewDescriptorParser(flatProtoDir)
	if err != nil {
		return nil, fmt.Errorf("config push feed: %w", err)
	}
	push := false
	for _, fd := range dp.GetAllFiles() {
		if fd.Package == selfPackage && fd.RecordStore && fd.RecordStorePush {
			push = true
		}
	}
	if !push {
		return nil, nil
	}
	planes, err := collectRecordQueryPlanes(dp)
	if err != nil {
		return nil, fmt.Errorf("config push feed: %w", err)
	}
	for _, p := range planes {
		if p.host != self {
			continue
		}
		fd, err := dp.GetFileDescriptor(p.relPath)
		if err != nil {
			return nil, fmt.Errorf("config push feed: %w", err)
		}
		return &ConfigPushFeedPlane{Package: fd.Package, S2SService: p.s2sService, ProtoFile: p.relPath}, nil
	}
	return nil, fmt.Errorf("%q declares (spec.record_store).config_push but no (spec.trait) hosts its record plane", self)
}
