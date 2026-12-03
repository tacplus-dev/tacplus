// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

//! The generated meter of cross-test/proto-lanes (#1228), run by
//! cross-test/budget-lanes as an integration test of the model crate.

use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use laned_model::budget_lanes::{lanes, Balance, Lane, Meter};
use laned_model::s2sm::ServiceManager;
use laned_model::types::services::llmproxy::{
    GenerateCompletionRequest, GenerateCompletionResponse, SessionTurnRequest, SessionTurnResponse, Usage,
};
use laned_model::types::services::laned::Config;

/// Noon of 2026-12-02 UTC.
const NOON_MS: u64 = 1_796_212_800_000;

fn at(ms: u64) -> SystemTime {
    UNIX_EPOCH + Duration::from_millis(ms)
}

fn config() -> Option<Arc<Config>> {
    Some(Arc::new(Config {
        day_job_micro_usd_per_day: 1000,
        above_and_beyond_micro_usd_per_day: 500,
        reserve_micro_usd_per_day: 0,
        personal_micro_usd_per_day: 200,
        ..Default::default()
    }))
}

fn meter(clock: Arc<Mutex<u64>>) -> Meter {
    Meter::new(Box::new(config), None).with_clock(move || at(*clock.lock().unwrap()))
}

fn turn(cost: i64) -> Result<tonic::Response<SessionTurnResponse>, tonic::Status> {
    Ok(tonic::Response::new(SessionTurnResponse {
        text: "ok".to_string(),
        usage: Some(Usage { cost_micro_usd: cost, ..Default::default() }),
        ..Default::default()
    }))
}

/// The core meters its llmproxy calls through the generated S2S client. Built,
/// not run.
#[allow(dead_code)]
async fn core_turn(sm: &ServiceManager, meter: &Meter, lane: Lane, trace_id: &str) -> Result<String, tonic::Status> {
    // The call is made because of the inbound request: it goes on its trace.
    let request = SessionTurnRequest { prompt: "hi".to_string(), trace_id: trace_id.to_string(), ..Default::default() };
    let client = sm.s2s().llmproxy().llm_proxy_client();
    let response = meter.generate_session_turn(lane, request, |r| client.generate_session_turn(r)).await?;
    Ok(response.text)
}

#[test]
fn lanes_are_the_enums_values_but_zero() {
    assert_eq!(lanes(), &[Lane::DayJob, Lane::AboveAndBeyond, Lane::Reserve, Lane::Personal]);
}

#[tokio::test]
async fn a_metered_call_is_charged_its_cost_until_the_lane_is_spent() {
    let m = meter(Arc::new(Mutex::new(NOON_MS)));
    let calls = Arc::new(Mutex::new(Vec::<String>::new()));
    for _ in 0..3 {
        let calls = calls.clone();
        let request = SessionTurnRequest { trace_id: "trace-1228".to_string(), ..Default::default() };
        let response = m
            .generate_session_turn(Lane::DayJob, request, |r| async move {
                calls.lock().unwrap().push(r.trace_id.clone());
                turn(400)
            })
            .await
            .expect("under the limit");
        assert_eq!(response.text, "ok");
    }
    assert_eq!(*calls.lock().unwrap(), vec!["trace-1228"; 3], "each call goes with the caller's trace_id");
    let refused = m
        .generate_session_turn(Lane::DayJob, SessionTurnRequest::default(), |_| async { panic!("a refused call was made") })
        .await
        .expect_err("over the limit");
    assert_eq!(refused.code(), tonic::Code::ResourceExhausted);
    m.check(Lane::Personal).expect("another lane has its own limit");
    assert_eq!(
        m.balances().unwrap(),
        vec![
            Balance { lane: Lane::DayJob, limit_micro_usd: 1000, spent_micro_usd: 1200 },
            Balance { lane: Lane::AboveAndBeyond, limit_micro_usd: 500, spent_micro_usd: 0 },
            Balance { lane: Lane::Reserve, limit_micro_usd: 0, spent_micro_usd: 0 },
            Balance { lane: Lane::Personal, limit_micro_usd: 200, spent_micro_usd: 0 },
        ]
    );
    assert_eq!(m.resets_at_millis(), 1_796_256_000_000, "the next UTC midnight");
}

#[test]
fn the_spend_resets_at_utc_midnight() {
    let clock = Arc::new(Mutex::new(NOON_MS));
    let m = meter(clock.clone());
    m.charge(Lane::Personal, 200).unwrap();
    assert_eq!(m.check(Lane::Personal).unwrap_err().code(), tonic::Code::ResourceExhausted);
    *clock.lock().unwrap() = 1_796_256_000_000;
    m.check(Lane::Personal).expect("the next day");
}

#[tokio::test]
async fn refusals() {
    let m = meter(Arc::new(Mutex::new(NOON_MS)));
    let closed = m
        .generate_session_turn(Lane::Reserve, SessionTurnRequest::default(), |_| async { panic!("a closed lane's call was made") })
        .await
        .unwrap_err();
    assert_eq!(closed.code(), tonic::Code::ResourceExhausted);
    assert_eq!(m.check(Lane::Unspecified).unwrap_err().code(), tonic::Code::InvalidArgument);
    assert_eq!(m.charge(Lane::Unspecified, 1).unwrap_err().code(), tonic::Code::InvalidArgument);
    let failed = m
        .generate_session_turn(Lane::Personal, SessionTurnRequest::default(), |_| async { Err(tonic::Status::unavailable("down")) })
        .await
        .unwrap_err();
    assert_eq!(failed.code(), tonic::Code::Unavailable);
    assert_eq!(m.balances().unwrap()[3].spent_micro_usd, 0, "a failed call is not charged");
    let none = Meter::new(Box::new(|| None), None);
    assert_eq!(none.check(Lane::DayJob).unwrap_err().code(), tonic::Code::FailedPrecondition);
}

#[tokio::test]
async fn the_completion_is_metered_too() {
    let m = meter(Arc::new(Mutex::new(NOON_MS)));
    m.generate_completion_as_service(Lane::AboveAndBeyond, GenerateCompletionRequest::default(), |_| async {
        Ok(tonic::Response::new(GenerateCompletionResponse {
            usage: Some(Usage { cost_micro_usd: 600, ..Default::default() }),
            ..Default::default()
        }))
    })
    .await
    .unwrap();
    assert_eq!(m.check(Lane::AboveAndBeyond).unwrap_err().code(), tonic::Code::ResourceExhausted);
}
