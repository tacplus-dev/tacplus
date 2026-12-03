// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// Package core is the core of a service with budget lanes (#1228): it meters
// its llmproxy calls by passing the generated S2S client's method to the
// generated meter, and offers the lanes' balances. Built, not run.
package core

import (
	"context"

	"gitlab.com/example/dummy/laned/model/budgetlanes"
	sm "gitlab.com/example/dummy/laned/model/s2sm"
	llmproxy "gitlab.com/example/dummy/laned/model/types/services/llmproxy"
	laned "gitlab.com/example/dummy/laned/model/types/services/laned"
)

// Turn asks llmproxy for a session turn on the trace of the inbound request,
// charged to lane.
func Turn(ctx context.Context, m *sm.ServiceManager, meter *budgetlanes.Meter, lane laned.SpendLane, traceID, prompt string) (string, error) {
	// The call is made because of the inbound request: it goes on its trace.
	req := &llmproxy.SessionTurnRequest{ModelAlias: "default", Prompt: prompt, TraceId: traceID}
	resp, err := meter.GenerateSessionTurn(ctx, lane, req, m.Grpc().Clients().Services().LlmProxyClient().GenerateSessionTurn)
	if err != nil {
		return "", err
	}
	return resp.GetText(), nil
}

// NewMeter meters the lanes of the service's current Config.
func NewMeter(config func() *laned.Config) *budgetlanes.Meter {
	return budgetlanes.New(config, budgetlanes.NewMemoryLedger())
}
