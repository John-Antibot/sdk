mod common;

use std::time::Duration;

use common::{Mock, Request, keys, reply, serve};
use john_antibot::threatmetrix::{self, Answer, ProfileInput, SessionInput, TagsInput};

fn client(m: &Mock) -> threatmetrix::Client {
    threatmetrix::Client::builder("key")
        .endpoint(&m.url)
        .build()
        .unwrap()
}

#[tokio::test]
async fn solve_session_submits_and_waits() {
    let m = serve(|r: &Request, _| match (r.method.as_str(), r.path.as_str()) {
        ("POST", "/v1/threatmetrix/session") => reply(202, r#"{"id":"job_1","state":"queued"}"#),
        ("GET", "/v1/threatmetrix/jobs/job_1") => reply(
            200,
            r#"{"id":"job_1","state":"done","result":{"sessionId":"s","cookies":{"t.example.com":{"thx_guid":"g"}},"stats":{"requests":12,"accepted":12}}}"#,
        ),
        _ => reply(404, r#"{"error":"not found"}"#),
    })
    .await;
    let got = client(&m)
        .solve_session(SessionInput {
            page_url: "https://example.com/login".into(),
            proxy: "u:p@8.8.8.8:80".into(),
            timeout: Some(Duration::from_secs(45)),
            ..Default::default()
        })
        .await
        .unwrap();
    assert_eq!((got.session_id.as_str(), got.stats.accepted), ("s", 12));
    assert_eq!(got.cookies["t.example.com"]["thx_guid"], "g");
    let reqs = m.requests();
    assert_eq!(reqs[0].keys(), keys(&["pageUrl", "proxy", "timeoutMs"]));
    assert_eq!(reqs[1].query.as_deref(), Some("wait=25"));
}

#[tokio::test]
async fn a_declined_job_is_an_error() {
    let m = serve(|_: &Request, _| {
        reply(
            202,
            r#"{"id":"job_1","state":"declined","error":"no embed"}"#,
        )
    })
    .await;
    let input = SessionInput {
        page_url: "https://example.com/".into(),
        proxy: "p".into(),
        ..Default::default()
    };
    assert!(
        client(&m)
            .solve_session(input)
            .await
            .unwrap_err()
            .is_declined()
    );
    let empty = client(&m).solve_session(SessionInput::default()).await;
    assert!(empty.is_err());
    assert_eq!(m.requests().len(), 1);
}

#[tokio::test]
async fn profile_sends_the_script_only_when_asked() {
    let m = serve(|_: &Request, n| match n {
        0 => reply(422, r#"{"error":"script_required"}"#),
        _ => reply(
            200,
            r#"{"context":"next","done":true,"requests":[{"method":"GET","url":"https://t.example.com/b","atMs":5,"await":true}]}"#,
        ),
    })
    .await;
    let out = client(&m)
        .profile(ProfileInput {
            script: "SCRIPT".into(),
            context: Some("ctx".into()),
            page_url: "https://example.com/".into(),
            script_url: "https://t.example.com/a.js".into(),
            ip: "203.0.113.9".into(),
            accept_language: "en-US".into(),
            answers: vec![Answer {
                url: "https://t.example.com/c".into(),
                status: Some(200),
                ..Default::default()
            }],
            ..Default::default()
        })
        .await
        .unwrap();
    assert!(out.done && out.requests[0].await_body && out.requests[0].at_ms == 5);
    let reqs = m.requests();
    assert_eq!(
        reqs[0].keys(),
        keys(&[
            "acceptLanguage",
            "answers",
            "context",
            "ip",
            "pageUrl",
            "scriptUrl"
        ])
    );
    assert_eq!(
        reqs[0].json()["answers"].to_string(),
        r#"[{"body":"","status":200,"url":"https://t.example.com/c"}]"#
    );
    assert_eq!(reqs[1].json()["script"], "SCRIPT");
    assert_eq!(reqs[1].json()["context"], "ctx");
}

#[tokio::test]
async fn tags_gives_the_profiler_url() {
    let m = serve(|_: &Request, _| {
        reply(
            200,
            r#"{"url":"https://t.example.com/a.js?x=1","version":5}"#,
        )
    })
    .await;
    let out = client(&m)
        .tags(TagsInput {
            page_url: "https://example.com/".into(),
            host: Some("t.example.com".into()),
            ..Default::default()
        })
        .await
        .unwrap();
    assert_eq!(
        (out.url.as_str(), out.version),
        ("https://t.example.com/a.js?x=1", 5)
    );
    assert_eq!(m.requests()[0].path, "/v1/threatmetrix/tags");
}
