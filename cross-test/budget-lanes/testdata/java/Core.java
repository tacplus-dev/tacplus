// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
// The core of cross-test/budget-lanes' Java service (#1228): it meters its
// llmproxy calls by passing the generated S2S client's method to the generated
// meter. Built, not run.

package com.gitlab.example.dummy.laned;

import java.util.function.Supplier;

import com.gitlab.example.dummy.laned.model.budgetlanes.Meter;
import com.gitlab.example.dummy.laned.model.s2sm.ServiceManager;
import com.gitlab.example.dummy.laned.model.types.services.llmproxy.Llmproxy;
import com.gitlab.example.dummy.laned.model.types.services.laned.LanedOuterClass;

public final class Core {
    private Core() {
    }

    public static Meter meter(Supplier<LanedOuterClass.Config> config) {
        return new Meter(config, new Meter.MemoryLedger());
    }

    /** A session turn on the trace of the inbound request, charged to lane. */
    public static String turn(ServiceManager sm, Meter meter, LanedOuterClass.SpendLane lane, String traceId, String prompt) {
        // The call is made because of the inbound request: it goes on its trace.
        Llmproxy.SessionTurnRequest request = Llmproxy.SessionTurnRequest.newBuilder()
            .setPrompt(prompt)
            .setTraceId(traceId)
            .build();
        return meter.generateSessionTurn(lane, request, sm.getGrpcClients().services().llmProxy()::generateSessionTurn).getText();
    }
}
