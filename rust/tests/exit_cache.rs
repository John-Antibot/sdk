//! The process-wide memory of placed addresses: bounded, expiring, single flight, cancellation-safe.
//!
//! The cache's own source file is compiled into this test crate (it depends on std and tokio alone), so the tests can read its
//! internals and install a counting allocator: the library itself forbids unsafe code.
#![allow(unsafe_code)]

use std::alloc::{GlobalAlloc, Layout, System};
use std::cell::Cell;
use std::collections::HashMap;
use std::net::IpAddr;
use std::sync::Arc;
use std::sync::atomic::{AtomicU64, AtomicUsize, Ordering};
use std::time::{Duration, Instant};

use tokio::sync::watch;

#[allow(dead_code)]
#[path = "../src/datadome/exit/cache.rs"]
mod cache;

use cache::{CAPACITY, ExitCache, FOUND_TTL, MISS_TTL, NAME_LIMIT};

// ---- a counting allocator: per thread, so tests running side by side do not see each other

struct Counting;

thread_local! {
    static ALLOCS: Cell<u64> = const { Cell::new(0) };
    static LIVE: Cell<i64> = const { Cell::new(0) };
}

unsafe impl GlobalAlloc for Counting {
    unsafe fn alloc(&self, layout: Layout) -> *mut u8 {
        ALLOCS.with(|c| c.set(c.get() + 1));
        LIVE.with(|c| c.set(c.get() + layout.size() as i64));
        unsafe { System.alloc(layout) }
    }

    unsafe fn dealloc(&self, ptr: *mut u8, layout: Layout) {
        LIVE.with(|c| c.set(c.get() - layout.size() as i64));
        unsafe { System.dealloc(ptr, layout) }
    }

    unsafe fn realloc(&self, ptr: *mut u8, layout: Layout, new_size: usize) -> *mut u8 {
        ALLOCS.with(|c| c.set(c.get() + 1));
        LIVE.with(|c| c.set(c.get() + new_size as i64 - layout.size() as i64));
        unsafe { System.realloc(ptr, layout, new_size) }
    }
}

#[global_allocator]
static COUNTING: Counting = Counting;

fn allocs() -> u64 {
    ALLOCS.with(Cell::get)
}

fn live() -> i64 {
    LIVE.with(Cell::get)
}

// ---- helpers

fn addr(n: u32) -> IpAddr {
    IpAddr::from([
        1 + (n >> 24 & 0x7f) as u8,
        (n >> 16) as u8,
        (n >> 8) as u8,
        n as u8,
    ])
}

fn zone(s: &str) -> Option<String> {
    Some(s.to_string())
}

/// A cache on a clock the test moves.
fn clocked(capacity: usize) -> (ExitCache, Arc<AtomicU64>) {
    let now = Arc::new(AtomicU64::new(1_000_000));
    let reading = now.clone();
    (
        ExitCache::with(capacity, move || reading.load(Ordering::Relaxed)),
        now,
    )
}

/// An `ask` that counts its calls and answers `zone`.
fn counted(
    calls: &Arc<AtomicUsize>,
    answer: Option<&'static str>,
) -> impl FnOnce() -> std::future::Ready<Option<String>> {
    let calls = calls.clone();
    move || {
        calls.fetch_add(1, Ordering::SeqCst);
        std::future::ready(answer.map(str::to_string))
    }
}

fn text(z: &cache::Zone) -> Option<&str> {
    z.as_deref()
}

#[test]
fn the_cache_may_be_shared_between_threads_and_tasks() {
    fn send_sync<T: Send + Sync>() {}
    fn send<T: Send>(_: &T) {}
    send_sync::<ExitCache>();
    let c = ExitCache::new();
    send(&c.lookup(addr(1), || async { None }));
}

