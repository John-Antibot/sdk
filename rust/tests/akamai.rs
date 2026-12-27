mod common;

use common::{Mock, keys, reply, serve};
use john_antibot::Error;
use john_antibot::akamai::{self, PayloadResult, SecChallenge, SensorInput};
use serde_json::Value;
use sha2::{Digest, Sha256};

const OK: &str = r#"{"payload":"3;0;1;0;123;x;y","context":"ctx2","headers":{"sec-ch-ua-mobile":"?0"},"session":"sess_1","userAgent":"UA/1"}"#;
const REQUIRED: &str = r#"{"error":"script_required","session":"sess_1"}"#;

fn client(m: &Mock) -> akamai::Client {
    akamai::Client::builder("key")
        .org_key("org")
        .endpoint(format!("{}/", m.url))
        .no_exit_zone() // nothing leaves the test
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

fn sensor() -> SensorInput {
    SensorInput {
        script: "script body".into(),
        page_url: "https://www.example.com/".into(),
        script_url: "https://www.example.com/a/b/c/d".into(),
        ip: "203.0.113.1".into(),
        accept_language: "en-US".into(),
        abck: "abck~-1~".into(),
        bmsz: "bmsz".into(),
        ..Default::default()
    }
}

#[tokio::test]
async fn sensor_sends_the_script_and_reads_the_result() {
    let m = replies(&[(200, OK)]).await;
    let out: PayloadResult = client(&m).generate_sensor(sensor()).await.unwrap();
    let req = m.last();
    assert_eq!(
        (req.method.as_str(), req.path.as_str()),
        ("POST", "/v1/akamai/sensor")
    );
    assert_eq!(
        (req.header("x-api-key"), req.header("x-org-key")),
        (Some("key"), Some("org"))
    );
    assert_eq!(
        req.keys(),
        keys(&[
            "abck",
            "acceptLanguage",
            "bmsz",
            "ip",
            "pageUrl",
            "script",
            "scriptUrl"
        ])
    );
    assert_eq!(
        (
            out.payload.as_str(),
            out.context.as_str(),
            out.session.as_str()
        ),
        ("3;0;1;0;123;x;y", "ctx2", "sess_1")
    );
    assert_eq!(
        (
            out.user_agent.as_str(),
            out.headers["sec-ch-ua-mobile"].as_str()
        ),
        ("UA/1", "?0")
    );
}

/// The fields of each call that name the script.
fn named(m: &Mock) -> Vec<Vec<String>> {
    m.requests()
        .iter()
        .map(|r| {
            let mut k = r.keys();
            k.retain(|k| ["context", "script", "scriptHash"].contains(&k.as_str()));
            k
        })
        .collect()
}

#[tokio::test]
async fn how_a_chain_names_its_script() {
    type Case = (
        Option<&'static str>,
        Option<&'static str>,
        &'static [(u16, &'static str)],
        &'static [&'static [&'static str]],
    );
    let cases: [Case; 5] = [
        (Some("ctx"), None, &[(200, OK)], &[&["context"]]),
        (Some("ctx"), Some("hash"), &[(200, OK)], &[&["context"]]),
        (None, Some("hash"), &[(200, OK)], &[&["scriptHash"]]),
        (
            Some("ctx"),
            None,
            &[(422, REQUIRED), (200, OK)],
            &[&["context"], &["context", "script"]],
        ),
        (
            None,
            Some("hash"),
            &[(422, REQUIRED), (200, OK)],
            &[&["scriptHash"], &["script"]],
        ),
    ];
    for (context, hash, answers, want) in cases {
        let m = replies(answers).await;
        let input = SensorInput {
            context: context.map(Into::into),
            script_hash: hash.map(Into::into),
            ..sensor()
        };
        client(&m).generate_sensor(input).await.unwrap();
        let want: Vec<Vec<String>> = want.iter().map(|w| keys(w)).collect();
        assert_eq!(named(&m), want);
    }
}

