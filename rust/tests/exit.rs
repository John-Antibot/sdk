//! The exit-zone lookup: resolved through the caller's own request function, once per exit, followed on rotation, optional.

mod common;

use std::collections::HashMap;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use common::{reply, serve};
use john_antibot::datadome::{
    self, EXIT_LOOKUP_TIMEOUT, Event, Exit, GetReply, SessionOptions, TagsInput, lookup_exit,
    public_address, usable_zone,
};
use serde_json::{Value, json};

const OWN_WHO: &str = "https://ipwho.is/";
const OWN_GEO: &str = "https://get.geojs.io/v1/ip/geo.json";
const OWN_INFO: &str = "https://ipinfo.io/json";

fn who(ip: &str, zone: &str) -> String {
    json!({"ip": ip, "success": true, "timezone": {"id": zone}}).to_string()
}

fn plain(ip: &str, zone: &str) -> String {
    json!({"ip": ip, "timezone": zone}).to_string()
}

/// A fake network behind a request function: each URL answers what the test says; every request is kept.
#[derive(Clone, Default)]
struct Net(Arc<Mutex<NetInner>>);

#[derive(Default)]
struct NetInner {
    answers: HashMap<String, String>, // url -> body; a missing one is a 500
    asked: Vec<String>,
    timeouts: Vec<Duration>,
}

impl Net {
    fn new(answers: &[(&str, String)]) -> Self {
        let net = Net::default();
        for (url, body) in answers {
            net.0
                .lock()
                .unwrap()
                .answers
                .insert((*url).to_string(), body.clone());
        }
        net
    }

    fn set(&self, url: &str, body: &str) {
        self.0
            .lock()
            .unwrap()
            .answers
            .insert(url.to_string(), body.to_string());
    }

    fn clear(&self) {
        self.0.lock().unwrap().answers.clear();
    }

    fn asked(&self) -> Vec<String> {
        self.0.lock().unwrap().asked.clone()
    }

    /// The request function the lookup takes.
    fn getter(
        &self,
    ) -> impl FnMut(String, Duration) -> std::future::Ready<Result<GetReply, String>> + use<> {
        let net = self.clone();
        move |url, timeout| {
            let mut n = net.0.lock().unwrap();
            n.asked.push(url.clone());
            n.timeouts.push(timeout);
            std::future::ready(match n.answers.get(&url) {
                Some(body) if body == "RESET" => Err("connection reset".to_string()),
                Some(body) => Ok(GetReply {
                    status: 200,
                    body: body.clone().into_bytes(),
                }),
                None => Ok(GetReply {
                    status: 500,
                    body: b"down".to_vec(),
                }),
            })
        }
    }
}

fn client(url: &str) -> datadome::Client {
    datadome::Client::builder("key")
        .endpoint(url)
        .build()
        .unwrap()
}

async fn tags_wire(
    session: &mut datadome::Session,
    m: &common::Mock,
) -> serde_json::Map<String, Value> {
    session
        .generate_tags(TagsInput {
            event: Event::Ch,
            cookie: "c".into(),
            site_key: "k".into(),
            referer: Some("https://www.seatgeek.com/".into()),
            ..Default::default()
        })
        .await
        .unwrap();
    m.last().json()
}

async fn service() -> common::Mock {
    serve(|_, _| {
        reply(
            200,
            &json!({"payload": "jspl=x", "session": "s1", "userAgent": "UA"}).to_string(),
        )
    })
    .await
}

#[tokio::test]
async fn one_request_gives_the_address_and_the_zone() {
    let m = service().await;
    let net = Net::new(&[(OWN_WHO, who("81.2.69.142", "Europe/London"))]);
    let mut s = client(&m.url).session(SessionOptions::default());
    let w = tags_wire(&mut s, &m).await;
    assert!(!w.contains_key("timezone") && !w.contains_key("ip"));
    s.resolve_exit(net.getter(), Some("t1")).await;
    let w = tags_wire(&mut s, &m).await;
    assert_eq!(
        (&w["timezone"], &w["ip"]),
        (&json!("Europe/London"), &json!("81.2.69.142"))
    );
    s.resolve_exit(net.getter(), Some("t1")).await;
    assert_eq!(net.asked(), vec![OWN_WHO]); // once per exit
    assert_eq!(net.0.lock().unwrap().timeouts, vec![EXIT_LOOKUP_TIMEOUT]);
    assert_eq!(EXIT_LOOKUP_TIMEOUT, Duration::from_secs(3));
}

