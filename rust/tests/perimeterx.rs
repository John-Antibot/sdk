mod common;

use common::{Mock, Request, keys, reply, serve};
use john_antibot::perimeterx::{self, Answer, RoundInput};

const ROUND: &str = r#"{"context":"next","done":false,"suspended":true,"appId":"PXAPP","userAgent":"UA","session":"s1","headers":{"sec-ch-ua-mobile":"?0"},"cookies":{"_pxvid":"v"},"storage":{"k":"v"},"requests":[{"id":"r1","n":1,"role":"collector","kind":"xhr","method":"POST","url":"https://c.example.net/api/v2/collector","body":"payload=A","atMs":16,"await":true}]}"#;

fn client(m: &Mock) -> perimeterx::Client {
    perimeterx::Client::builder("key")
        .endpoint(&m.url)
        .build()
        .unwrap()
}

fn input() -> RoundInput {
    RoundInput {
        script: "SCRIPT".into(),
        page_url: "https://shop.example.com/".into(),
        script_url: "https://shop.example.com/px/PXAPP/init.js".into(),
        ip: "203.0.113.9".into(),
        accept_language: "en-US".into(),
        ..Default::default()
    }
}

#[tokio::test]
async fn sensor_sends_the_round_to_its_path() {
    let m = serve(|_: &Request, _| reply(200, ROUND)).await;
    let out = client(&m).sensor(input()).await.unwrap();
    assert_eq!(
        (
            out.context.as_str(),
            out.done,
            out.suspended,
            out.app_id.as_str(),
            out.session.as_str()
        ),
        ("next", false, true, "PXAPP", "s1")
    );
    assert_eq!(out.cookies["_pxvid"], "v");
    assert_eq!(out.storage["k"], "v");
    assert_eq!(out.headers["sec-ch-ua-mobile"], "?0");
    let r = &out.requests[0];
    assert_eq!(
        (r.id.as_str(), r.n, r.role.as_str()),
        ("r1", 1, "collector")
    );
    assert_eq!(r.body.as_deref(), Some("payload=A"));
    assert!(r.await_body && r.at_ms == 16);
    let reqs = m.requests();
    assert_eq!(reqs[0].method, "POST");
    assert_eq!(reqs[0].path, "/v1/perimeterx/sensor");
    assert_eq!(reqs[0].header("x-api-key"), Some("key"));
    assert_eq!(
        reqs[0].keys(),
        keys(&["acceptLanguage", "ip", "pageUrl", "script", "scriptUrl"])
    );
}