#[tokio::test]
async fn answers_come_from_memory_and_expire() {
    let (c, now) = clocked(64);
    let calls = Arc::new(AtomicUsize::new(0));
    let (a, b) = (addr(1), addr(2));
    assert_eq!(
        text(&c.lookup(a, counted(&calls, Some("Europe/London"))).await),
        Some("Europe/London")
    );
    assert_eq!(
        text(&c.lookup(a, counted(&calls, Some("never"))).await),
        Some("Europe/London")
    );
    assert_eq!(calls.load(Ordering::SeqCst), 1);
    // "no service could place it" is kept, but only five minutes
    assert_eq!(c.lookup(b, counted(&calls, None)).await, None);
    assert_eq!(c.lookup(b, counted(&calls, Some("Asia/Tokyo"))).await, None);
    assert_eq!(calls.load(Ordering::SeqCst), 2);
    now.fetch_add(MISS_TTL - 1, Ordering::Relaxed);
    assert_eq!(c.lookup(b, counted(&calls, Some("Asia/Tokyo"))).await, None);
    assert_eq!(calls.load(Ordering::SeqCst), 2);
    now.fetch_add(2, Ordering::Relaxed);
    assert_eq!(
        text(&c.lookup(b, counted(&calls, Some("Asia/Tokyo"))).await),
        Some("Asia/Tokyo")
    );
    // a found zone lasts a day, not an hour
    now.fetch_add(3600, Ordering::Relaxed);
    assert_eq!(
        text(&c.lookup(a, counted(&calls, Some("never"))).await),
        Some("Europe/London")
    );
    now.fetch_add(FOUND_TTL - 3600 - 600, Ordering::Relaxed);
    assert_eq!(
        text(&c.lookup(a, counted(&calls, Some("never"))).await),
        Some("Europe/London")
    );
    now.fetch_add(900, Ordering::Relaxed);
    assert_eq!(
        text(&c.lookup(a, counted(&calls, Some("Europe/Dublin"))).await),
        Some("Europe/Dublin")
    );
    assert_eq!((FOUND_TTL, MISS_TTL, CAPACITY), (86_400, 300, 4096));
}

#[tokio::test]
async fn expired_entries_are_dropped_in_both_generations() {
    let (c, now) = clocked(4); // two generations of 2
    let calls = Arc::new(AtomicUsize::new(0));
    for n in 0..3 {
        c.lookup(addr(n), counted(&calls, Some("Europe/Rome")))
            .await; // the third rotates: 0 and 1 are old, 2 is current
    }
    now.fetch_add(FOUND_TTL + 1, Ordering::Relaxed);
    calls.store(0, Ordering::SeqCst);
    for n in 0..3 {
        c.lookup(addr(n), counted(&calls, Some("Europe/Rome")))
            .await;
    }
    assert_eq!(calls.load(Ordering::SeqCst), 3);
    assert!(c.len() <= 4);
}

// The memory is bounded by construction: a few hundred thousand addresses leave at most the capacity behind, in bytes that do not grow.
#[tokio::test]
async fn a_full_cache_stays_within_its_capacity_in_entries_and_in_bytes() {
    let c = ExitCache::new();
    let zones = [
        "America/New_York",
        "Europe/London",
        "Asia/Tokyo",
        "America/Chicago",
    ];
    async fn run(c: &ExitCache, zones: &[&str], from: u32, n: u32) {
        for i in from..from + n {
            let z = zones[i as usize % zones.len()].to_string(); // a fresh String each time, as a decoder gives
            c.lookup(addr(i), || async move { Some(z) }).await;
        }
    }
    let base = live();
    run(&c, &zones, 0, 20_000).await;
    let warm = live();
    run(&c, &zones, 20_000, 200_000).await; // 220,000 distinct addresses in all
    let after = live();
    println!(
        "a cache of {} addresses retains about {} KB ({} names)",
        c.len(),
        (after - base) / 1024,
        c.names()
    );
    assert!(c.len() <= CAPACITY, "{} addresses kept", c.len());
    assert!(
        after - warm < 256 * 1024,
        "grew by {} bytes over 200000 more addresses",
        after - warm
    );
    assert!(after - base < 1024 * 1024, "retains {} bytes", after - base);
    assert_eq!(c.names(), zones.len());
    assert_eq!(c.flights(), 0);
    // the name table has a limit whatever is fed to it
    let (small, _) = clocked(64);
    for i in 0..(3 * NAME_LIMIT) as u32 {
        small
            .lookup(addr(i), || async move { Some(format!("Zone/{i}")) })
            .await;
    }
    assert!(small.names() <= NAME_LIMIT && small.len() <= 64);
}

#[tokio::test]
async fn what_is_used_stays_and_what_is_not_falls_out() {
    let (c, _) = clocked(8); // two generations of 4
    let asked: std::sync::Mutex<HashMap<u32, u32>> = Default::default();
    let look = |n: u32| {
        let asked = &asked;
        let c = &c;
        async move {
            c.lookup(addr(n), || async {
                *asked.lock().unwrap().entry(n).or_default() += 1;
                zone("Europe/Paris")
            })
            .await
        }
    };
    look(100).await;
    for n in 0..40 {
        look(n).await; // many rotations; 100 is used all along
        look(100).await;
    }
    assert_eq!(asked.lock().unwrap()[&100], 1);
    look(0).await; // long gone
    assert_eq!(asked.lock().unwrap()[&0], 2);
    assert!(c.len() <= 8);
}