#[tokio::test]
async fn services_are_asked_in_order_and_a_failure_falls_through() {
    let m = service().await;
    let net = Net::new(&[
        (OWN_WHO, json!({"success": false}).to_string()),
        (OWN_GEO, "RESET".into()),
        (OWN_INFO, plain("81.2.69.142", "Europe/London")),
    ]);
    let mut s = client(&m.url).session(SessionOptions::default());
    s.resolve_exit(net.getter(), None).await;
    assert_eq!(net.asked(), vec![OWN_WHO, OWN_GEO, OWN_INFO]);
    assert_eq!(tags_wire(&mut s, &m).await["timezone"], "Europe/London");
}

#[tokio::test]
async fn an_explicit_timezone_wins_and_nothing_is_looked_up() {
    let m = service().await;
    let net = Net::new(&[(OWN_WHO, who("81.2.69.142", "Europe/London"))]);
    let mut s = client(&m.url).session(SessionOptions {
        timezone: Some("Asia/Tokyo".into()),
        ip: Some("81.2.69.142".into()),
        ..Default::default()
    });
    s.resolve_exit(net.getter(), Some("t1")).await;
    let w = tags_wire(&mut s, &m).await;
    assert!(net.asked().is_empty());
    // both go out: the service uses the timezone and skips its own lookup
    assert_eq!(
        (&w["timezone"], &w["ip"]),
        (&json!("Asia/Tokyo"), &json!("81.2.69.142"))
    );
}

#[tokio::test]
async fn the_session_ip_is_looked_up_by_address_and_cached_per_address() {
    let m = service().await;
    let net = Net::new(&[(
        "https://ipwho.is/81.2.69.142",
        who("81.2.69.142", "Europe/London"),
    )]);
    let c = client(&m.url);
    let opts = || SessionOptions {
        ip: Some("81.2.69.142".into()),
        ..Default::default()
    };
    let mut a = c.session(opts());
    a.resolve_exit(net.getter(), Some("ta")).await;
    assert_eq!(net.asked(), vec!["https://ipwho.is/81.2.69.142"]);
    assert_eq!(tags_wire(&mut a, &m).await["timezone"], "Europe/London");
    let mut b = c.session(opts());
    b.resolve_exit(net.getter(), Some("tb")).await;
    assert_eq!(net.asked().len(), 1); // per-address cache
    assert_eq!(tags_wire(&mut b, &m).await["timezone"], "Europe/London");
}

#[tokio::test]
async fn the_zone_follows_the_address() {
    let m = service().await;
    let net = Net::new(&[
        (
            "https://ipwho.is/81.2.69.142",
            who("81.2.69.142", "Europe/London"),
        ),
        (
            "https://ipwho.is/87.2.3.4",
            who("87.2.3.4", "America/New_York"),
        ),
    ]);
    let mut s = client(&m.url).session(SessionOptions {
        ip: Some("81.2.69.142".into()),
        ..Default::default()
    });
    s.resolve_exit(net.getter(), None).await;
    assert_eq!(tags_wire(&mut s, &m).await["timezone"], "Europe/London");
    // moved, not resolved yet: the old zone is not sent for the new address
    s.set_ip(Some("87.2.3.4".into()));
    let w = tags_wire(&mut s, &m).await;
    assert!(!w.contains_key("timezone"));
    assert_eq!(w["ip"], "87.2.3.4");
    s.resolve_exit(net.getter(), None).await;
    let w = tags_wire(&mut s, &m).await;
    assert_eq!(
        (&w["timezone"], &w["ip"]),
        (&json!("America/New_York"), &json!("87.2.3.4"))
    );
    // an address no service places: no zone, and the address goes for the service to place
    s.set_ip(Some("9.9.9.9".into()));
    s.resolve_exit(net.getter(), None).await;
    let w = tags_wire(&mut s, &m).await;
    assert!(!w.contains_key("timezone"));
    assert_eq!(w["ip"], "9.9.9.9");
}

#[tokio::test]
async fn exit_changed_and_a_new_key_ask_again_and_a_failure_keeps_no_old_zone() {
    let m = service().await;
    let net = Net::new(&[(OWN_WHO, who("81.2.69.142", "Europe/London"))]);
    let mut s = client(&m.url).session(SessionOptions::default());
    s.resolve_exit(net.getter(), Some("t1")).await;
    net.set(OWN_WHO, &who("87.2.3.4", "America/New_York"));
    s.resolve_exit(net.getter(), Some("t2")).await; // another transport
    assert_eq!(net.asked().len(), 2);
    let w = tags_wire(&mut s, &m).await;
    assert_eq!(
        (&w["timezone"], &w["ip"]),
        (&json!("America/New_York"), &json!("87.2.3.4"))
    );
    s.exit_changed();
    let w = tags_wire(&mut s, &m).await;
    assert!(!w.contains_key("timezone") && !w.contains_key("ip"));
    net.clear();
    s.resolve_exit(net.getter(), Some("t2")).await;
    assert_eq!(net.asked().len(), 5); // the three services
    let w = tags_wire(&mut s, &m).await;
    assert!(!w.contains_key("timezone") && !w.contains_key("ip")); // not New York
    s.resolve_exit(net.getter(), Some("t2")).await;
    assert_eq!(net.asked().len(), 5); // a failed exit is not asked again on every call
}

