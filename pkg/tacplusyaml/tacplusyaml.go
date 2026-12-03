// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tacplusyaml

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/tacplus-dev/tacplus/pkg/buildinfo"
)

// Filename is the config file name written to the project root.
const Filename = "tacplus.yaml"

// ClientSurfaceConfig controls whether tacplus emits one client transport surface.
type ClientSurfaceConfig struct {
	Enabled *bool `yaml:"enabled,omitempty"`
}

// IsZero lets yaml omit an unset client surface while still preserving
// explicit enabled: false when present.
func (c ClientSurfaceConfig) IsZero() bool {
	return c.Enabled == nil
}

// ClientsConfig controls client transport surfaces emitted for this package.
type ClientsConfig struct {
	C2S ClientSurfaceConfig `yaml:"c2s,omitempty"`
	W2S ClientSurfaceConfig `yaml:"w2s,omitempty"`
	C2D ClientSurfaceConfig `yaml:"c2d,omitempty"`
}

// IsZero lets yaml omit an unset clients section.
func (c ClientsConfig) IsZero() bool {
	return c.C2S.IsZero() && c.W2S.IsZero() && c.C2D.IsZero()
}

// Source is one entry of the tacplus.yaml sources list. It is written either as
// a plain path/URL string or as a mapping {src: <path/URL>, layer: <name>}; the
// optional layer names the tree for the registry's per-grant source field.
type Source struct {
	Src   string `yaml:"src"`
	Layer string `yaml:"layer,omitempty"`
}

// UnmarshalYAML accepts a scalar (the source path/URL) or a {src, layer} mapping.
func (s *Source) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		var str string
		if err := node.Decode(&str); err != nil {
			return err
		}
		*s = Source{Src: str}
		return nil
	}
	type plain Source
	var p plain
	if err := node.Decode(&p); err != nil {
		return err
	}
	*s = Source(p)
	return nil
}

// MarshalYAML writes a layerless source back as the plain string it was read as.
func (s Source) MarshalYAML() (any, error) {
	if s.Layer == "" {
		return s.Src, nil
	}
	type plain Source
	return plain(s), nil
}