#[tokio::test]
async fn script_required_is_retried_once() {
    let no_script = SensorInput {
        script: String::new(),
        context: Some("ctx".into()),
        ..sensor()
    };
    let with_context = SensorInput {
        context: Some("ctx".into()),
        ..sensor()
    };
    for (input, calls) in [(no_script, 1), (with_context.clone(), 2), (sensor(), 1)] {
        let m = replies(&[(422, REQUIRED)]).await;
        let err = client(&m).generate_sensor(input).await.unwrap_err();
        assert!(err.is_script_required(), "{err}");
        assert_eq!(m.count(), calls);
    }
    let m = replies(&[(422, r#"{"error":"something else"}"#)]).await;
    let err = client(&m).generate_sensor(with_context).await.unwrap_err();
    assert!(!err.is_script_required());
    assert_eq!(m.count(), 1);
}

#[tokio::test]
async fn the_other_tasks_send_their_fields() {
    let m = replies(&[(200, OK)]).await;
    let c = client(&m);
    c.generate_sbsd(akamai::SbsdInput {
        script: "s".into(),
        page_url: "https://e/".into(),
        page_html: Some("<html>".into()),
        script_url: "https://e/a".into(),
        user_agent: Some("UA".into()),
        ip: "1.2.3.4".into(),
        accept_language: "en".into(),
        uuid: "u".into(),
        o: "o~1".into(),
        session: Some("sess_1".into()),
        ..Default::default()
    })
    .await
    .unwrap();
    c.generate_telemetry(akamai::TelemetryInput {
        context: Some("c".into()),
        page_url: "https://e/".into(),
        script_url: "https://e/a".into(),
        ip: "1.2.3.4".into(),
        accept_language: "en".into(),
        abck: "a".into(),
        bmsz: "b".into(),
        j: Some("j".into()),
        version: Some("3".into()),
        ..Default::default()
    })
    .await
    .unwrap();
    c.telemetry_params(akamai::TelemetryParamsInput {
        script_hash: Some("h".into()),
        page_url: "https://e/".into(),
        script_url: "https://e/a".into(),
        ..Default::default()
    })
    .await
    .unwrap();
    let sent: Vec<_> = m
        .requests()
        .iter()
        .map(|r| (r.path.clone(), r.keys()))
        .collect();
    let want = [
        (
            "/v1/akamai/sbsd",
            keys(&[
                "acceptLanguage",
                "ip",
                "o",
                "pageHtml",
                "pageUrl",
                "script",
                "scriptUrl",
                "session",
                "userAgent",
                "uuid",
            ]),
        ),
        (
            "/v1/akamai/telemetry",
            keys(&[
                "abck",
                "acceptLanguage",
                "bmsz",
                "context",
                "ip",
                "j",
                "pageUrl",
                "scriptUrl",
                "version",
            ]),
        ),
        (
            "/v1/akamai/telemetry-params",
            keys(&["pageUrl", "scriptHash", "scriptUrl"]),
        ),
    ]
    .map(|(path, k)| (path.to_string(), k));
    assert_eq!(sent, want);
}

#[tokio::test]
async fn pixel_gzips_a_large_script_and_reads_the_post_url() {
    let m = replies(&[(
        200,
        r#"{"payload":"ap=true","postUrl":"https://e/akam/13/pixel_1","headers":{},"session":"s","userAgent":"UA"}"#,
    )])
    .await;
    let out = client(&m)
        .generate_pixel(akamai::PixelInput {
            script: "x".repeat(40 << 10),
            html_var: "1".into(),
            script_url: "https://e/akam/13/1".into(),
            page_url: "https://e/".into(),
            ip: "1.2.3.4".into(),
            accept_language: "en".into(),
            ..Default::default()
        })
        .await
        .unwrap();
    assert_eq!(out.post_url, "https://e/akam/13/pixel_1");
    let req = m.last();
    assert_eq!(req.path, "/v1/akamai/pixel");
    assert_eq!(req.header("content-encoding"), Some("gzip"));
    assert_eq!(
        req.keys(),
        keys(&[
            "acceptLanguage",
            "htmlVar",
            "ip",
            "pageUrl",
            "script",
            "scriptUrl"
        ])
    );
}

#[tokio::test]
async fn incomplete_inputs_are_not_sent_and_refusals_are_told_apart() {
    let m = replies(&[(200, "{}")]).await;
    let c = client(&m);
    let gaps: [fn(&mut SensorInput); 5] = [
        |i| i.script.clear(),
        |i| i.page_url.clear(),
        |i| i.script_url.clear(),
        |i| i.ip.clear(),
        |i| i.abck.clear(),
    ];
    for gap in gaps {
        let mut input = sensor();
        gap(&mut input);
        let err = c.generate_sensor(input).await.unwrap_err();
        assert!(matches!(err, Error::Input(_)), "{err}");
    }
    assert!(c.generate_sbsd(Default::default()).await.is_err());
    assert!(c.generate_telemetry(Default::default()).await.is_err());
    assert!(c.telemetry_params(Default::default()).await.is_err());
    assert!(c.generate_pixel(Default::default()).await.is_err());
    assert_eq!(m.count(), 0);
    let err = c.generate_sensor(sensor()).await.unwrap_err();
    assert!(matches!(err, Error::Decode(_)), "{err}");

    for (status, check) in [
        (402, Error::is_insufficient_balance as fn(&Error) -> bool),
        (400, Error::is_bad_request as fn(&Error) -> bool),
    ] {
        let m = serve(move |_, _| reply(status, r#"{"error":"gateway: nope"}"#)).await;
        let err = client(&m).generate_sensor(sensor()).await.unwrap_err();
        assert!(check(&err), "{status}: {err}");
    }
}

#[test]
fn script_hash_is_the_sha256_of_the_bytes() {
    assert_eq!(
        akamai::script_hash("abc"),
        "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
    );
}

fn vectors() -> Value {
    serde_json::from_str(include_str!("../../akamai/testdata/vectors.json")).unwrap()
}

fn text(v: &Value) -> &str {
    v.as_str().unwrap_or_default()
}

fn number(v: &Value) -> i64 {
    v.as_i64().unwrap()
}

fn list<'a>(v: &'a Value, key: &str) -> &'a Vec<Value> {
    v[key].as_array().unwrap()
}

/// Checks a payload the long way round, apart from the solver.
fn check_payload(payload: &str, c: &SecChallenge, cookie: &str, want: i64) {
    assert!(
        payload.starts_with(&format!(r#"{{"token": "{}", "answers": ["0."#, c.token)),
        "{payload}"
    );
    let parsed: Value = serde_json::from_str(payload).unwrap();
    let answers = list(&parsed, "answers");
    assert_eq!(answers.len() as i64, want);
    let sec = cookie.split('~').next().unwrap();
    for (i, answer) in answers.iter().enumerate() {
        let d = c.difficulty + i as i64;
        let message = format!("{sec}{}{}{d}{}", c.timestamp, c.nonce, text(answer));
        // the digest as one number, eight bytes at a time
        let rem = Sha256::digest(message.as_bytes())
            .chunks(8)
            .fold(0u128, |rem, chunk| {
                let word = u64::from_be_bytes(chunk.try_into().unwrap());
                ((rem << 64) | u128::from(word)) % d as u128
            });
        assert_eq!(rem, 0, "answer {i}");
    }
}

#[test]
fn bodies_of_both_forms_become_steps() {
    let v = vectors();
    let cookie = text(&v["chrome"]["cookie"]);
    for want in list(&v, "challenges") {
        let name = text(&want["name"]);
        let c = akamai::parse_sec_challenge(text(&want["body"])).unwrap();
        assert_eq!(
            (c.provider.as_str(), c.token.as_str(), c.difficulty, c.count),
            (
                text(&want["provider"]),
                text(&want["token"]),
                number(&want["difficulty"]),
                number(&want["count"])
            ),
            "{name}"
        );
        let step = c.solve(cookie).unwrap();
        assert_eq!(
            (
                step.provider.as_str(),
                step.post_path.as_deref().unwrap_or_default(),
                step.verify_path.as_str(),
                step.branding_path.as_deref().unwrap_or_default(),
                step.wait_seconds as i64,
                step.sensors,
            ),
            (
                text(&want["provider"]),
                text(&want["postPath"]),
                text(&want["verifyPath"]),
                text(&want["brandingPath"]),
                number(&want["waitSeconds"]),
                want["sensors"].as_bool().unwrap(),
            ),
            "{name}"
        );
        match number(&want["answers"]) {
            0 => assert_eq!(step.payload, None, "{name}"),
            n => check_payload(&step.payload.unwrap(), &c, cookie, n),
        }
    }
    for body in list(&v, "notChallenges") {
        assert!(akamai::parse_sec_challenge(text(body)).is_err(), "{body}");
    }
}

#[test]
fn a_reply_with_a_new_token_is_another_round() {
    let v = vectors();
    let cookie = text(&v["chrome"]["cookie"]);
    for round in list(&v, "rounds") {
        let name = text(&round["name"]);
        let first = akamai::parse_sec_challenge(text(&round["first"])).unwrap();
        let next = first.next_round(text(&round["reply"]));
        let want = &round["next"];
        assert_eq!(next.is_none(), want.is_null(), "{name}");
        let Some(next) = next else { continue };
        let step = next.solve(cookie).unwrap();
        assert_eq!(
            (
                next.token.as_str(),
                step.provider.as_str(),
                step.post_path.as_deref().unwrap_or_default(),
                step.wait_seconds as i64
            ),
            (
                text(&want["token"]),
                text(&want["provider"]),
                text(&want["postPath"]),
                number(&want["waitSeconds"])
            ),
            "{name}"
        );
        check_payload(
            &step.payload.unwrap(),
            &next,
            cookie,
            number(&want["answers"]),
        );
    }
}

#[test]
fn solve_refuses_bad_input() {
    let v = vectors();
    let cookie = text(&v["chrome"]["cookie"]);
    let c = akamai::parse_sec_challenge(text(&v["challenges"][0]["body"])).unwrap();
    for bad in list(&v, "badCookies") {
        assert!(c.solve(text(bad)).is_err(), "{bad}");
    }
    let changes: [fn(&mut SecChallenge); 6] = [
        |c| c.token.clear(),
        |c| c.nonce.clear(),
        |c| c.timestamp = 0,
        |c| c.difficulty = 1 << 40,
        |c| c.provider.clear(),
        |c| c.provider = "x&y".into(),
    ];
    for change in changes {
        let mut bad = c.clone();
        change(&mut bad);
        assert!(bad.solve(cookie).is_err(), "{bad:?}");
    }
}

#[test]
fn page_parsing_against_the_shared_vectors() {
    let v = vectors();
    for p in list(&v, "pages") {
        let (name, html, url) = (text(&p["name"]), text(&p["html"]), text(&p["pageUrl"]));

        let sensor = akamai::parse_sensor_script(html, url);
        assert_eq!(sensor.is_none(), p["sensor"].is_null(), "{name}");
        if let Some(s) = sensor {
            assert_eq!(
                (s.path.as_str(), s.url.as_str()),
                (text(&p["sensor"]["path"]), text(&p["sensor"]["url"])),
                "{name}"
            );
        }

        let sbsd = akamai::parse_sbsd_script(html, url);
        assert_eq!(sbsd.is_none(), p["sbsd"].is_null(), "{name}");
        if let Some(s) = sbsd {
            let want = &p["sbsd"];
            assert_eq!(
                (
                    s.path.as_str(),
                    s.url.as_str(),
                    s.uuid.as_str(),
                    s.t.as_str()
                ),
                (
                    text(&want["path"]),
                    text(&want["url"]),
                    text(&want["uuid"]),
                    text(&want["t"])
                ),
                "{name}"
            );
        }

        let pixel = akamai::parse_pixel(html, url);
        assert_eq!(pixel.is_none(), p["pixel"].is_null(), "{name}");
        if let Some(r) = pixel {
            let want = &p["pixel"];
            assert_eq!(
                (
                    r.html_var.as_str(),
                    r.script_url.as_str(),
                    r.post_url.as_str()
                ),
                (
                    text(&want["htmlVar"]),
                    text(&want["scriptUrl"]),
                    text(&want["postUrl"])
                ),
                "{name}"
            );
        }
    }
    for p in list(&v, "pixelScripts") {
        let got = akamai::parse_pixel_script_var(text(&p["script"]));
        assert_eq!(got.as_deref(), p["want"].as_str(), "{}", p["name"]);
    }
}
