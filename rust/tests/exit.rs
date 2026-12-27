//! The exit-zone lookup: resolved through the caller's own request function, once per exit, followed on rotation, optional.

mod common;

use std::collections::HashMap;
use std::sync::atomic::{AtomicU32, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use common::{reply, serve};
use john_antibot::datadome::{
    self, EXIT_LOOKUP_TIMEOUT, Event, Exit, GetReply, SessionOptions, TagsInput, lookup_exit,
    public_address, usable_zone,
};
use serde_json::{Value, json};

/// A public address no other test of this process has used: the zone of an address is remembered for the whole process, and tests
/// run side by side, so a test that needs a first lookup takes one nobody asked about yet.
fn fresh_ip() -> String {
    static NEXT: AtomicU32 = AtomicU32::new(1);
    let n = NEXT.fetch_add(1, Ordering::SeqCst);
    format!("93.{}.{}.{}", n >> 16 & 255, n >> 8 & 255, n & 255)
}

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
    let net = Net::new(&[(OWN_GEO, plain("81.2.69.142", "Europe/London"))]);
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
    assert_eq!(net.asked(), vec![OWN_GEO]); // once per exit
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
    assert_eq!(net.asked(), vec![OWN_GEO, OWN_WHO, OWN_INFO]);
    assert_eq!(tags_wire(&mut s, &m).await["timezone"], "Europe/London");
}

#[tokio::test]
async fn an_explicit_timezone_wins_and_nothing_is_looked_up() {
    let m = service().await;
    let net = Net::new(&[(OWN_GEO, plain("81.2.69.142", "Europe/London"))]);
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
    let ip = fresh_ip();
    let net = Net::new(&[(
        &format!("https://get.geojs.io/v1/ip/geo/{ip}.json"),
        plain(&ip, "Europe/London"),
    )]);
    let c = client(&m.url);
    let opts = || SessionOptions {
        ip: Some(ip.clone()),
        ..Default::default()
    };
    let mut a = c.session(opts());
    a.resolve_exit(net.getter(), Some("ta")).await;
    assert_eq!(
        net.asked(),
        vec![format!("https://get.geojs.io/v1/ip/geo/{ip}.json")]
    );
    assert_eq!(tags_wire(&mut a, &m).await["timezone"], "Europe/London");
    let mut b = c.session(opts());
    b.resolve_exit(net.getter(), Some("tb")).await;
    assert_eq!(net.asked().len(), 1); // per-address cache
    assert_eq!(tags_wire(&mut b, &m).await["timezone"], "Europe/London");
}

#[tokio::test]
async fn the_zone_follows_the_address() {
    let m = service().await;
    let (london, new_york, nowhere) = (fresh_ip(), fresh_ip(), fresh_ip());
    let net = Net::new(&[
        (
            &format!("https://get.geojs.io/v1/ip/geo/{london}.json"),
            plain(&london, "Europe/London"),
        ),
        (
            &format!("https://get.geojs.io/v1/ip/geo/{new_york}.json"),
            plain(&new_york, "America/New_York"),
        ),
    ]);
    let mut s = client(&m.url).session(SessionOptions {
        ip: Some(london.clone()),
        ..Default::default()
    });
    s.resolve_exit(net.getter(), None).await;
    assert_eq!(tags_wire(&mut s, &m).await["timezone"], "Europe/London");
    // moved, not resolved yet: the old zone is not sent for the new address
    s.set_ip(Some(new_york.clone()));
    let w = tags_wire(&mut s, &m).await;
    assert!(!w.contains_key("timezone"));
    assert_eq!(w["ip"], json!(new_york));
    s.resolve_exit(net.getter(), None).await;
    let w = tags_wire(&mut s, &m).await;
    assert_eq!(
        (&w["timezone"], &w["ip"]),
        (&json!("America/New_York"), &json!(new_york))
    );
    // an address no service places: no zone, and the address goes for the service to place
    s.set_ip(Some(nowhere.clone()));
    s.resolve_exit(net.getter(), None).await;
    let w = tags_wire(&mut s, &m).await;
    assert!(!w.contains_key("timezone"));
    assert_eq!(w["ip"], json!(nowhere));
}

