//! Where a DataDome session leaves from: the zone of its exit, found through the caller's own transport.
//!
//! The browser a payload describes sits where its exit address is: the zone it reports (Intl's time zone, the clock's UTC offset, the
//! date strings) is checked against the address that posts it, and a session that leaves from the UK and reports America/Chicago is
//! answered `t=bv` by the interstitial. The service draws a US zone for a session it is told nothing about, so a caller whose exits are
//! anywhere else names the zone of its exit: [`SessionOptions::timezone`](super::SessionOptions), or what
//! [`Session::resolve_exit`](super::Session::resolve_exit) finds out for it.
//!
//! [`lookup_exit`] asks free geolocation services (get.geojs.io, then ipwho.is, then ipinfo.io), over HTTPS, THROUGH THE CALLER'S OWN
//! EXIT, which zone the exit is in. Called without an address they answer for whoever asks, so one request gives the exit's address and
//! its zone and nothing has to be known beforehand; given an address ([`SessionOptions::ip`](super::SessionOptions)) they are asked
//! about that address instead. Everything is bounded ([`EXIT_LOOKUP_TIMEOUT`] per service) and optional: an exit that cannot be
//! placed is reported without a zone, and the service then places the address (when it is known) or takes its default.

use std::future::Future;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};
use std::sync::LazyLock;
use std::time::Duration;

use serde_json::Value;

mod cache;
use cache::ExitCache;

/// Each geolocation request gets this long.
pub const EXIT_LOOKUP_TIMEOUT: Duration = Duration::from_secs(3);

/// What a request function answers: the status and the (decoded) body.
#[derive(Debug, Clone)]
pub struct GetReply {
    /// The HTTP status.
    pub status: u16,
    /// The body, decoded.
    pub body: Vec<u8>,
}

/// What is known about where a session leaves from: the address and the IANA zone of its place; either may be absent.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Exit {
    /// The exit's public address.
    pub ip: Option<String>,
    /// The IANA zone of its place.
    pub zone: Option<String>,
}

type Reader = fn(&Value) -> (String, String);

struct Source {
    own: &'static str,
    at: fn(&str) -> String,
    read: Reader,
}

fn text(v: &Value, key: &str) -> String {
    v.get(key)
        .and_then(Value::as_str)
        .unwrap_or_default()
        .to_string()
}

fn read_ipwho(d: &Value) -> (String, String) {
    if d.get("success").and_then(Value::as_bool) == Some(false) {
        return Default::default();
    }
    let zone = d.get("timezone").map(|t| text(t, "id")).unwrap_or_default();
    (text(d, "ip"), zone)
}

fn read_plain(d: &Value) -> (String, String) {
    (text(d, "ip"), text(d, "timezone"))
}

// geojs is first: ipwho.is and ipinfo.io put some addresses in the wrong zone (America/Toronto for exits in Los Angeles, which
// sites refused).
const SOURCES: [Source; 3] = [
    Source {
        own: "https://get.geojs.io/v1/ip/geo.json",
        at: |ip| format!("https://get.geojs.io/v1/ip/geo/{ip}.json"),
        read: read_plain,
    },
    Source {
        own: "https://ipwho.is/",
        at: |ip| format!("https://ipwho.is/{ip}"),
        read: read_ipwho,
    },
    Source {
        own: "https://ipinfo.io/json",
        at: |ip| format!("https://ipinfo.io/{ip}/json"),
        read: read_plain,
    },
];

fn v4_has_no_place(a: Ipv4Addr) -> bool {
    let [x, y, ..] = a.octets();
    a.is_unspecified()
        || a.is_private()
        || a.is_loopback()
        || a.is_link_local()
        || a.is_multicast()
        || a.is_broadcast()
        || x == 0 // this network
        || (x == 100 && (64..=127).contains(&y)) // carrier-grade NAT
        || x >= 240 // reserved
}

fn v6_has_no_place(a: Ipv6Addr) -> bool {
    a.is_unspecified()
        || a.is_loopback()
        || a.is_multicast()
        || a.is_unicast_link_local()
        || a.is_unique_local()
}

