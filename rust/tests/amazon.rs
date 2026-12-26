mod common;

use std::time::{Duration, UNIX_EPOCH};

use base64::Engine as _;
use common::{Mock, keys, reply, serve};
use john_antibot::Error;
use john_antibot::amazon::{self, Cmc, Field, Goku, MetadataInput, RxcInput, Scripts, WafInput};
use serde_json::{Value, json};

const METADATA: &str = r#"{"metadata1":"ECdITeCs:abc","waitMs":4120,"session":"acct-17","headers":{"sec-ch-ua-mobile":"?0"}}"#;
const WAF: &str = r#"{"path":"mp_verify","contentType":"multipart/form-data; boundary=x","body":"LS14DQo=","waitMs":900,"session":"acct-17","headers":{"dpr":"2"}}"#;
const REQUIRED: &str = r#"{"error":"script_required","session":"acct-17"}"#;

fn client(m: &Mock) -> amazon::Client {
    amazon::Client::builder("key")
        .org_key("org")
        .endpoint(format!("{}/", m.url))
        .build()
        .unwrap()
}

/// Answers the calls in turn (the last reply repeats).
async fn replies(all: &'static [(u16, &'static str)]) -> Mock {
    serve(move |_, n| {
        let (status, body) = all[n.min(all.len() - 1)];
        reply(status, body)
    })
    .await
}

fn metadata() -> MetadataInput {
    MetadataInput {
        script: "fwcim".into(),
        page_url: "https://www.example.com/ap/signin".into(),
        ..Default::default()
    }
}

fn waf() -> WafInput {
    WafInput {
        page_url: "https://www.example.com/".into(),
        script: "challenge".into(),
        goku: Goku {
            key: "k".into(),
            iv: "i".into(),
            context: "c".into(),
        },
        inputs: r#"{"challenge":{"input":"x","region":"us-east-1"},"difficulty":1}"#.into(),
        ..Default::default()
    }
}

#[tokio::test]
async fn metadata_sends_the_page_and_reads_the_result() {
    let m = replies(&[(200, METADATA)]).await;
    let out = client(&m)
        .metadata(MetadataInput {
            session: Some("acct-17".into()),
            user_agent: Some("UA".into()),
            timezone: Some("America/Los_Angeles".into()),
            referrer: Some("https://www.example.com/".into()),
            scripts: Scripts {
                urls: vec!["https://m.example.com/a.js".into()],
                inline_hashes: vec![-314038750],
            },
            fields: vec![
                Field {
                    id: "ap_email_login".into(),
                    length: 16,
                    checksum: Some("616DF5A1".into()),
                    ..Default::default()
                },
                Field {
                    id: "ap_otp_code".into(),
                    input_type: Some("tel".into()),
                    length: 6,
                    ..Default::default()
                },
                Field {
                    id: "auth-credential-autofill-hint".into(),
                    ..Default::default()
                },
            ],
            loaded_at: Some(UNIX_EPOCH + Duration::from_millis(1798257113880)),
            ..metadata()
        })
        .await
        .unwrap();
    let req = m.last();
    assert_eq!(
        (req.method.as_str(), req.path.as_str()),
        ("POST", "/v1/amazon/metadata")
    );
    assert_eq!(
        (req.header("x-api-key"), req.header("x-org-key")),
        (Some("key"), Some("org"))
    );
    assert_eq!(
        req.keys(),
        keys(&[
            "fields",
            "loadedAt",
            "pageUrl",
            "referrer",
            "script",
            "scripts",
            "session",
            "timezone",
            "userAgent"
        ])
    );
    assert_eq!(
        Value::from(req.json()),
        json!({
            "session": "acct-17", "userAgent": "UA", "timezone": "America/Los_Angeles",
            "pageUrl": "https://www.example.com/ap/signin", "referrer": "https://www.example.com/", "script": "fwcim",
            "scripts": {"urls": ["https://m.example.com/a.js"], "inlineHashes": [-314038750]},
            "fields": [
                {"id": "ap_email_login", "length": 16, "checksum": "616DF5A1"},
                {"id": "ap_otp_code", "type": "tel", "length": 6},
                {"id": "auth-credential-autofill-hint", "length": 0},
            ],
            "loadedAt": 1798257113880u64,
        })
    );
    assert_eq!(
        (out.metadata1.as_str(), out.wait_ms, out.session.as_str()),
        ("ECdITeCs:abc", 4120, "acct-17")
    );
    assert_eq!(out.headers["sec-ch-ua-mobile"], "?0");
}

#[tokio::test]
async fn metadata_sends_empty_lists_when_there_is_nothing() {
    let m = replies(&[(200, METADATA)]).await;
    client(&m).metadata(metadata()).await.unwrap();
    let body = m.last().json();
    assert_eq!(
        m.last().keys(),
        keys(&["fields", "pageUrl", "script", "scripts"])
    );
    assert_eq!(body["scripts"], json!({"urls": [], "inlineHashes": []}));
    assert_eq!(body["fields"], json!([]));
}

