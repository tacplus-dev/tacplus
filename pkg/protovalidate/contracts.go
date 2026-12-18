// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package protovalidate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/tacplus-dev/tacplus/pkg/internal/proto"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// SystemContracts returns the complete descriptor set of the embedded sys
// protos, as a sys-only build compiles them: with the minimal generated/
// stubs and every import included. A release publishes it as the baseline
// the next release on its major is checked against (CheckRelease).
func SystemContracts() ([]byte, error) {
	dir, err := os.MkdirTemp("", "contracts-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := proto.CopySysProtos(dir); err != nil {
		return nil, err
	}
	// No services/ directory: this writes the minimal generated/ stubs.
	if _, _, _, err := proto.ScanAndGenerateConfigHolder(dir, dir); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "sys", "*.proto"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no embedded sys protos")
	}
	protoc, err := tactype.ResolveProtocBinary()
	if err != nil {
		return nil, err
	}
	out := filepath.Join(dir, "contracts.pb")
	args := []string{"-I" + dir, "--include_imports", "--descriptor_set_out=" + out}
	for _, f := range files {
		rel, err := filepath.Rel(dir, f)
		if err != nil {
			return nil, err
		}
		args = append(args, filepath.ToSlash(rel))
	}
	if output, err := exec.Command(protoc, args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("protoc failed: %w\n%s", err, output)
	}
	return os.ReadFile(out)
}