/// `ip` as an address that has a place in the world, normalized (an IPv4-mapped IPv6 address is the IPv4 one, a zone id is dropped);
/// `None` for a private, loopback, unspecified, link-local, multicast, reserved, carrier-grade-NAT or unparseable one.
pub(crate) fn public_addr(ip: &str) -> Option<IpAddr> {
    let mut s = ip.trim();
    if let Some((head, _zone)) = s.split_once('%') {
        s = head;
    }
    let s = s
        .strip_prefix('[')
        .and_then(|t| t.strip_suffix(']'))
        .unwrap_or(s);
    let a: IpAddr = s.parse().ok()?;
    let a = match a {
        IpAddr::V6(v6) => match v6.to_ipv4_mapped() {
            Some(v4) => IpAddr::V4(v4),
            None => IpAddr::V6(v6),
        },
        v4 => v4,
    };
    let none = match a {
        IpAddr::V4(v4) => v4_has_no_place(v4),
        IpAddr::V6(v6) => v6_has_no_place(v6),
    };
    (!none).then_some(a)
}

/// `ip` as an address that has a place in the world, normalized; `None` for a private, loopback, unspecified, link-local, multicast,
/// reserved, carrier-grade-NAT or unparseable one.
pub fn public_address(ip: &str) -> Option<String> {
    public_addr(ip).map(|a| a.to_string())
}

/// The longest zone name kept: the longest IANA name is 32 bytes, and a name longer than this is not one however it is spelled (it
/// also bounds what a service can make the process hold).
const ZONE_NAME_MAX: usize = 64;

/// A zone name with the shape of an IANA one (`Area/Location`, up to two slashes, at most 64 bytes). The SDK ships no tz database, so
/// this is the whole check; the service refuses a name it does not know.
pub fn usable_zone(name: &str) -> bool {
    if name == "Local" || name.len() > ZONE_NAME_MAX {
        return false;
    }
    let mut parts = name.split('/');
    let first = parts.next().unwrap_or_default();
    let ok = |p: &str, first_alpha: bool| {
        !p.is_empty()
            && p.chars()
                .all(|c| c.is_ascii_alphanumeric() || matches!(c, '_' | '+' | '-'))
            && (!first_alpha || p.starts_with(|c: char| c.is_ascii_alphabetic()))
    };
    ok(first, true) && parts.clone().count() <= 2 && parts.all(|p| ok(p, false))
}

/// Finds out where the exit behind `get` leaves from.
///
/// With `ip` unset each service is asked for the zone of the address the request comes from (one request: the address and its zone);
/// with `ip` set it is asked about that address, and an `ip` that has no place (private, loopback, not an address) is not looked up at
/// all. A service that answers for another address than the one asked about, or a name that is not a zone, counts as no answer. The
/// first service with a zone wins; when none has one, the [`Exit`] holds the address learned on the way (if any) and no zone.
///
/// `get(url, timeout)` makes one GET through the exit (the proxy the session's other requests use), without cookies, and returns the
/// status and body; it should give up after `timeout`, and the lookup cuts it there either way. An error is no answer.
pub async fn lookup_exit<F, Fut, E>(mut get: F, ip: Option<&str>) -> Exit
where
    F: FnMut(String, Duration) -> Fut,
    Fut: Future<Output = Result<GetReply, E>>,
{
    lookup_exit_within(&mut get, ip, EXIT_LOOKUP_TIMEOUT).await
}

pub(crate) async fn lookup_exit_within<F, Fut, E>(
    get: &mut F,
    ip: Option<&str>,
    timeout: Duration,
) -> Exit
where
    F: FnMut(String, Duration) -> Fut,
    Fut: Future<Output = Result<GetReply, E>>,
{
    let wanted = ip.map(str::trim).filter(|s| !s.is_empty());
    let asked = match wanted {
        Some(w) => match public_address(w) {
            Some(a) => Some(a),
            None => return Exit::default(),
        },
        None => None,
    };
    let mut out = Exit {
        ip: asked.clone(),
        zone: None,
    };
    for src in &SOURCES {
        let url = match &asked {
            Some(a) => (src.at)(a),
            None => src.own.to_string(),
        };
        let reply = match tokio::time::timeout(timeout, get(url, timeout)).await {
            Ok(Ok(r)) if r.status == 200 => r,
            _ => continue,
        };
        let Ok(doc) = serde_json::from_slice::<Value>(&reply.body) else {
            continue;
        };
        if !doc.is_object() {
            continue;
        }
        let (got_ip, zone) = (src.read)(&doc);
        match (public_address(&got_ip), &asked) {
            (Some(seen), Some(asked)) if &seen != asked => continue, // it answered about another address
            (Some(seen), None) => out.ip = Some(seen),
            (None, None) => continue, // the exit's own answer without a public address is no answer
            _ => {}
        }
        if usable_zone(&zone) {
            out.zone = Some(zone);
            return out;
        }
    }
    out
}

