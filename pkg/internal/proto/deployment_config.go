// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/verbs"
)

// DeploymentConfigWriteRPCIndex maps "<package>.<StateService>/<Method>" to
// true for each network RPC the kernel's deployment-config policy forbids.
// AppendStateServiceToProtos places the service beside its root.
func DeploymentConfigWriteRPCIndex(allFiles map[string]*parser.FileDescriptor) (map[string]bool, error) {
	writes := make(map[string]bool)
	for _, fd := range allFiles {
		protected := make(map[string]bool)
		for _, root := range fd.Messages {
			if root.HoldsDeploymentConfig {
				protected[StateServiceName(root.Annotations["service_state"].StringValue)] = true
			}
		}
		for _, svc := range fd.Services {
			if !protected[svc.Name] {
				continue
			}
			for _, m := range svc.Methods {
				shape := verbs.MethodShape{Name: m.Name, ClientStreaming: m.ClientStreaming, ServerStreaming: m.ServerStreaming}
				if m.Collection != nil {
					shape.CollectionMode = m.Collection.Mode
				} else if verb, _ := verbs.LeadingVerb(m.Name); verb == "Watch" && m.ServerStreaming && !m.ClientStreaming {
					// A synthesized state Watch streams the boundary directly,
					// without a method_collection envelope.
					shape.CollectionMode = "WATCH"
				}
				class, err := verbs.Classify(shape)
				if err != nil || class.Access != verbs.AccessRead {
					writes[fd.Package+"."+svc.Name+"/"+m.Name] = true
				}
			}
		}
	}
	return writes, nil
}

// DeploymentConfigWriteRefusal is the status description for a denied RPC.
func DeploymentConfigWriteRefusal(method string) string {
	return method + ": the root holds fleet deployment config, written only in-process by pipeline apply or boot install, never over the network"
}