#[tokio::test]
async fn private_and_unparseable_ips_are_neither_looked_up_nor_sent() {
    let m = service().await;
    for ip in [
        "10.1.2.3",
        "127.0.0.1",
        "::1",
        "fe80::2",
        "100.64.9.9",
        "224.0.0.1",
        "0.0.0.0",
        "240.0.0.1",
        "garbage",
    ] {
        let net = Net::default();
        let mut s = client(&m.url).session(SessionOptions {
            ip: Some(ip.into()),
            ..Default::default()
        });
        s.resolve_exit(net.getter(), None).await;
        let w = tags_wire(&mut s, &m).await;
        assert!(net.asked().is_empty(), "{ip}");
        assert!(!w.contains_key("ip") && !w.contains_key("timezone"), "{ip}");
    }
}

#[tokio::test]
async fn the_lookup_refuses_what_it_cannot_trust() {
    // an answer about another address, a name that is not a zone, and an own-address answer without a public address
    let net = Net::new(&[
        (
            "https://ipwho.is/81.2.69.142",
            who("8.8.8.8", "America/Chicago"),
        ),
        (
            "https://get.geojs.io/v1/ip/geo/81.2.69.142.json",
            plain("81.2.69.142", "Mars Olympus"),
        ),
        (
            "https://ipinfo.io/81.2.69.142/json",
            plain("81.2.69.142", ""),
        ),
    ]);
    assert_eq!(
        lookup_exit(net.getter(), Some("81.2.69.142")).await,
        Exit {
            ip: Some("81.2.69.142".into()),
            zone: None
        }
    );
    let net = Net::new(&[
        (OWN_WHO, who("10.0.0.1", "Europe/London")),
        (OWN_GEO, plain("127.0.0.1", "Europe/London")),
        (OWN_INFO, plain("", "Europe/London")),
    ]);
    assert_eq!(lookup_exit(net.getter(), None).await, Exit::default());
    let net = Net::new(&[
        (OWN_WHO, who("81.2.69.142", "Mars Olympus")),
        (OWN_GEO, plain("81.2.69.142", "")),
    ]);
    assert_eq!(
        lookup_exit(net.getter(), None).await,
        Exit {
            ip: Some("81.2.69.142".into()),
            zone: None
        } // the address is learned on the way
    );
    let net = Net::new(&[
        (OWN_WHO, "not json".into()),
        (OWN_GEO, "[1,2]".into()),
        (OWN_INFO, plain("81.2.69.142", "Europe/Paris")),
    ]);
    assert_eq!(
        lookup_exit(net.getter(), None).await,
        Exit {
            ip: Some("81.2.69.142".into()),
            zone: Some("Europe/Paris".into())
        }
    );
}

#[test]
fn addresses_and_zones() {
    assert_eq!(
        public_address("81.2.69.142").as_deref(),
        Some("81.2.69.142")
    );
    assert_eq!(
        public_address(" ::ffff:81.2.69.142 ").as_deref(),
        Some("81.2.69.142")
    );
    assert_eq!(
        public_address("[2001:4860:4860::8888]").as_deref(),
        Some("2001:4860:4860::8888")
    );
    for bad in [
        "fe80::1%en0",
        "",
        "fc00::1",
        "ff02::1",
        "::",
        "::ffff:10.0.0.1",
        "172.16.0.1",
        "1.2.3",
        "256.1.1.1",
        "example.com",
    ] {
        assert_eq!(public_address(bad), None, "{bad}");
    }
    assert_eq!(public_address("172.32.0.1").as_deref(), Some("172.32.0.1"));
    assert!(
        usable_zone("Europe/London")
            && usable_zone("America/Argentina/Buenos_Aires")
            && usable_zone("UTC")
    );
    for bad in [
        "",
        "Local",
        "Mars Olympus",
        "+01:00",
        "../etc/passwd",
        "a/b/c/d",
        "/Europe/London",
    ] {
        assert!(!usable_zone(bad), "{bad}");
    }
}
