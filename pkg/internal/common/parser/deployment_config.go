// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"fmt"

	spec "github.com/tacplus-dev/tacplus/target/proto/spec/sys"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// holdsDeploymentConfig reports whether a state root has a direct field marked
// as deployment config or typed as a service's (spec.grpc_config) message.
func holdsDeploymentConfig(root protoreflect.MessageDescriptor) bool {
	for i := 0; i < root.Fields().Len(); i++ {
		field := root.Fields().Get(i)
		if proto.GetExtension(field.Options(), spec.E_DeploymentConfig).(bool) {
			return true
		}
		if msg := field.Message(); msg != nil && proto.HasExtension(msg.Options(), spec.E_GrpcConfig) {
			return true
		}
	}
	return false
}

// parseDeploymentConfig validates the policy before any language generates
// code. Walk nested declarations too: the simplified model only lists top-level
// messages, so a misplaced mark inside a boundary would otherwise be lost.
func (p *DescriptorParser) parseDeploymentConfig(md protoreflect.MessageDescriptor) bool {
	for i := 0; i < md.Messages().Len(); i++ {
		p.parseDeploymentConfig(md.Messages().Get(i))
	}
	isState := proto.HasExtension(md.Options(), spec.E_ServiceState)
	protected := isState && holdsDeploymentConfig(md)
	if protected && proto.GetExtension(md.Options(), spec.E_DisableAuthMessage).(bool) {
		p.parseErrs = append(p.parseErrs, fmt.Sprintf("%s holds deployment config: (spec.disable_auth_message) would allow unauthenticated network writes", md.FullName()))
	}
	for i := 0; i < md.Fields().Len(); i++ {
		field := md.Fields().Get(i)
		opts := field.Options()
		switch {
		case !isState && proto.HasExtension(opts, spec.E_DeploymentConfig):
			p.parseErrs = append(p.parseErrs, fmt.Sprintf("%s: (spec.deployment_config) requires a direct field of a (spec.service_state) root", field.FullName()))
		case protected && proto.GetExtension(opts, spec.E_InstanceKeyed).(bool):
			p.parseErrs = append(p.parseErrs, fmt.Sprintf("%s: (spec.instance_keyed) would grant every authenticated caller network write access to a root holding deployment config", field.FullName()))
		case protected && proto.HasExtension(opts, spec.E_BoundaryCallers):
			p.parseErrs = append(p.parseErrs, fmt.Sprintf("%s: (spec.boundary_callers) would grant network write access to a root holding deployment config", field.FullName()))
		}
	}
	return protected
}
