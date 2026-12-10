//! The memory of addresses this process has placed, shared by every client and session.
//!
//! An address does not move between time zones, and a lookup is a request through the caller's own exit to up to three free services,
//! so the zone of an exit address is looked up once.
//!
//! - The key is the exit ADDRESS ([`IpAddr`], normalized: an IPv4-mapped IPv6 address is the IPv4 one), never the proxy or the
//!   transport: a rotating gateway is a different address per session.
//! - Memory is bounded by construction: [`CAPACITY`] addresses (4096) in two generations of half each. New answers go into `cur`;
//!   when it holds half the capacity it becomes `old` and a fresh map starts. A lookup reads `cur`, then `old`, and a hit in `old`
//!   is promoted, so what is used stays and what is not falls out after one more half. No list, no per-entry bookkeeping, nothing
//!   that grows with the number of sessions. A full cache holds a few hundred KB.
//! - An answer is kept 24 hours, "no service could place it" five minutes (a service that was down must not blind the address for
//!   long, and a miss never replaces a zone that is still fresh).
//! - Dropping a lookup (a timeout, a cancelled task) or a panic in its request ends the flight and keeps nothing: an answer that
//!   did not come says nothing about the address.
//! - Concurrent lookups of one address share one request (single flight). A waiter whose leader ended early asks for itself, once;
//!   a waiter that is dropped just leaves.
//! - Zone names are interned in a set bounded by [`NAME_LIMIT`], so a thousand addresses in one zone hold one string.
//!
//! A hit takes the lock for a map read and clones an `Arc`: it allocates nothing.

use std::collections::{HashMap, HashSet};
use std::future::Future;
use std::net::IpAddr;
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::time::Instant;

use tokio::sync::watch;

/// Addresses kept: two generations of half each.
pub(crate) const CAPACITY: usize = 4096;
/// How long a zone is kept.
pub(crate) const FOUND_TTL: u64 = 24 * 3600;
/// How long "no service could place it" is kept.
pub(crate) const MISS_TTL: u64 = 5 * 60;
/// Interned zone names: the tz database has about 600.
pub(crate) const NAME_LIMIT: usize = 1024;

/// The zone kept for an address; `None`: looked up, no service placed it.
pub(crate) type Zone = Option<Arc<str>>;

#[derive(Debug, Clone)]
struct Entry {
    zone: Zone,
    expires: u64, // seconds on the cache's clock
}

/// What a flight tells its waiters: pending (`None`) or the zone it kept.
type Flight = watch::Sender<Option<Zone>>;

struct Inner {
    cur: HashMap<IpAddr, Entry>,
    old: HashMap<IpAddr, Entry>,
    half: usize,
    names: HashSet<Arc<str>>,
    flights: HashMap<IpAddr, Flight>,
}

pub(crate) struct ExitCache {
    inner: Mutex<Inner>,
    now: Box<dyn Fn() -> u64 + Send + Sync>,
}

impl Inner {
    fn new(capacity: usize) -> Self {
        Inner {
            cur: HashMap::new(),
            old: HashMap::new(),
            half: (capacity / 2).max(1),
            names: HashSet::new(),
            flights: HashMap::new(),
        }
    }

    /// The fresh answer for `addr` (`Some(None)`: no service could place it), `None` when nothing fresh is known. An expired entry
    /// is dropped; one found in `old` is promoted.
    fn get(&mut self, addr: &IpAddr, now: u64) -> Option<Zone> {
        if let Some(e) = self.cur.get(addr) {
            if e.expires > now {
                return Some(e.zone.clone());
            }
            self.cur.remove(addr);
            return None;
        }
        let e = self.old.remove(addr)?;
        if e.expires <= now {
            return None;
        }
        let zone = e.zone.clone();
        self.put(*addr, e); // used: it stays
        Some(zone)
    }

    fn put(&mut self, addr: IpAddr, e: Entry) {
        if !self.cur.contains_key(&addr) && self.cur.len() >= self.half {
            self.old = std::mem::take(&mut self.cur);
        }
        self.cur.insert(addr, e);
    }

    /// Keeps `zone` for `addr` and returns what the cache holds for it afterwards: a miss does not replace a zone that is still fresh.
    fn store(&mut self, addr: IpAddr, zone: Option<String>, now: u64) -> Zone {
        let ttl = match zone {
            Some(_) => FOUND_TTL,
            None => {
                if let Some(Some(known)) = self.get(&addr, now) {
                    return Some(known);
                }
                MISS_TTL
            }
        };
        let zone = zone.map(|z| self.intern(z));
        self.put(
            addr,
            Entry {
                zone: zone.clone(),
                expires: now + ttl,
            },
        );
        zone
    }