// Config represents the tacplus.yaml schema.
type Config struct {
	Import      string        `yaml:"import,omitempty"`       // path to base config to import (resolved relative to this file's directory)
	Kind        string        `yaml:"kind,omitempty"`         // what this project is: "service" (hosts a surface, has an identity), "client" (calls services, hosts nothing), "library" (contracts only: protos other projects build against). Unset = not stated; see CheckKind
	Language    string        `yaml:"language"`               // go, java, typescript, python, rust, swift
	Src         string        `yaml:"src"`                    // primary proto source (git URL or local path)
	Layer       string        `yaml:"layer,omitempty"`        // layer name of src (e.g. "platform"); carried as source on each registry grant and service from that tree
	Sources     []Source      `yaml:"sources,omitempty"`      // additional proto sources merged with src into one generation (e.g. a shared base + a reusable service's protos); each is a path/URL or {src, layer}
	Pkg         string        `yaml:"pkg"`                    // canonical package name (Java-style reverse DNS, e.g. "com.example.services.identity")
	Clients     ClientsConfig `yaml:"clients,omitempty"`      // generated C2S/W2S/C2D client transport surfaces
	OutputDir   string        `yaml:"output-dir"`             // output subdirectory relative to project dir (required)
	OutputName  string        `yaml:"output-name,omitempty"`  // generated package/dir segment name; default "model" (compiler stays "tacplus")
	Tacplus     string        `yaml:"tacplus,omitempty"`      // minimum tacplus MAJOR.MINOR this project needs (a floor, see CheckFloor); unset = no floor
	Depends     []string      `yaml:"depends,omitempty"`      // services this one calls, by registry name ("llmproxy", "llmproxy@1.2", or "kernel@main", locked in tacplus.lock); their protos are fetched through the registry and merged into this generation (see CheckDepends)
	TestDepends []string      `yaml:"test-depends,omitempty"` // services only this project's TESTS use; they join local generation like depends but are not part of the contract: a fleet build neither scopes by them nor digests them (image builds skip tests). See CheckDepends
	GrpcServers string        `yaml:"grpc-servers,omitempty"` // "all": this project generates from every service's server surface (the gateway dispatches to all of them); unset: its own. See CheckScope
	GrpcClients string        `yaml:"grpc-clients,omitempty"` // "all": this project generates from every service's client surface (a CLI); unset: the services it declares in depends. See CheckScope
	States      string        `yaml:"states,omitempty"`       // "all": this project generates from every service's config and state (the kernel holds them all); unset: its own and its depends'. See CheckScope
	Records     string        `yaml:"records,omitempty"`      // "all": this project generates from every (spec.record) in the fleet (the record store subscribes to them all); unset: its own and its depends'. See CheckScope
	FleetBuilt  bool          `yaml:"fleet-built,omitempty"`  // true: a fleet builds this service from its locked commit against the fleet's merged protos (it handles the fleet's own types), never running its release image; unset: its release image runs as is. A fleet build refuses a release image for a service whose generation reads the fleet (a whole scope, a caller list the fleet stamps): USER.md, "Which services a fleet builds"
	Contribute  *Contribute   `yaml:"contribute,omitempty"`   // what a kind: service project contributes to its fleet's gateway: a webapp module and clients, each built by a fixed recipe. See CheckContribute
	Box         *Box          `yaml:"box,omitempty"`          // how a kind: service project runs in its fleet's box (fleetbox): what it copies from its release image, its binary, args, ports, readiness and config. See CheckBox
	Advisor     *Advisor      `yaml:"advisor,omitempty"`      // where this service's LLM advisor lives; tacplus generates its model port and the gate that keeps it from any state client, S2S client or token. See CheckAdvisor
	Header      string        `yaml:"header,omitempty"`       // free-form text stamped as a comment at the top of every generated file (e.g. a copyright line and an SPDX identifier); its first line is also the author of generated package manifests, and its SPDX-License-Identifier the license of generated Cargo manifests. Unset: generated code carries no copyright line
}

// Exists returns true if tacplus.yaml exists in dir.
func Exists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, Filename))
	return err == nil
}

// Read reads and parses tacplus.yaml from dir.
func Read(dir string) (*Config, error) {
	data, err := os.ReadFile(filepath.Join(dir, Filename))
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", Filename, err)
	}
	if err := rejectRemovedFields(data, Filename); err != nil {
		return nil, err
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse %s: %w", Filename, err)
	}

	if cfg.Language == "" {
		return nil, fmt.Errorf("%s: language is required", Filename)
	}
	if cfg.OutputDir == "" {
		return nil, fmt.Errorf("%s: output-dir is required", Filename)
	}
	if err := CheckFloor(cfg.Tacplus, buildinfo.Version); err != nil {
		return nil, err
	}
	if err := CheckDepends(append(append([]string{}, cfg.Depends...), cfg.TestDepends...)); err != nil {
		return nil, err
	}
	if err := CheckKind(cfg.Kind); err != nil {
		return nil, err
	}
	if err := CheckScope(cfg.GrpcServers, cfg.GrpcClients, cfg.States, cfg.Records); err != nil {
		return nil, err
	}
	if err := CheckContribute(cfg.Kind, cfg.Contribute); err != nil {
		return nil, err
	}
	if err := CheckAdvisor(cfg.Kind, cfg.Advisor); err != nil {
		return nil, err
	}
	if err := CheckBox(cfg.Kind, cfg.Box); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Write writes cfg to tacplus.yaml in dir.
func Write(dir string, cfg *Config) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("failed to marshal %s: %w", Filename, err)
	}

	path := filepath.Join(dir, Filename)
	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", Filename, err)
	}

	return nil
}