#[tokio::test]
async fn exit_changed_and_a_new_key_ask_again_and_a_failure_keeps_no_old_zone() {
    let m = service().await;
    let net = Net::new(&[(OWN_GEO, plain("81.2.69.142", "Europe/London"))]);
    let mut s = client(&m.url).session(SessionOptions::default());
    s.resolve_exit(net.getter(), Some("t1")).await;
    net.set(OWN_GEO, &plain("87.2.3.4", "America/New_York"));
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
    assert!(!usable_zone(&format!("Europe/{}", "L".repeat(100)))); // no IANA name is that long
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

// ---- the memory of placed addresses is one per process

#[tokio::test]
async fn clients_and_transports_share_one_memory_and_the_address_is_the_key() {
    let m = service().await;
    let ip = fresh_ip();
    let net = Net::new(&[(
        &format!("https://get.geojs.io/v1/ip/geo/{ip}.json"),
        plain(&ip, "America/New_York"),
    )]);
    for (i, spelling) in [ip.clone(), format!(" ::ffff:{ip} "), ip.clone()]
        .iter()
        .enumerate()
    {
        let mut s = client(&m.url).session(SessionOptions {
            ip: Some(spelling.clone()),
            ..Default::default()
        }); // a new client each time
        s.resolve_exit(net.getter(), Some(&format!("proxy-{i}")))
            .await; // another transport key each time
        assert_eq!(tags_wire(&mut s, &m).await["timezone"], "America/New_York");
    }
    assert_eq!(
        net.asked(),
        vec![format!("https://get.geojs.io/v1/ip/geo/{ip}.json")]
    ); // one request for one address
}

#[tokio::test]
async fn the_address_found_by_asking_the_exit_is_kept_for_later_sessions() {
    let m = service().await;
    let ip = fresh_ip();
    let net = Net::new(&[(OWN_GEO, plain(&ip, "Europe/London"))]);
    let c = client(&m.url);
    for key in ["t1", "t2"] {
        c.session(SessionOptions::default())
            .resolve_exit(net.getter(), Some(key))
            .await;
    }
    assert_eq!(net.asked(), vec![OWN_GEO, OWN_GEO]); // the address is unknown until the exit says it: one request per session
    let mut knows = c.session(SessionOptions {
        ip: Some(ip.clone()),
        ..Default::default()
    });
    knows.resolve_exit(net.getter(), Some("t3")).await;
    assert_eq!(net.asked().len(), 2); // a session that knows the address asks nothing
    let w = tags_wire(&mut knows, &m).await;
    assert_eq!(
        (&w["timezone"], &w["ip"]),
        (&json!("Europe/London"), &json!(ip))
    );
}

#[tokio::test]
async fn a_discovery_without_a_zone_keeps_the_zone_found_before() {
    let m = service().await;
    let ip = fresh_ip();
    let c = client(&m.url);
    let mut known = c.session(SessionOptions {
        ip: Some(ip.clone()),
        ..Default::default()
    });
    known
        .resolve_exit(
            Net::new(&[(
                &format!("https://get.geojs.io/v1/ip/geo/{ip}.json"),
                plain(&ip, "Europe/London"),
            )])
            .getter(),
            None,
        )
        .await;
    let blind = Net::new(&[(OWN_GEO, plain(&ip, "Mars Olympus"))]);
    let mut s = c.session(SessionOptions::default());
    s.resolve_exit(blind.getter(), None).await;
    let w = tags_wire(&mut s, &m).await;
    assert_eq!(
        (&w["timezone"], &w["ip"]),
        (&json!("Europe/London"), &json!(ip))
    );
}

#[tokio::test]
async fn exit_changed_does_not_clear_the_memory() {
    let m = service().await;
    let ip = fresh_ip();
    let net = Net::new(&[(
        &format!("https://get.geojs.io/v1/ip/geo/{ip}.json"),
        plain(&ip, "Europe/London"),
    )]);
    let mut s = client(&m.url).session(SessionOptions {
        ip: Some(ip.clone()),
        ..Default::default()
    });
    s.resolve_exit(net.getter(), None).await;
    s.exit_changed();
    assert!(!tags_wire(&mut s, &m).await.contains_key("timezone")); // the session forgot its exit
    s.resolve_exit(net.getter(), None).await;
    assert_eq!(net.asked().len(), 1); // the memory did not
    assert_eq!(tags_wire(&mut s, &m).await["timezone"], "Europe/London");
}

#[tokio::test]
async fn service_errors_are_a_miss_that_is_kept_and_nothing_escapes() {
    let m = service().await;
    let ip = fresh_ip();
    let net = Net::new(&[
        (&format!("https://ipwho.is/{ip}"), "RESET".into()),
        (
            &format!("https://get.geojs.io/v1/ip/geo/{ip}.json"),
            "RESET".into(),
        ),
        (&format!("https://ipinfo.io/{ip}/json"), "RESET".into()),
    ]);
    let c = client(&m.url);
    for _ in 0..3 {
        let mut s = c.session(SessionOptions {
            ip: Some(ip.clone()),
            ..Default::default()
        });
        s.resolve_exit(net.getter(), None).await;
        let w = tags_wire(&mut s, &m).await;
        assert!(!w.contains_key("timezone"));
        assert_eq!(w["ip"], json!(ip));
    }
    assert_eq!(net.asked().len(), 3); // three services, once for three sessions
}

#[tokio::test]
async fn an_explicit_timezone_never_touches_the_memory() {
    let m = service().await;
    let ip = fresh_ip();
    let net = Net::new(&[(
        &format!("https://get.geojs.io/v1/ip/geo/{ip}.json"),
        plain(&ip, "Europe/London"),
    )]);
    let c = client(&m.url);
    let mut s = c.session(SessionOptions {
        timezone: Some("Asia/Tokyo".into()),
        ip: Some(ip.clone()),
        ..Default::default()
    });
    s.resolve_exit(net.getter(), None).await;
    assert!(net.asked().is_empty());
    assert_eq!(tags_wire(&mut s, &m).await["timezone"], "Asia/Tokyo");
    // nothing was written: a later session at that address still has to ask
    let mut later = c.session(SessionOptions {
        ip: Some(ip.clone()),
        ..Default::default()
    });
    later.resolve_exit(net.getter(), None).await;
    assert_eq!(net.asked().len(), 1);
}

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn fifty_sessions_of_one_address_make_one_request() {
    let m = service().await;
    let ip = fresh_ip();
    let asked = Arc::new(Mutex::new(Vec::<String>::new()));
    let (open, gate) = tokio::sync::watch::channel(false);
    let c = client(&m.url);
    let tasks: Vec<_> = (0..50)
        .map(|_| {
            let (asked, gate, ip) = (asked.clone(), gate.clone(), ip.clone());
            let mut s = c.session(SessionOptions {
                ip: Some(ip.clone()),
                ..Default::default()
            });
            tokio::spawn(async move {
                let get = move |url: String, _t: Duration| {
                    asked.lock().unwrap().push(url);
                    let (mut gate, ip) = (gate.clone(), ip.clone());
                    async move {
                        let _ = gate.wait_for(|open| *open).await;
                        Ok::<_, String>(GetReply {
                            status: 200,
                            body: plain(&ip, "Europe/London").into_bytes(),
                        })
                    }
                };
                s.resolve_exit(get, None).await;
                s
            })
        })
        .collect();
    drop(gate);
    tokio::time::sleep(Duration::from_millis(50)).await;
    open.send(true).unwrap();
    for t in tasks {
        let mut s = t.await.unwrap();
        assert_eq!(tags_wire(&mut s, &m).await["timezone"], "Europe/London");
    }
    assert_eq!(asked.lock().unwrap().len(), 1);
}

#[tokio::test]
async fn a_lookup_that_is_dropped_is_kept_nowhere() {
    let m = service().await;
    let ip = fresh_ip();
    let mut s = client(&m.url).session(SessionOptions {
        ip: Some(ip.clone()),
        ..Default::default()
    });
    let stuck = |_url: String, _t: Duration| async {
        std::future::pending::<Result<GetReply, String>>().await
    };
    let cut = tokio::time::timeout(Duration::from_millis(30), s.resolve_exit(stuck, None)).await;
    assert!(cut.is_err());
    assert!(!tags_wire(&mut s, &m).await.contains_key("timezone")); // not marked resolved
    let net = Net::new(&[(
        &format!("https://get.geojs.io/v1/ip/geo/{ip}.json"),
        plain(&ip, "America/New_York"),
    )]);
    s.resolve_exit(net.getter(), None).await; // the next call asks again
    assert_eq!(net.asked().len(), 1);
    assert_eq!(tags_wire(&mut s, &m).await["timezone"], "America/New_York");
}