#[tokio::test]
async fn a_name_is_held_once_and_a_miss_never_erases_a_fresh_zone() {
    let (c, now) = clocked(64);
    let a = c
        .lookup(addr(1), || async { zone("Europe/Berlin") })
        .await
        .unwrap();
    let b = c
        .lookup(addr(2), || async { zone("Europe/Berlin") })
        .await
        .unwrap();
    assert!(
        Arc::ptr_eq(&a, &b),
        "two addresses of one zone hold two copies of its name"
    );
    let x = addr(11);
    assert_eq!(
        text(&c.learn(x, zone("Europe/Paris"))),
        Some("Europe/Paris")
    );
    assert_eq!(text(&c.get(&x).unwrap()), Some("Europe/Paris"));
    assert_eq!(text(&c.learn(x, None)), Some("Europe/Paris")); // the services failing now do not erase what was found
    now.fetch_add(FOUND_TTL + 1, Ordering::Relaxed);
    assert_eq!(c.learn(x, None), None); // once stale, a miss is a miss
}

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn sixty_concurrent_callers_of_one_address_make_one_request() {
    let c = Arc::new(ExitCache::new());
    let calls = Arc::new(AtomicUsize::new(0));
    let (open, gate) = watch::channel(false);
    let tasks: Vec<_> = (0..60)
        .map(|_| {
            let (c, calls, mut gate) = (c.clone(), calls.clone(), gate.clone());
            tokio::spawn(async move {
                c.lookup(addr(7), || async move {
                    calls.fetch_add(1, Ordering::SeqCst);
                    let _ = gate.wait_for(|open| *open).await;
                    zone("Australia/Sydney")
                })
                .await
            })
        })
        .collect();
    tokio::time::sleep(Duration::from_millis(50)).await; // the others arrive and wait on the flight
    open.send(true).unwrap();
    for t in tasks {
        assert_eq!(text(&t.await.unwrap()), Some("Australia/Sydney"));
    }
    assert_eq!(calls.load(Ordering::SeqCst), 1);
    assert_eq!(c.flights(), 0);
}

// A request that never came to its end says nothing about the address: it is not kept, and a task that waited on it asks for itself.
#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn a_dropped_leader_keeps_nothing_and_a_waiter_asks_for_itself() {
    let c = Arc::new(ExitCache::new());
    let started = Arc::new(tokio::sync::Notify::new());
    let leader = {
        let (c, started) = (c.clone(), started.clone());
        tokio::spawn(async move {
            c.lookup(addr(9), || async move {
                started.notify_one();
                std::future::pending::<()>().await;
                zone("Europe/Oslo")
            })
            .await
        })
    };
    started.notified().await;
    let own = Arc::new(AtomicUsize::new(0));
    let waiter = {
        let (c, own) = (c.clone(), own.clone());
        tokio::spawn(async move {
            c.lookup(addr(9), counted(&own, Some("America/Denver")))
                .await
        })
    };
    tokio::time::sleep(Duration::from_millis(30)).await;
    leader.abort(); // the caller is gone
    assert!(leader.await.unwrap_err().is_cancelled());
    assert_eq!(text(&waiter.await.unwrap()), Some("America/Denver"));
    assert_eq!(own.load(Ordering::SeqCst), 1);
    assert_eq!(text(&c.get(&addr(9)).unwrap()), Some("America/Denver")); // the waiter's real answer is what stays
    assert_eq!(c.flights(), 0);
}

#[tokio::test]
async fn a_timed_out_lookup_alone_leaves_nothing_behind() {
    let c = ExitCache::new();
    let slow = tokio::time::timeout(
        Duration::from_millis(30),
        c.lookup(addr(4), || async {
            std::future::pending::<()>().await;
            zone("Asia/Seoul")
        }),
    )
    .await;
    assert!(slow.is_err());
    assert_eq!((c.len(), c.flights()), (0, 0));
    let calls = Arc::new(AtomicUsize::new(0));
    c.lookup(addr(4), counted(&calls, Some("Asia/Seoul"))).await;
    assert_eq!(calls.load(Ordering::SeqCst), 1); // the dropped lookup was not remembered as an answer
}

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn a_waiter_that_is_dropped_leaves_the_request_alone() {
    let c = Arc::new(ExitCache::new());
    let (open, gate) = watch::channel(false);
    let leader = {
        let (c, mut gate) = (c.clone(), gate.clone());
        tokio::spawn(async move {
            c.lookup(addr(6), || async move {
                let _ = gate.wait_for(|open| *open).await;
                zone("Asia/Tokyo")
            })
            .await
        })
    };
    tokio::time::sleep(Duration::from_millis(30)).await;
    let own = Arc::new(AtomicUsize::new(0));
    let waited = tokio::time::timeout(
        Duration::from_millis(30),
        c.lookup(addr(6), counted(&own, Some("never"))),
    )
    .await;
    assert!(waited.is_err());
    open.send(true).unwrap();
    assert_eq!(text(&leader.await.unwrap()), Some("Asia/Tokyo"));
    assert_eq!(own.load(Ordering::SeqCst), 0);
    assert_eq!(text(&c.get(&addr(6)).unwrap()), Some("Asia/Tokyo"));
}