// ReadFile reads a specific yaml config file, resolving any import directives recursively.
// The returned Config has imports fully merged (base first, then overlay).
func ReadFile(path string) (*Config, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve path %s: %w", path, err)
	}
	return readFileChain(absPath, make(map[string]bool))
}

// readFileChain reads a config file and recursively resolves imports.
// The seen map tracks visited files to detect circular imports.
func readFileChain(absPath string, seen map[string]bool) (*Config, error) {
	if seen[absPath] {
		return nil, fmt.Errorf("circular import detected: %s", absPath)
	}
	seen[absPath] = true

	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", absPath, err)
	}
	if err := rejectRemovedFields(data, absPath); err != nil {
		return nil, err
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse %s: %w", absPath, err)
	}

	// If this file imports a base, load it first
	if cfg.Import != "" {
		importPath := cfg.Import
		if !filepath.IsAbs(importPath) {
			importPath = filepath.Join(filepath.Dir(absPath), importPath)
		}
		importPath, err = filepath.Abs(importPath)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve import path %s: %w", cfg.Import, err)
		}

		base, err := readFileChain(importPath, seen)
		if err != nil {
			return nil, fmt.Errorf("import %s: %w", cfg.Import, err)
		}

		// Clear the import field before merging — it's been resolved
		cfg.Import = ""
		merged := MergeConfigs(base, &cfg)
		return merged, nil
	}

	return &cfg, nil
}

// ReadFiles reads multiple config files and merges them left-to-right.
// Later files override earlier ones. Each file may contain import directives.
func ReadFiles(paths []string) (*Config, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("no config files specified")
	}

	result, err := ReadFile(paths[0])
	if err != nil {
		return nil, err
	}

	for _, path := range paths[1:] {
		overlay, err := ReadFile(path)
		if err != nil {
			return nil, err
		}
		result = MergeConfigs(result, overlay)
	}

	// Apply defaults and validate
	if result.Language == "" {
		return nil, fmt.Errorf("language is required (not set in any config file)")
	}
	if result.OutputDir == "" {
		return nil, fmt.Errorf("output-dir is required (not set in any config file)")
	}
	if err := CheckFloor(result.Tacplus, buildinfo.Version); err != nil {
		return nil, err
	}
	if err := CheckDepends(append(append([]string{}, result.Depends...), result.TestDepends...)); err != nil {
		return nil, err
	}
	if err := CheckKind(result.Kind); err != nil {
		return nil, err
	}
	if err := CheckScope(result.GrpcServers, result.GrpcClients, result.States, result.Records); err != nil {
		return nil, err
	}
	if err := CheckContribute(result.Kind, result.Contribute); err != nil {
		return nil, err
	}
	if err := CheckAdvisor(result.Kind, result.Advisor); err != nil {
		return nil, err
	}
	if err := CheckBox(result.Kind, result.Box); err != nil {
		return nil, err
	}
	return result, nil
}

