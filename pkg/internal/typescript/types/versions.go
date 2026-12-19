// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/packages"
)

func typeScriptDependencyVersion(pkgName string) (string, error) {
	registry, err := packages.GetPackageRegistry()
	if err != nil {
		return "", fmt.Errorf("failed to load package registry: %w", err)
	}
	if ver, ok := registry.GetTypeScriptVersion(pkgName); ok {
		return ver, nil
	}
	return "", fmt.Errorf("%s version not found in dependencies.yaml", pkgName)
}

// defaultNodeEngine is the chassis engines.node when dependencies.yaml states
// no tools.node: at or above what the TypeScript pins need
// (@bufbuild/protoc-gen-es 2.16 needs Node >=22) and what the typed HTTP
// client's load_pub_default_certs needs (tls.getCACertificates('system'),
// Node 22.15 and 23.10), on a line that still gets security fixes (18 and 20
// are end of life). 23.0 to 23.9 lack it, and 23 is end of life too, so the
// range skips 23.
const defaultNodeEngine = ">=22.15.0 <23 || >=24"

// typeScriptNodeEngine is the engines.node of the generated chassis manifests:
// dependencies.yaml's tools.node, else defaultNodeEngine.
func typeScriptNodeEngine() (string, error) {
	registry, err := packages.GetPackageRegistry()
	if err != nil {
		return "", fmt.Errorf("failed to load package registry: %w", err)
	}
	if ver, ok := registry.GetToolVersion("node"); ok && ver != "" {
		return ver, nil
	}
	return defaultNodeEngine, nil
}

// typeScriptCompilerVersion is the typescript devDependency of the generated
// manifests, the root's and each chassis package's: dependencies.yaml's
// tools.typescript, so a floor moves there alone (tacplus#949).
func typeScriptCompilerVersion() (string, error) {
	registry, err := packages.GetPackageRegistry()
	if err != nil {
		return "", fmt.Errorf("failed to load package registry: %w", err)
	}
	if ver, ok := registry.GetToolVersion("typescript"); ok && ver != "" {
		return ver, nil
	}
	return "", fmt.Errorf("typescript tool version not found in dependencies.yaml")
}
