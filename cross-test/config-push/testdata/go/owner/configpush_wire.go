// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package sm

import (
	"context"

	"gitlab.com/example/dummy/tenancy/tacplus/model/chassis/configpush"
	"gitlab.com/example/dummy/tenancy/tacplus/model/chassis/token"
	"gitlab.com/example/dummy/tenancy/tacplus/model/types/sys/grpcconfig"
	"google.golang.org/grpc"
)

// WireReceiver exposes the owner's generated receiver to the cross-module wire test.
func WireReceiver(domain string, authenticate func(context.Context) (*token.TokenWrapper, error), registry configpush.TenantRegistry, srv *grpc.Server) (*ServiceManager, error) {
	sm := &ServiceManager{cfg: &grpcconfig.Config{SpiffeTrustDomain: domain}}
	sm.authenticateFunc = authenticate
	sm.configPush = newConfigPushReceiver(sm)
	sm.configPush.SetTenantRegistry(registry)
	return sm, sm.configPush.RegisterServices(srv)
}