// MergeConfigs merges overlay on top of base using the following semantics:
//   - Strings: overlay wins if non-empty
func MergeConfigs(base, overlay *Config) *Config {
	result := *base // shallow copy

	// Strings: overlay wins if non-empty
	if overlay.Language != "" {
		result.Language = overlay.Language
	}
	if overlay.Src != "" {
		result.Src = overlay.Src
	}
	if overlay.Layer != "" {
		result.Layer = overlay.Layer
	}
	// Sources: overlay wins if it declares any (layered -c override semantics).
	if len(overlay.Sources) > 0 {
		result.Sources = overlay.Sources
	}
	if overlay.Pkg != "" {
		result.Pkg = overlay.Pkg
	}

	result.Clients = MergeClientsConfig(result.Clients, overlay.Clients)

	// OutputDir: overlay wins if non-empty
	if overlay.OutputDir != "" {
		result.OutputDir = overlay.OutputDir
	}

	// OutputName: overlay wins if non-empty
	if overlay.OutputName != "" {
		result.OutputName = overlay.OutputName
	}

	// Tacplus floor: overlay wins if non-empty
	if overlay.Tacplus != "" {
		result.Tacplus = overlay.Tacplus
	}

	// Kind: overlay wins if non-empty
	if overlay.Kind != "" {
		result.Kind = overlay.Kind
	}

	// Depends: overlay wins if it declares any (same semantics as Sources)
	if len(overlay.Depends) > 0 {
		result.Depends = overlay.Depends
	}
	if len(overlay.TestDepends) > 0 {
		result.TestDepends = overlay.TestDepends
	}

	// Contribute: overlay wins if it declares one (same semantics as Sources)
	if overlay.Contribute != nil {
		result.Contribute = overlay.Contribute
	}

	// Advisor: overlay wins if it declares one (same semantics as Contribute)
	if overlay.Advisor != nil {
		result.Advisor = overlay.Advisor
	}

	// Box: overlay wins if it declares one (same semantics as Contribute)
	if overlay.Box != nil {
		result.Box = overlay.Box
	}

	// Header: overlay wins if non-empty
	if overlay.Header != "" {
		result.Header = overlay.Header
	}

	// Scope: overlay wins if non-empty
	if overlay.GrpcServers != "" {
		result.GrpcServers = overlay.GrpcServers
	}
	if overlay.GrpcClients != "" {
		result.GrpcClients = overlay.GrpcClients
	}
	if overlay.States != "" {
		result.States = overlay.States
	}
	if overlay.Records != "" {
		result.Records = overlay.Records
	}

	return &result
}

// MergeClientsConfig merges overlay client-surface settings onto base.
func MergeClientsConfig(base, overlay ClientsConfig) ClientsConfig {
	return ClientsConfig{
		C2S: MergeClientSurfaceConfig(base.C2S, overlay.C2S),
		W2S: MergeClientSurfaceConfig(base.W2S, overlay.W2S),
		C2D: MergeClientSurfaceConfig(base.C2D, overlay.C2D),
	}
}

// MergeClientSurfaceConfig merges overlay client-surface settings onto base.
func MergeClientSurfaceConfig(base, overlay ClientSurfaceConfig) ClientSurfaceConfig {
	result := base
	if overlay.Enabled != nil {
		result.Enabled = overlay.Enabled
	}
	return result
}

func rejectRemovedFields(data []byte, source string) error {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("failed to parse %s: %w", source, err)
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return nil
	}

	removed := map[string]string{
		"grpc-s2s-clients":     "use (spec.grpc_s2s_client) file options",
		"grpc-c2s-clients":     "use (spec.grpc_c2s_client) file options",
		"grpc-w2s-clients":     "use (spec.grpc_w2s_client) file options",
		"rest-clients":         "use service annotations plus rest_method/rest_path annotations",
		"all-grpc-servers":     "generation is annotation-driven",
		"all-grpc-s2s-clients": "generation is annotation-driven",
		"all-grpc-c2s-clients": "generation is annotation-driven",
		"all-grpc-w2s-clients": "generation is annotation-driven",
		"all-grpc":             "generation is annotation-driven",
		"all-rest-clients":     "generation is annotation-driven",
		"all-states":           "state access is derived from proto annotations",
		"container":            "container image builds are no longer performed by tacplus",
		"mounts":               "tacplus no longer re-runs itself in a container",
		"workspace":            "tacplus no longer re-runs itself in a container",
		"post-gen":             "downstream build commands must run in the invoking workflow",
	}
	for i := 0; i+1 < len(root.Content[0].Content); i += 2 {
		key := root.Content[0].Content[i].Value
		if msg, ok := removed[key]; ok {
			return fmt.Errorf("%s: %q has been removed; %s", source, key, msg)
		}
	}
	return nil
}