#[tokio::test]
async fn captcha_has_its_own_path_and_sends_answers_as_given() {
    let m =
        serve(|_: &Request, _| reply(200, r#"{"context":"c1","done":true,"requests":[]}"#)).await;
    let out = client(&m)
        .captcha(RoundInput {
            context: Some("ctx".into()),
            uuid: Some("u1".into()),
            dwell_ms: Some(15_000),
            answers: vec![
                Answer {
                    n: Some(0),
                    status: Some(200),
                    body: r#"{"do":null}"#.into(),
                    content_type: Some("application/json".into()),
                    ..Default::default()
                },
                Answer {
                    n: Some(3),
                    ..Default::default()
                },
                Answer {
                    url: Some("https://c.example.net/main.min.js".into()),
                    body: "JS".into(),
                    ..Default::default()
                },
            ],
            ..input()
        })
        .await
        .unwrap();
    assert!(out.done);
    let reqs = m.requests();
    assert_eq!(reqs[0].path, "/v1/perimeterx/captcha");
    assert_eq!(
        reqs[0].json()["answers"].to_string(),
        r#"[{"body":"{\"do\":null}","contentType":"application/json","n":0,"status":200},{"body":"","n":3},{"body":"JS","url":"https://c.example.net/main.min.js"}]"#
    );
    assert_eq!(reqs[0].json()["uuid"], "u1");
    assert_eq!(reqs[0].json()["dwellMs"], 15_000);
}

#[tokio::test]
async fn the_script_is_named_by_the_context_then_the_hash_then_the_body() {
    let m = serve(|_: &Request, _| reply(200, ROUND)).await;
    let c = client(&m);
    for (context, hash) in [(Some("ctx"), Some("H")), (None, Some("H")), (None, None)] {
        c.sensor(RoundInput {
            context: context.map(Into::into),
            script_hash: hash.map(Into::into),
            ..input()
        })
        .await
        .unwrap();
    }
    let sent: Vec<_> = m
        .requests()
        .iter()
        .map(|r| {
            let b = r.json();
            ["context", "scriptHash", "script"]
                .map(|k| b.get(k).and_then(|v| v.as_str()).map(String::from))
        })
        .collect();
    let some = |v: &str| Some(v.to_string());
    assert_eq!(
        sent,
        vec![
            [some("ctx"), None, None],
            [None, some("H"), None],
            [None, None, some("SCRIPT")]
        ]
    );
}

#[tokio::test]
async fn the_script_is_sent_only_when_asked() {
    for hash in [None, Some("HASH")] {
        let m = serve(|_: &Request, n| match n {
            0 => reply(422, r#"{"error":"script_required"}"#),
            _ => reply(200, ROUND),
        })
        .await;
        let out = client(&m)
            .sensor(RoundInput {
                context: Some("ctx".into()),
                script_hash: hash.map(Into::into),
                ..input()
            })
            .await
            .unwrap();
        assert_eq!(out.context, "next");
        let reqs = m.requests();
        assert_eq!(reqs.len(), 2);
        assert!(!reqs[0].json().contains_key("script") && reqs[0].json()["context"] == "ctx");
        assert!(!reqs[0].json().contains_key("scriptHash"));
        assert_eq!(reqs[1].json()["script"], "SCRIPT");
        assert_eq!(reqs[1].json()["context"], "ctx");
        assert!(!reqs[1].json().contains_key("scriptHash"));
    }
}

#[tokio::test]
async fn script_required_is_asked_once() {
    let m = serve(|_: &Request, _| reply(422, r#"{"error":"script_required"}"#)).await;
    let c = client(&m);
    let err = c.sensor(input()).await.unwrap_err();
    assert!(err.is_script_required());
    assert_eq!(m.requests().len(), 1); // the body already went
    let err = c
        .captcha(RoundInput {
            context: Some("ctx".into()),
            ..input()
        })
        .await
        .unwrap_err();
    assert!(err.is_script_required());
    assert_eq!(m.requests().len(), 3);
}

#[tokio::test]
async fn the_reply_needs_a_context() {
    let m = serve(|_: &Request, _| reply(200, r#"{"done":true,"requests":[]}"#)).await;
    let err = client(&m).sensor(input()).await.unwrap_err();
    assert!(err.to_string().contains("without a context"), "{err}");
}

#[tokio::test]
async fn a_round_without_its_fields_is_refused_before_any_call() {
    let m = serve(|_: &Request, _| reply(200, ROUND)).await;
    let c = client(&m);
    let err = c
        .sensor(RoundInput {
            script: String::new(),
            ..input()
        })
        .await
        .unwrap_err();
    assert!(
        err.to_string().contains("script, script_hash or context"),
        "{err}"
    );
    for broken in [
        RoundInput {
            page_url: String::new(),
            ..input()
        },
        RoundInput {
            script_url: String::new(),
            ..input()
        },
        RoundInput {
            ip: String::new(),
            ..input()
        },
        RoundInput {
            accept_language: String::new(),
            ..input()
        },
    ] {
        let err = c.captcha(broken).await.unwrap_err();
        assert!(
            err.to_string()
                .contains("page_url, script_url, ip and accept_language"),
            "{err}"
        );
    }
    assert!(m.requests().is_empty());
}

#[tokio::test]
async fn errors_are_mapped() {
    for status in [400u16, 402, 403, 429, 501] {
        let m = serve(move |_: &Request, _| reply(status, r#"{"error":"no"}"#)).await;
        let err = client(&m).sensor(input()).await.unwrap_err();
        assert!(err.to_string().contains("no"), "{err}");
        assert!(!err.is_script_required());
        match status {
            400 => assert!(err.is_bad_request()),
            402 => assert!(err.is_insufficient_balance()),
            403 => assert!(err.is_site_not_approved()),
            429 => assert!(err.is_rate_limited()),
            _ => assert!(matches!(err, john_antibot::Error::Api { status: 501, .. })),
        }
    }
}