    fn intern(&mut self, zone: String) -> Arc<str> {
        if let Some(shared) = self.names.get(zone.as_str()) {
            return shared.clone();
        }
        let shared: Arc<str> = zone.into();
        if self.names.len() < NAME_LIMIT {
            self.names.insert(shared.clone());
        }
        shared
    }
}

/// Removes the flight of `addr` when its leader goes away without an answer (dropped, or panicked): the waiters are told it ended early.
struct Lead<'a> {
    cache: &'a ExitCache,
    addr: IpAddr,
    armed: bool,
}

impl Drop for Lead<'_> {
    fn drop(&mut self) {
        if self.armed {
            let flight = self.cache.lock().flights.remove(&self.addr);
            drop(flight); // no value sent: a waiter sees the channel close
        }
    }
}

enum Step {
    Hit(Zone),
    Wait(watch::Receiver<Option<Zone>>),
    Lead,
}

impl ExitCache {
    /// The process's cache: [`CAPACITY`] addresses, a clock in seconds since its creation.
    pub(crate) fn new() -> Self {
        let start = Instant::now();
        Self::with(CAPACITY, move || start.elapsed().as_secs())
    }

    /// A cache of `capacity` addresses on `now` (seconds).
    pub(crate) fn with(capacity: usize, now: impl Fn() -> u64 + Send + Sync + 'static) -> Self {
        ExitCache {
            inner: Mutex::new(Inner::new(capacity)),
            now: Box::new(now),
        }
    }

    fn lock(&self) -> MutexGuard<'_, Inner> {
        self.inner.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// The fresh answer for `addr`: `Some(None)` when no service could place it, `None` when nothing fresh is known.
    #[cfg(test)]
    pub(crate) fn get(&self, addr: &IpAddr) -> Option<Zone> {
        let now = (self.now)();
        self.lock().get(addr, now)
    }

    /// Keeps what asking the exit itself found out about `addr` (the address was unknown until the exit said it, so no lookup could
    /// have been skipped, but the next session that knows the address can). Returns the zone to report: the one found, or, when none
    /// was, the one an earlier answer found.
    pub(crate) fn learn(&self, addr: IpAddr, zone: Option<String>) -> Zone {
        let now = (self.now)();
        self.lock().store(addr, zone, now)
    }

    /// The zone of `addr` from memory, else what `ask` finds, run once for every concurrent caller of `addr` and kept. Dropping the
    /// returned future (or a panic in `ask`) keeps nothing and ends the flight.
    pub(crate) async fn lookup<F, Fut>(&self, addr: IpAddr, ask: F) -> Zone
    where
        F: FnOnce() -> Fut,
        Fut: Future<Output = Option<String>>,
    {
        let mut attempt = 0;
        loop {
            let step = {
                let now = (self.now)();
                let mut inner = self.lock();
                if let Some(zone) = inner.get(&addr, now) {
                    Step::Hit(zone)
                } else if let Some(flight) = inner.flights.get(&addr) {
                    Step::Wait(flight.subscribe())
                } else {
                    inner.flights.insert(addr, watch::channel(None).0);
                    Step::Lead
                }
            };
            match step {
                Step::Hit(zone) => return zone,
                Step::Wait(mut flight) => match flight.wait_for(Option::is_some).await {
                    Ok(kept) => return kept.clone().flatten(),
                    Err(_) if attempt > 0 => return None,
                    Err(_) => attempt += 1, // the leader ended early: ask for ourselves (once)
                },
                Step::Lead => return self.lead(addr, ask).await,
            }
        }
    }

    /// Runs the one request of a flight, keeps its answer and tells the waiters.
    async fn lead<F, Fut>(&self, addr: IpAddr, ask: F) -> Zone
    where
        F: FnOnce() -> Fut,
        Fut: Future<Output = Option<String>>,
    {
        let mut lead = Lead {
            cache: self,
            addr,
            armed: true,
        };
        let answer = ask().await;
        lead.armed = false;
        let now = (self.now)();
        let (zone, flight) = {
            let mut inner = self.lock();
            (inner.store(addr, answer, now), inner.flights.remove(&addr))
        };
        if let Some(flight) = flight {
            flight.send_replace(Some(zone.clone()));
        }
        zone
    }
}

/// What the tests that include this file read: how much is held, and that nothing is left in flight.
#[cfg(test)]
#[allow(dead_code)]
impl ExitCache {
    pub(crate) fn len(&self) -> usize {
        let inner = self.lock();
        inner.cur.len() + inner.old.len()
    }

    pub(crate) fn names(&self) -> usize {
        self.lock().names.len()
    }

    pub(crate) fn flights(&self) -> usize {
        self.lock().flights.len()
    }
}
