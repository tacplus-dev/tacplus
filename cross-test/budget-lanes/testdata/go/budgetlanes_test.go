// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// The generated meter of cross-test/proto-lanes (#1228), run by
// cross-test/budget-lanes in the generated model/budgetlanes package.
package budgetlanes_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"gitlab.com/example/dummy/laned/model/budgetlanes"
	llmproxy "gitlab.com/example/dummy/laned/model/types/services/llmproxy"
	laned "gitlab.com/example/dummy/laned/model/types/services/laned"
)

// noon of 2026-12-02 UTC, day 20424 since the Unix epoch.
var noon = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func config() *laned.Config {
	return &laned.Config{
		DayJobMicroUsdPerDay:         1000,
		AboveAndBeyondMicroUsdPerDay: 500,
		ReserveMicroUsdPerDay:        0,
		PersonalMicroUsdPerDay:       200,
	}
}

func meter(c *clock) *budgetlanes.Meter {
	return budgetlanes.New(config, nil).WithClock(c.now)
}

// turn is llmproxy's GenerateSessionTurn: it reports cost, and records the
// request it was given.
type turn struct {
	calls int
	cost  int64
	got   *llmproxy.SessionTurnRequest
	err   error
}

func (f *turn) call(_ context.Context, req *llmproxy.SessionTurnRequest, _ ...grpc.CallOption) (*llmproxy.SessionTurnResponse, error) {
	f.calls++
	f.got = req
	if f.err != nil {
		return nil, f.err
	}
	return &llmproxy.SessionTurnResponse{Text: "ok", Usage: &llmproxy.Usage{CostMicroUsd: f.cost}}, nil
}

func code(err error) codes.Code { return status.Code(err) }

func TestLanesAreTheEnumsValuesButZero(t *testing.T) {
	want := []laned.SpendLane{laned.SpendLane_SPEND_LANE_DAY_JOB, laned.SpendLane_SPEND_LANE_ABOVE_AND_BEYOND, laned.SpendLane_SPEND_LANE_RESERVE, laned.SpendLane_SPEND_LANE_PERSONAL}
	got := budgetlanes.Lanes()
	if len(got) != len(want) {
		t.Fatalf("Lanes() = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Lanes() = %v, want %v", got, want)
		}
	}
}

// A metered call is checked, made with the request as given (its trace_id
// too), and charged the cost its response reports, until the lane has spent
// its limit: then it is refused before the call.
func TestAMeteredCallIsChargedItsCostUntilTheLaneIsSpent(t *testing.T) {
	c := &clock{noon}
	m := meter(c)
	f := &turn{cost: 400}
	req := &llmproxy.SessionTurnRequest{Prompt: "hi", TraceId: "trace-1228"}
	for i := 0; i < 3; i++ { // 0, 400, 800: each under 1000
		resp, err := m.GenerateSessionTurn(context.Background(), laned.SpendLane_SPEND_LANE_DAY_JOB, req, f.call)
		if err != nil || resp.GetText() != "ok" {
			t.Fatalf("call %d: %v, %v", i, resp, err)
		}
		if f.got.GetTraceId() != "trace-1228" {
			t.Fatalf("call %d went with trace_id %q, not the caller's", i, f.got.GetTraceId())
		}
	}
	_, err := m.GenerateSessionTurn(context.Background(), laned.SpendLane_SPEND_LANE_DAY_JOB, req, f.call)
	if code(err) != codes.ResourceExhausted || f.calls != 3 {
		t.Fatalf("over the limit: err %v, calls %d; want RESOURCE_EXHAUSTED before a 4th call", err, f.calls)
	}
	// Another lane has its own limit.
	if err := m.Check(laned.SpendLane_SPEND_LANE_PERSONAL); err != nil {
		t.Fatalf("personal: %v", err)
	}
	balances, err := m.Balances()
	if err != nil {
		t.Fatal(err)
	}
	want := []budgetlanes.Balance{
		{Lane: laned.SpendLane_SPEND_LANE_DAY_JOB, LimitMicroUSD: 1000, SpentMicroUSD: 1200},
		{Lane: laned.SpendLane_SPEND_LANE_ABOVE_AND_BEYOND, LimitMicroUSD: 500},
		{Lane: laned.SpendLane_SPEND_LANE_RESERVE},
		{Lane: laned.SpendLane_SPEND_LANE_PERSONAL, LimitMicroUSD: 200},
	}
	if len(balances) != len(want) {
		t.Fatalf("Balances() = %+v", balances)
	}
	for i := range want {
		if balances[i] != want[i] {
			t.Fatalf("Balances() = %+v, want %+v", balances, want)
		}
	}
	if got, wantReset := m.ResetsAtMillis(), time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC).UnixMilli(); got != wantReset {
		t.Fatalf("ResetsAtMillis() = %d, want %d", got, wantReset)
	}
}