#[tokio::test]
async fn a_panicking_request_ends_its_flight() {
    let c = Arc::new(ExitCache::new());
    let died = {
        let c = c.clone();
        tokio::spawn(async move { c.lookup(addr(3), || async { panic!("boom") }).await }).await
    };
    assert!(died.unwrap_err().is_panic(), "the panic was swallowed");
    assert_eq!((c.len(), c.flights()), (0, 0));
    let next = tokio::time::timeout(
        Duration::from_secs(2),
        c.lookup(addr(3), || async { zone("Asia/Seoul") }),
    )
    .await;
    assert_eq!(
        text(&next.expect("a later lookup is stuck behind the dead flight")),
        Some("Asia/Seoul")
    );
}

// A hit is the common case on every session: it must not allocate.
#[tokio::test]
async fn a_hit_allocates_nothing() {
    let c = ExitCache::new();
    c.lookup(addr(5), || async { zone("Europe/Rome") }).await;
    let a = addr(5);
    let probe = allocs();
    drop(std::hint::black_box(Box::new(7u64)));
    assert!(allocs() > probe, "the counting allocator does not count");
    let before = allocs();
    for _ in 0..1000 {
        assert!(c.get(&a).is_some());
    }
    assert_eq!(allocs() - before, 0, "get allocated");
    let before = allocs();
    for _ in 0..1000 {
        let z = c.lookup(a, || async { None }).await;
        assert!(z.is_some());
    }
    assert_eq!(allocs() - before, 0, "lookup allocated on a hit");
}

#[test]
fn many_threads_hammering_the_cache_keep_it_bounded_and_flightless() {
    let c = Arc::new(ExitCache::with(256, || 0));
    let threads: Vec<_> = (0..16u32)
        .map(|g| {
            let c = c.clone();
            std::thread::spawn(move || {
                let rt = tokio::runtime::Builder::new_current_thread()
                    .build()
                    .unwrap();
                rt.block_on(async {
                    for i in 0..2000u32 {
                        c.lookup(addr((g * 7 + i) % 700), || async { zone("Europe/Madrid") })
                            .await;
                        c.learn(
                            addr((g * 13 + i) % 700),
                            if i % 3 == 0 {
                                zone("Europe/Madrid")
                            } else {
                                None
                            },
                        );
                    }
                })
            })
        })
        .collect();
    for t in threads {
        t.join().unwrap();
    }
    assert!(c.len() <= 256, "{}", c.len());
    assert_eq!(c.flights(), 0);
}

/// `cargo test --release hit_cost -- --ignored --nocapture`
#[tokio::test]
#[ignore = "a benchmark: run it on purpose"]
async fn hit_cost() {
    let c = ExitCache::new();
    for i in 0..1000 {
        c.lookup(addr(i), || async { zone("Europe/Rome") }).await;
    }
    let n: u32 = 5_000_000;
    let before = allocs();
    let start = Instant::now();
    for i in 0..n {
        let a = addr(std::hint::black_box(i % 1000));
        std::hint::black_box(c.get(&a));
    }
    let took = start.elapsed();
    println!(
        "get (hit): {:.1} ns/op, {} allocations over {n} ops",
        took.as_nanos() as f64 / f64::from(n),
        allocs() - before
    );
    let before = allocs();
    let start = Instant::now();
    for i in 0..n {
        let a = addr(std::hint::black_box(i % 1000));
        std::hint::black_box(c.lookup(a, || async { None }).await);
    }
    let took = start.elapsed();
    println!(
        "lookup (hit): {:.1} ns/op, {} allocations over {n} ops",
        took.as_nanos() as f64 / f64::from(n),
        allocs() - before
    );
}
