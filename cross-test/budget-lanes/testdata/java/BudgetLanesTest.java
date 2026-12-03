// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
// The generated meter of cross-test/proto-lanes (#1228), run by
// cross-test/budget-lanes.

package com.gitlab.example.dummy.laned;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.fail;

import java.time.Clock;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.List;

import org.junit.jupiter.api.Test;

import com.gitlab.example.dummy.laned.model.budgetlanes.Meter;
import com.gitlab.example.dummy.laned.model.types.services.llmproxy.Llmproxy;
import com.gitlab.example.dummy.laned.model.types.services.laned.LanedOuterClass.Config;
import com.gitlab.example.dummy.laned.model.types.services.laned.LanedOuterClass.SpendLane;
import com.gitlab.example.dummy.laned.model.types.sys.errors.ProtoException;

class BudgetLanesTest {
    /** Noon of 2026-12-02 UTC. */
    private static final Instant NOON = Instant.parse("2026-12-02T12:00:00Z");

    private static Config config() {
        return Config.newBuilder()
            .setDayJobMicroUsdPerDay(1000)
            .setAboveAndBeyondMicroUsdPerDay(500)
            .setReserveMicroUsdPerDay(0)
            .setPersonalMicroUsdPerDay(200)
            .build();
    }

    private static Meter meter(Instant now) {
        return new Meter(BudgetLanesTest::config, null).withClock(Clock.fixed(now, ZoneOffset.UTC));
    }

    private static Llmproxy.SessionTurnResponse turn(long cost) {
        return Llmproxy.SessionTurnResponse.newBuilder()
            .setText("ok")
            .setUsage(Llmproxy.Usage.newBuilder().setCostMicroUsd(cost))
            .build();
    }

    private static int code(Runnable r) {
        try {
            r.run();
        } catch (ProtoException e) {
            return e.getCode();
        }
        return -1;
    }

    @Test
    void lanesAreTheEnumsValuesButZero() {
        assertEquals(List.of(SpendLane.SPEND_LANE_DAY_JOB, SpendLane.SPEND_LANE_ABOVE_AND_BEYOND, SpendLane.SPEND_LANE_RESERVE, SpendLane.SPEND_LANE_PERSONAL), Meter.lanes());
    }

    @Test
    void aMeteredCallIsChargedItsCostUntilTheLaneIsSpent() {
        Meter m = meter(NOON);
        List<String> traces = new ArrayList<>();
        Llmproxy.SessionTurnRequest request = Llmproxy.SessionTurnRequest.newBuilder().setTraceId("trace-1228").build();
        for (int i = 0; i < 3; i++) {
            Llmproxy.SessionTurnResponse response = m.generateSessionTurn(SpendLane.SPEND_LANE_DAY_JOB, request, r -> {
                traces.add(r.getTraceId());
                return turn(400);
            });
            assertEquals("ok", response.getText());
        }
        assertEquals(List.of("trace-1228", "trace-1228", "trace-1228"), traces, "each call goes with the caller's trace_id");
        assertEquals(ProtoException.RESOURCE_EXHAUSTED, code(() -> m.generateSessionTurn(SpendLane.SPEND_LANE_DAY_JOB, request, r -> {
            fail("a refused call was made");
            return null;
        })));
        m.check(SpendLane.SPEND_LANE_PERSONAL);
        assertEquals(List.of(
            new Meter.Balance(SpendLane.SPEND_LANE_DAY_JOB, 1000, 1200),
            new Meter.Balance(SpendLane.SPEND_LANE_ABOVE_AND_BEYOND, 500, 0),
            new Meter.Balance(SpendLane.SPEND_LANE_RESERVE, 0, 0),
            new Meter.Balance(SpendLane.SPEND_LANE_PERSONAL, 200, 0)), m.balances());
        assertEquals(Instant.parse("2026-12-03T00:00:00Z").toEpochMilli(), m.resetsAtMillis(), "the next UTC midnight");
    }

    @Test
    void theSpendResetsAtUtcMidnight() {
        Meter.MemoryLedger ledger = new Meter.MemoryLedger();
        Meter today = new Meter(BudgetLanesTest::config, ledger).withClock(Clock.fixed(NOON, ZoneOffset.UTC));
        today.charge(SpendLane.SPEND_LANE_PERSONAL, 200);
        assertEquals(ProtoException.RESOURCE_EXHAUSTED, code(() -> today.check(SpendLane.SPEND_LANE_PERSONAL)));
        today.withClock(Clock.fixed(Instant.parse("2026-12-03T00:00:00Z"), ZoneOffset.UTC));
        today.check(SpendLane.SPEND_LANE_PERSONAL);
    }

    @Test
    void refusals() {
        Meter m = meter(NOON);
        assertEquals(ProtoException.RESOURCE_EXHAUSTED, code(() -> m.generateSessionTurn(SpendLane.SPEND_LANE_RESERVE, Llmproxy.SessionTurnRequest.getDefaultInstance(), r -> {
            fail("a closed lane's call was made");
            return null;
        })));
        for (SpendLane lane : new SpendLane[] {SpendLane.SPEND_LANE_UNSPECIFIED, SpendLane.UNRECOGNIZED, null}) {
            assertEquals(ProtoException.INVALID_ARGUMENT, code(() -> m.check(lane)), lane + " was taken for a lane");
            assertEquals(ProtoException.INVALID_ARGUMENT, code(() -> m.charge(lane, 1)), lane + " was charged");
        }
        ProtoException down = new ProtoException(ProtoException.UNAVAILABLE, "down");
        assertEquals(down, assertThrows(ProtoException.class, () -> m.generateSessionTurn(SpendLane.SPEND_LANE_PERSONAL, Llmproxy.SessionTurnRequest.getDefaultInstance(), r -> {
            throw down;
        })));
        assertEquals(0, m.balances().get(3).spentMicroUsd(), "a failed call is not charged");
        Meter none = new Meter(() -> null, null);
        assertEquals(ProtoException.FAILED_PRECONDITION, code(() -> none.check(SpendLane.SPEND_LANE_DAY_JOB)));
    }

    @Test
    void theCompletionIsMeteredToo() {
        Meter m = meter(NOON);
        m.generateCompletionAsService(SpendLane.SPEND_LANE_ABOVE_AND_BEYOND, Llmproxy.GenerateCompletionRequest.getDefaultInstance(),
            r -> Llmproxy.GenerateCompletionResponse.newBuilder().setUsage(Llmproxy.Usage.newBuilder().setCostMicroUsd(600)).build());
        assertEquals(ProtoException.RESOURCE_EXHAUSTED, code(() -> m.check(SpendLane.SPEND_LANE_ABOVE_AND_BEYOND)));
    }
}