/// [`exit_zone`]'s requests go straight from this host, with nothing in between, so each gets less than a lookup through a proxy.
const DIRECT_TIMEOUT: Duration = Duration::from_millis(1500);

async fn direct_get(url: String, timeout: Duration) -> reqwest::Result<GetReply> {
    static HTTP: LazyLock<reqwest::Client> = LazyLock::new(reqwest::Client::new);
    let res = HTTP.get(url).timeout(timeout).send().await?;
    let status = res.status().as_u16();
    Ok(GetReply {
        status,
        body: res.bytes().await?.to_vec(),
    })
}

/// The IANA zone of the address `ip`, `None` when it has no place or no service can say: [`lookup_exit`]'s services asked about
/// that address directly from this host (for a caller that knows the address and not a way through the exit), remembered with the
/// sessions' lookups. The Akamai and Kasada clients use it for a call without a `timezone`.
pub async fn exit_zone(ip: &str) -> Option<String> {
    let addr = public_addr(ip)?;
    let zone = shared()
        .lookup(addr, move || async move {
            let mut get = direct_get;
            lookup_exit_within(&mut get, Some(&addr.to_string()), DIRECT_TIMEOUT)
                .await
                .zone
        })
        .await;
    zone.map(|z| z.to_string())
}

/// The memory of placed addresses every client and session of the process shares.
pub(crate) fn shared() -> &'static ExitCache {
    static SHARED: LazyLock<ExitCache> = LazyLock::new(ExitCache::new);
    &SHARED
}

/// What a session has resolved: the exit it asked through (`key`), the address the answer is for and the zone found.
#[derive(Debug, Clone, Default)]
pub(crate) struct ExitState {
    pub(crate) done: bool,
    pub(crate) key: Option<String>,
    pub(crate) ip: Option<String>,
    pub(crate) zone: Option<String>,
}

#[cfg(test)]
mod tests {
    use std::time::Instant;

    use super::*;

    fn answer(ip: &str, zone: &str) -> GetReply {
        GetReply {
            status: 200,
            body: format!(r#"{{"ip":"{ip}","timezone":"{zone}"}}"#).into_bytes(),
        }
    }

    // Every client of the process reads and writes one memory.
    #[test]
    fn the_process_has_one_memory() {
        assert!(std::ptr::eq(shared(), shared()));
        let addr: std::net::IpAddr = "93.184.216.34".parse().unwrap();
        shared().learn(addr, Some("America/New_York".into()));
        assert!(shared().len() >= 1);
        assert_eq!(
            shared().get(&addr).flatten().as_deref(),
            Some("America/New_York")
        );
    }

    // The request function ignores its timeout and never answers: the lookup cuts it, each service at its own bound, and goes on.
    #[tokio::test]
    async fn a_hung_service_is_cut_at_its_timeout() {
        assert_eq!(EXIT_LOOKUP_TIMEOUT, Duration::from_secs(3));
        let mut asked = Vec::new();
        let mut get = |url: String, t: Duration| {
            asked.push((url.clone(), t));
            async move {
                if url == "https://ipinfo.io/json" {
                    Ok::<_, String>(answer("81.2.69.142", "Europe/London"))
                } else {
                    std::future::pending().await
                }
            }
        };
        let started = Instant::now();
        let out = lookup_exit_within(&mut get, None, Duration::from_millis(100)).await;
        assert_eq!(
            out,
            Exit {
                ip: Some("81.2.69.142".into()),
                zone: Some("Europe/London".into())
            }
        );
        let took = started.elapsed();
        assert!(
            took >= Duration::from_millis(190) && took < Duration::from_secs(2),
            "{took:?}"
        );
        assert_eq!(asked.len(), 3);
        assert!(asked.iter().all(|(_, t)| *t == Duration::from_millis(100)));
    }
}
