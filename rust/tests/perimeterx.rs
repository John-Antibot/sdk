mod common;

use common::{Mock, Request, keys, reply, serve};
use john_antibot::perimeterx::{self, Input};

const RESULT: &str = r#"{"task":"sensor","cookies":{"_px3":"earned","_pxvid":"v"},"userAgent":"UA","session":"s1","headers":{"sec-ch-ua-mobile":"?0"},"storage":{"k":"v"}}"#;

fn client(m: &Mock) -> perimeterx::Client {
    perimeterx::Client::builder("key")
        .endpoint(&m.url)
        .build()
        .unwrap()
}

fn input() -> Input {
    Input {
        page_url: "https://shop.example.com/".into(),
        proxy: "http://user:pass@8.8.8.8:1080".into(),
        script_url: Some("https://shop.example.com/px/PXAPP/init.js".into()),
        user_agent: Some("UA".into()),
        session: Some("s1".into()),
        cookies: [("a".to_string(), "b".to_string())].into(),
        ..Default::default()
    }
}

#[tokio::test]
async fn solve_sensor_submits_and_polls() {
    let m = serve(|_: &Request, n| match n {
        0 => reply(202, r#"{"id":"job_1","state":"queued"}"#),
        1 => reply(200, r#"{"id":"job_1","state":"running"}"#),
        _ => reply(
            200,
            &format!(r#"{{"id":"job_1","state":"done","task":"sensor","result":{RESULT}}}"#),
        ),
    })
    .await;
    let out = client(&m).solve_sensor(input()).await.unwrap();
    assert_eq!(out.task, "sensor");
    assert_eq!(out.px3(), Some("earned"));
    assert_eq!(out.user_agent, "UA");
    assert_eq!(out.headers["sec-ch-ua-mobile"], "?0");
    assert_eq!(out.storage["k"], "v");
    let reqs = m.requests();
    assert_eq!(reqs[0].method, "POST");
    assert_eq!(reqs[0].path, "/v1/perimeterx/sensor");
    assert_eq!(reqs[0].header("x-api-key"), Some("key"));
    assert_eq!(
        reqs[0].keys(),
        keys(&[
            "cookies",
            "pageUrl",
            "proxy",
            "scriptUrl",
            "session",
            "userAgent"
        ])
    );
    assert_eq!(reqs[0].json()["cookies"]["a"], "b");
    assert_eq!(reqs[1].path, "/v1/perimeterx/jobs/job_1");
}

#[tokio::test]
async fn captcha_uses_its_route_and_all_fields() {
    let m = serve(|_: &Request, n| match n {
        0 => reply(202, r#"{"id":"job_2","state":"queued"}"#),
        _ => reply(200, r#"{"id":"job_2","state":"done","task":"captcha","result":{"task":"captcha","cookies":{"_px3":"x"},"userAgent":"UA"}}"#),
    })
    .await;
    let out = client(&m)
        .solve_captcha(Input {
            page_url: "https://site/blocked".into(),
            proxy: "8.8.8.8:80".into(),
            script_url: Some("https://site/captcha.js?u=1".into()),
            dwell_ms: Some(15_000),
            timeout: Some(std::time::Duration::from_secs(90)),
            ..Default::default()
        })
        .await
        .unwrap();
    assert_eq!(out.task, "captcha");
    let reqs = m.requests();
    assert_eq!(reqs[0].path, "/v1/perimeterx/captcha");
    assert_eq!(reqs[0].json()["scriptUrl"], "https://site/captcha.js?u=1");
    assert_eq!(reqs[0].json()["dwellMs"], 15_000);
    assert_eq!(reqs[0].json()["timeoutMs"], 90_000);
    assert!(!reqs[0].json().contains_key("acceptLanguage"));
    assert_eq!(reqs[1].query.as_deref(), Some("wait=25"));
}

#[tokio::test]
async fn failed_and_declined_jobs_are_job_errors() {
    for (state, declined) in [("failed", false), ("declined", true)] {
        let m = serve(move |_: &Request, n| {
            if n == 0 {
                reply(202, r#"{"id":"job_3","state":"queued"}"#)
            } else {
                reply(200, &format!(r#"{{"id":"job_3","state":"{state}","error":"the sensor chain ended without _px3","retry":{declined}}}"#))
            }
        })
        .await;
        let err = client(&m).solve_sensor(input()).await.unwrap_err();
        assert!(err.to_string().contains("_px3"), "{err}");
        assert_eq!(err.is_declined(), declined);
    }
}

#[tokio::test]
async fn inputs_are_refused_before_any_call() {
    let m = serve(|_: &Request, _| reply(200, "{}")).await;
    let c = client(&m);
    let err = c
        .solve_sensor(Input {
            proxy: String::new(),
            ..input()
        })
        .await
        .unwrap_err();
    assert!(
        err.to_string().contains("needs page_url and a proxy"),
        "{err}"
    );
    let err = c
        .submit_captcha(Input {
            page_url: String::new(),
            ..input()
        })
        .await
        .unwrap_err();
    assert!(
        err.to_string().contains("needs page_url and a proxy"),
        "{err}"
    );
    assert!(m.requests().is_empty());
}

#[tokio::test]
async fn errors_are_mapped() {
    let m = serve(|_: &Request, _| reply(403, r#"{"error":"site not approved"}"#)).await;
    let err = client(&m).solve_sensor(input()).await.unwrap_err();
    assert!(
        err.is_site_not_approved() && err.to_string().contains("site not approved"),
        "{err}"
    );
}