// The next UTC day starts every lane afresh.
func TestTheSpendResetsAtUTCMidnight(t *testing.T) {
	c := &clock{noon}
	m := meter(c)
	if err := m.Charge(laned.SpendLane_SPEND_LANE_PERSONAL, 200); err != nil {
		t.Fatal(err)
	}
	if code(m.Check(laned.SpendLane_SPEND_LANE_PERSONAL)) != codes.ResourceExhausted {
		t.Fatal("a spent lane was admitted")
	}
	c.t = time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	if err := m.Check(laned.SpendLane_SPEND_LANE_PERSONAL); err != nil {
		t.Fatalf("the next day: %v", err)
	}
}

// A limit of 0 closes its lane; no lane, the zero value or an unknown one, is
// refused; a failed call is not charged; with no Config every lane is refused.
func TestRefusals(t *testing.T) {
	c := &clock{noon}
	m := meter(c)
	f := &turn{cost: 10}
	if _, err := m.GenerateSessionTurn(context.Background(), laned.SpendLane_SPEND_LANE_RESERVE, &llmproxy.SessionTurnRequest{}, f.call); code(err) != codes.ResourceExhausted || f.calls != 0 {
		t.Fatalf("a closed lane: %v, %d calls", err, f.calls)
	}
	for _, lane := range []laned.SpendLane{laned.SpendLane_SPEND_LANE_UNSPECIFIED, laned.SpendLane(99)} {
		if code(m.Check(lane)) != codes.InvalidArgument || code(m.Charge(lane, 1)) != codes.InvalidArgument {
			t.Fatalf("%v was taken for a lane", lane)
		}
	}
	f.err = status.Error(codes.Unavailable, "down")
	if _, err := m.GenerateSessionTurn(context.Background(), laned.SpendLane_SPEND_LANE_PERSONAL, &llmproxy.SessionTurnRequest{}, f.call); !errors.Is(err, f.err) && code(err) != codes.Unavailable {
		t.Fatalf("a failed call: %v", err)
	}
	if b, _ := m.Balances(); b[3].SpentMicroUSD != 0 {
		t.Fatalf("a failed call was charged: %+v", b[3])
	}
	none := budgetlanes.New(func() *laned.Config { return nil }, nil)
	if code(none.Check(laned.SpendLane_SPEND_LANE_DAY_JOB)) != codes.FailedPrecondition {
		t.Fatal("a lane was admitted with no Config")
	}
}

// The completion rpc is metered the same way.
func TestTheCompletionIsMeteredToo(t *testing.T) {
	m := meter(&clock{noon})
	call := func(_ context.Context, _ *llmproxy.GenerateCompletionRequest, _ ...grpc.CallOption) (*llmproxy.GenerateCompletionResponse, error) {
		return &llmproxy.GenerateCompletionResponse{Usage: &llmproxy.Usage{CostMicroUsd: 600}}, nil
	}
	if _, err := m.GenerateCompletionAsService(context.Background(), laned.SpendLane_SPEND_LANE_ABOVE_AND_BEYOND, &llmproxy.GenerateCompletionRequest{}, call); err != nil {
		t.Fatal(err)
	}
	if code(m.Check(laned.SpendLane_SPEND_LANE_ABOVE_AND_BEYOND)) != codes.ResourceExhausted {
		t.Fatal("600 of 500 was admitted again")
	}
}