#[tokio::test]
async fn waf_sends_the_challenge_and_decodes_the_body_to_post() {
    let m = replies(&[(200, WAF)]).await;
    let out = client(&m).waf(waf()).await.unwrap();
    let req = m.last();
    assert_eq!(req.path, "/v1/amazon/waf");
    assert_eq!(req.keys(), keys(&["goku", "inputs", "pageUrl", "script"]));
    assert_eq!(
        req.json()["goku"],
        json!({"key": "k", "iv": "i", "context": "c"})
    );
    assert_eq!(req.json()["inputs"]["challenge"]["region"], "us-east-1");
    assert_eq!(out.body, b"--x\r\n");
    assert_eq!(
        (out.path.as_str(), out.wait_ms, out.headers["dpr"].as_str()),
        ("mp_verify", 900, "2")
    );
    assert_eq!(out.content_type, "multipart/form-data; boundary=x");
}

#[tokio::test]
async fn rxc_sends_the_page_and_reads_where_to_go() {
    let m = replies(&[(
        200,
        r#"{"url":"https://www.example.com/next?__rxc=a","waitMs":300,"session":"acct-17"}"#,
    )])
    .await;
    let rxc = |page_url: &str, script: &str| RxcInput {
        session: Some("acct-17".into()),
        user_agent: Some("UA".into()),
        page_url: page_url.into(),
        script: script.into(),
        ..Default::default()
    };
    let out = client(&m)
        .rxc(rxc("https://www.example.com/nojavascript", "rx"))
        .await
        .unwrap();
    assert_eq!(m.last().path, "/v1/amazon/rxc");
    assert_eq!(
        m.last().keys(),
        keys(&["pageUrl", "script", "session", "userAgent"])
    );
    assert_eq!(
        (out.url.as_str(), out.wait_ms, out.session.as_str()),
        ("https://www.example.com/next?__rxc=a", 300, "acct-17")
    );
    for input in [rxc("", "rx"), rxc("https://e/", "")] {
        assert!(matches!(client(&m).rxc(input).await, Err(Error::Input(_))));
    }
    assert_eq!(m.count(), 1);
    // A page that runs the check itself sends its key and zone, and gets its cookie's value.
    let m = replies(&[(200, r#"{"value":"AAB","waitMs":1200,"session":"acct-17"}"#)]).await;
    let cookie = client(&m)
        .rxc(RxcInput {
            timezone: Some("America/Los_Angeles".into()),
            ip: Some("203.0.113.1".into()),
            key: Some("9f3a01c2".into()),
            ..rxc("https://www.example.com/ax/claim", "rx")
        })
        .await
        .unwrap();
    assert_eq!(
        m.last().keys(),
        keys(&[
            "ip",
            "key",
            "pageUrl",
            "script",
            "session",
            "timezone",
            "userAgent"
        ])
    );
    assert_eq!(m.last().json()["key"], "9f3a01c2");
    assert_eq!(
        (cookie.value.as_str(), cookie.url.as_str(), cookie.wait_ms),
        ("AAB", "", 1200)
    );
    let m = replies(&[(422, r#"{"error":"script_unsupported"}"#)]).await;
    let err = client(&m).rxc(rxc("https://e/", "rx")).await.unwrap_err();
    assert!(err.is_script_unsupported() && !err.is_script_required());
    let m = replies(&[(200, r#"{"waitMs":1}"#)]).await;
    assert!(matches!(
        client(&m).rxc(rxc("https://e/", "rx")).await,
        Err(Error::Decode(_))
    ));
}

#[tokio::test]
async fn rxc_with_cmc_keeps_the_request_id_and_the_held_cmc_here() {
    let engine = base64::engine::general_purpose::STANDARD;
    let rid = "ABCDEFGHIJ0123456789";
    let blank = engine.encode(format!("time1|{}|rest", "\0".repeat(20)));
    let reply = format!(r#"{{"value":"AAB","cmc":"{blank}","waitMs":4000,"session":"s"}}"#);
    let m = serve(move |_, _| common::reply(200, &reply)).await;
    let input = |cmc: Cmc| RxcInput {
        page_url: "https://e/".into(),
        script: "rx".into(),
        cmc: Some(cmc),
        ..Default::default()
    };
    let page = Cmc {
        key: "9f3a01c2".into(),
        request_id: rid.into(),
        page_type: "Detail".into(),
        open_ms: 4000,
        previous: "held".into(),
    };
    let out = client(&m).rxc(input(page.clone())).await.unwrap();
    assert_eq!(
        m.last().json()["cmc"],
        json!({"key": "9f3a01c2", "pageType": "Detail", "openMs": 4000, "had": true})
    );
    assert_eq!(out.cmc, engine.encode(format!("time1|{rid}|rest")));
    // The order list sets no rxc, and a page left at once keeps the cmc held.
    let m = replies(&[(200, r#"{"noValue":true,"waitMs":900,"session":"s"}"#)]).await;
    let out = client(&m)
        .rxc(input(Cmc {
            page_type: String::new(),
            open_ms: 0,
            ..page.clone()
        }))
        .await
        .unwrap();
    assert_eq!((out.cmc.as_str(), out.no_value), ("held", true));
    assert_eq!(
        m.last().json()["cmc"],
        json!({"key": "9f3a01c2", "had": true})
    );
    let short = Cmc {
        request_id: "short".into(),
        ..page
    };
    assert!(matches!(
        client(&m).rxc(input(short)).await,
        Err(Error::Input(_))
    ));
    assert_eq!(m.count(), 1);
}

fn named(m: &Mock) -> Vec<String> {
    m.requests()
        .iter()
        .map(|r| {
            let body = r.json();
            ["script", "scriptHash"]
                .into_iter()
                .filter(|k| body.contains_key(*k))
                .collect::<Vec<_>>()
                .join("+")
        })
        .collect()
}

#[tokio::test]
async fn a_script_is_sent_once_and_again_when_the_api_asks() {
    let m = replies(&[
        (200, METADATA),
        (200, METADATA),
        (422, REQUIRED),
        (200, METADATA),
    ])
    .await;
    // (a clone knows what its original sent)
    let first = client(&m);
    let second = first.clone();
    first.metadata(metadata()).await.unwrap();
    second.metadata(metadata()).await.unwrap();
    first.metadata(metadata()).await.unwrap();
    assert_eq!(named(&m), ["script", "scriptHash", "scriptHash", "script"]);
    assert_eq!(
        m.requests()[1].json()["scriptHash"],
        amazon::script_hash("fwcim")
    );
}

#[tokio::test]
async fn script_required_is_retried_once_and_only_with_a_script_to_send() {
    let hashed = |script: &str| WafInput {
        script: script.into(),
        script_hash: Some("ab".into()),
        ..waf()
    };
    let m = replies(&[(422, REQUIRED), (200, WAF)]).await;
    client(&m).waf(hashed("challenge")).await.unwrap();
    assert_eq!(named(&m), ["scriptHash", "script"]);
    for (input, sent) in [
        (hashed(""), vec!["scriptHash"]),
        (hashed("challenge"), vec!["scriptHash", "script"]),
        (waf(), vec!["script"]),
    ] {
        let m = replies(&[(422, REQUIRED)]).await;
        let err = client(&m).waf(input).await.unwrap_err();
        assert!(err.is_script_required());
        assert_eq!(named(&m), sent);
    }
}

#[tokio::test]
async fn a_large_script_is_compressed() {
    let m = replies(&[(200, WAF)]).await;
    client(&m)
        .waf(WafInput {
            script: "x".repeat(40 << 10),
            ..waf()
        })
        .await
        .unwrap();
    assert_eq!(m.last().header("content-encoding"), Some("gzip"));
}

#[tokio::test]
async fn missing_inputs_are_refused_before_the_call() {
    let m = replies(&[(200, METADATA)]).await;
    let c = client(&m);
    for input in [
        MetadataInput {
            page_url: String::new(),
            ..metadata()
        },
        MetadataInput {
            script: String::new(),
            ..metadata()
        },
    ] {
        assert!(matches!(c.metadata(input).await, Err(Error::Input(_))));
    }
    for input in [
        WafInput {
            page_url: String::new(),
            ..waf()
        },
        WafInput {
            script: String::new(),
            ..waf()
        },
        WafInput {
            goku: Goku::default(),
            ..waf()
        },
        WafInput {
            inputs: String::new(),
            ..waf()
        },
        WafInput {
            inputs: "not JSON".into(),
            ..waf()
        },
    ] {
        assert!(matches!(c.waf(input).await, Err(Error::Input(_))));
    }
    assert_eq!(m.count(), 0);
}

#[tokio::test]
async fn refusals() {
    for (status, is) in [
        (400, Error::is_bad_request as fn(&Error) -> bool),
        (402, Error::is_insufficient_balance),
        (403, Error::is_site_not_approved),
        (429, Error::is_rate_limited),
    ] {
        let m = serve(move |_, _| reply(status, r#"{"error":"no"}"#)).await;
        let err = client(&m).metadata(metadata()).await.unwrap_err();
        assert!(is(&err), "{status}: {err}");
        assert_eq!(err.to_string(), format!("HTTP {status}: no"));
    }
    let m = replies(&[(422, r#"{"error":"challenge_unsupported"}"#)]).await;
    let err = client(&m).waf(waf()).await.unwrap_err();
    assert!(err.is_challenge_unsupported() && !err.is_script_required());
    let m = replies(&[(200, "{}")]).await;
    assert!(matches!(
        client(&m).metadata(metadata()).await,
        Err(Error::Decode(_))
    ));
    assert!(matches!(client(&m).waf(waf()).await, Err(Error::Decode(_))));
}
