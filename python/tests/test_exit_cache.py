"""The process-wide memory of placed addresses: bounded, expiring, single flight, and safe for threads and for asyncio."""

from __future__ import annotations

import asyncio
import gc
import threading
import time
import tracemalloc
from typing import Any, Callable, List, Optional

import pytest

from john_antibot import _exit
from john_antibot._exit import ExitCache


class Clock:
    """A clock the test moves."""

    def __init__(self) -> None:
        self.t = 1_000_000.0

    def __call__(self) -> float:
        return self.t

    def advance(self, seconds: float) -> None:
        self.t += seconds


def addr(n: int) -> str:
    return f"{1 + (n >> 24 & 0x7F)}.{n >> 16 & 255}.{n >> 8 & 255}.{n & 255}"


def fresh(zone: str) -> str:
    """A new str object with that text, as a JSON decoder gives."""
    return str(bytearray(zone, "ascii"), "ascii")


class Counter:
    def __init__(self, zone: str = "Europe/London") -> None:
        self.zone = zone
        self.calls = 0

    def __call__(self) -> str:
        self.calls += 1
        return self.zone


def size(cache: ExitCache) -> int:
    return len(cache._cur) + len(cache._old)


def test_answers_come_from_memory_and_expire() -> None:
    clock = Clock()
    cache = ExitCache(64, clock)
    a, b = addr(1), addr(2)
    ask = Counter("Europe/London")
    assert cache.lookup(a, ask) == "Europe/London" and ask.calls == 1
    assert cache.lookup(a, Counter("never")) == "Europe/London"
    # "no service could place it" is kept, but only five minutes
    miss = Counter("")
    assert cache.lookup(b, miss) == "" and cache.lookup(b, miss) == "" and miss.calls == 1
    clock.advance(_exit._MISS_TTL - 1)
    assert cache.lookup(b, miss) == "" and miss.calls == 1
    clock.advance(2)
    assert cache.lookup(b, Counter("Asia/Tokyo")) == "Asia/Tokyo"
    # a found zone lasts a day, not an hour
    clock.advance(3600)
    assert cache.lookup(a, Counter("never")) == "Europe/London"
    clock.advance(_exit._FOUND_TTL - 3600 - 600)
    assert cache.lookup(a, Counter("never")) == "Europe/London"
    clock.advance(900)
    assert cache.lookup(a, Counter("Europe/Dublin")) == "Europe/Dublin"
    assert (_exit._FOUND_TTL, _exit._MISS_TTL, _exit._CAPACITY) == (86400.0, 300.0, 4096)


def test_expired_entries_are_dropped_in_both_generations() -> None:
    clock = Clock()
    cache = ExitCache(4, clock)  # two generations of 2
    for n in range(3):  # the third rotates: 0 and 1 are old, 2 is current
        cache.lookup(addr(n), Counter("Europe/Rome"))
    clock.advance(_exit._FOUND_TTL + 1)
    ask = Counter("Europe/Rome")
    for n in range(3):
        cache.lookup(addr(n), ask)
    assert ask.calls == 3 and size(cache) <= 4


def test_a_full_cache_stays_within_its_capacity_in_entries_and_in_bytes() -> None:
    cache = ExitCache()
    zones = ["America/New_York", "Europe/London", "Asia/Tokyo", "America/Chicago"]

    def run(start: int, count: int) -> None:
        for n in range(start, start + count):
            cache.lookup(addr(n), lambda: fresh(zones[n % 4]))

    gc.collect()
    tracemalloc.start()
    try:
        base = tracemalloc.get_traced_memory()[0]
        run(0, 20_000)
        warm = tracemalloc.get_traced_memory()[0]
        run(20_000, 200_000)  # 220,000 distinct addresses in all
        after = tracemalloc.get_traced_memory()[0]
    finally:
        tracemalloc.stop()
    print(f"a full cache of {size(cache)} addresses retains about {(after - base) // 1024} KB")
    assert size(cache) <= 4096 and len(cache._cur) <= 2048
    assert after - warm < 256 * 1024  # 200,000 more addresses did not grow it
    assert after - base < 2 * 1024 * 1024
    assert len(cache._names) == len(zones) and cache._flights == {}


def test_what_is_used_stays_and_what_is_not_falls_out() -> None:
    cache = ExitCache(8)  # two generations of 4
    asked = {}

    def look(n: int) -> str:
        def ask() -> str:
            asked[n] = asked.get(n, 0) + 1
            return "Europe/Paris"

        return cache.lookup(addr(n), ask)

    look(100)
    for n in range(40):  # many rotations; 100 is used all along
        look(n)
        look(100)
    assert asked[100] == 1
    look(0)  # long gone
    assert asked[0] == 2 and size(cache) <= 8


def test_zone_names_are_interned_and_the_table_is_bounded() -> None:
    cache = ExitCache(64)
    a = cache.lookup(addr(1), lambda: fresh("Europe/Berlin"))
    b = cache.lookup(addr(2), lambda: fresh("Europe/Berlin"))
    assert a is b
    for n in range(3 * _exit._NAME_LIMIT):
        cache.lookup(addr(n + 10), lambda: f"Zone/{n}")
    assert len(cache._names) <= _exit._NAME_LIMIT


def test_a_miss_never_erases_a_fresh_zone_and_a_stale_one_is_replaced() -> None:
    clock = Clock()
    cache = ExitCache(64, clock)
    a = addr(11)
    assert cache.learn(a, "Europe/Paris") == "Europe/Paris"
    assert cache.lookup(a, Counter("never")) == "Europe/Paris"
    assert cache.learn(a, "") == "Europe/Paris"  # the services failing now do not erase what was found
    clock.advance(_exit._FOUND_TTL + 1)
    assert cache.learn(a, "") == ""


# ---- the hit path


def test_a_hit_builds_no_flight_asks_nothing_and_leaves_nothing(monkeypatch: pytest.MonkeyPatch) -> None:
    cache = ExitCache(64)
    cache.lookup(addr(5), Counter("Europe/Rome"))

    def no_flight(*_: Any) -> Any:
        raise AssertionError("a hit built a flight")

    monkeypatch.setattr(_exit, "_Flight", no_flight)
    nothing = Counter("unused")
    blocks = sys_blocks()
    for _ in range(1000):
        assert cache.lookup(addr(5), nothing) == "Europe/Rome"
    assert nothing.calls == 0 and cache._flights == {}
    assert sys_blocks() - blocks < 20  # no object is left behind per hit


def sys_blocks() -> int:
    import sys

    gc.collect()
    return sys.getallocatedblocks()


# ---- single flight, threads


def test_fifty_threads_of_one_address_make_one_request() -> None:
    cache = ExitCache(64)
    release = threading.Event()
    started = threading.Event()
    calls: List[int] = []

    def ask() -> str:
        calls.append(1)
        started.set()
        release.wait(5)
        return "Australia/Sydney"

    got: List[str] = []
    threads = [threading.Thread(target=lambda: got.append(cache.lookup(addr(7), ask))) for _ in range(60)]
    for t in threads:
        t.start()
    assert started.wait(5)
    time.sleep(0.05)  # the others arrive and wait on the flight
    release.set()
    for t in threads:
        t.join(5)
    assert len(calls) == 1 and got == ["Australia/Sydney"] * 60
    assert cache._flights == {}


def test_a_failing_request_ends_the_flight_whatever_way_it_fails() -> None:
    class Stop(BaseException):
        pass

    for error in (RuntimeError("boom"), Stop()):
        cache = ExitCache(64)

        def ask(error: BaseException = error) -> str:
            raise error

        with pytest.raises(type(error)):
            cache.lookup(addr(3), ask)
        assert cache._flights == {} and size(cache) == 0  # no flight, no answer
        assert cache.lookup(addr(3), Counter("Asia/Seoul")) == "Asia/Seoul"  # not stuck behind a dead flight


def test_a_waiter_whose_leader_failed_asks_for_itself_once() -> None:
    cache = ExitCache(64)
    leader_in, release = threading.Event(), threading.Event()

    def failing() -> str:
        leader_in.set()
        release.wait(5)
        raise RuntimeError("the leader's request died")

    out: List[Any] = []
    lead = threading.Thread(target=lambda: out.append(_capture(lambda: cache.lookup(addr(9), failing))))
    lead.start()
    assert leader_in.wait(5)
    own = Counter("America/Denver")
    wait = threading.Thread(target=lambda: out.append(cache.lookup(addr(9), own)))
    wait.start()
    time.sleep(0.05)
    release.set()
    lead.join(5)
    wait.join(5)
    assert "America/Denver" in out and own.calls == 1
    assert cache.lookup(addr(9), Counter("never")) == "America/Denver"


def _capture(fn: Callable[[], Any]) -> Optional[BaseException]:
    try:
        fn()
    except BaseException as e:
        return e
    return None


def test_a_waiter_gives_up_after_the_longest_a_lookup_can_take(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_exit, "EXIT_LOOKUP_TIMEOUT", 0.05)
    cache = ExitCache(64)
    started, release = threading.Event(), threading.Event()
    threading.Thread(target=lambda: cache.lookup(addr(6), lambda: (started.set(), release.wait(5), "Asia/Tokyo")[2]), daemon=True).start()
    assert started.wait(5)
    begin = time.monotonic()
    assert cache.lookup(addr(6), Counter("never")) == ""  # the request is stuck: no zone, but no deadlock
    assert time.monotonic() - begin < 2.0
    release.set()


def test_many_threads_hammering_the_cache_keep_it_bounded_and_flightless() -> None:
    cache = ExitCache(256)
    errors: List[BaseException] = []

    def work(g: int) -> None:
        try:
            for i in range(2000):
                cache.lookup(addr((g * 7 + i) % 700), lambda: "Europe/Madrid")
                cache.learn(addr((g * 13 + i) % 700), "" if i % 3 else "Europe/Madrid")
        except BaseException as e:  # pragma: no cover
            errors.append(e)

    threads = [threading.Thread(target=work, args=(g,)) for g in range(16)]
    for t in threads:
        t.start()
    for t in threads:
        t.join(30)
    assert errors == [] and size(cache) <= 256 and cache._flights == {}


# ---- single flight, asyncio


def test_fifty_tasks_of_one_address_make_one_request() -> None:
    cache = ExitCache(64)
    calls = 0

    async def main() -> List[str]:
        gate = asyncio.Event()

        async def ask() -> str:
            nonlocal calls
            calls += 1
            await gate.wait()
            return "Australia/Sydney"

        tasks = [asyncio.ensure_future(cache.alookup(addr(7), ask)) for _ in range(60)]
        await asyncio.sleep(0.05)
        gate.set()
        return list(await asyncio.gather(*tasks))

    assert asyncio.run(main()) == ["Australia/Sydney"] * 60
    assert calls == 1 and cache._flights == {}


def test_threads_and_tasks_share_one_request() -> None:
    """A thread leads, tasks of an event loop wait on it (and the other way round): one flight per address, not per kind of caller."""
    cache = ExitCache(64)
    release, started = threading.Event(), threading.Event()
    calls = []

    def ask() -> str:
        calls.append(1)
        started.set()
        release.wait(5)
        return "Europe/Oslo"

    leader_out: List[str] = []
    leader = threading.Thread(target=lambda: leader_out.append(cache.lookup(addr(8), ask)))
    leader.start()
    assert started.wait(5)

    async def waiters() -> List[str]:
        async def never() -> str:
            raise AssertionError("a waiter made its own request")

        tasks = [asyncio.ensure_future(cache.alookup(addr(8), never)) for _ in range(40)]
        await asyncio.sleep(0.05)
        release.set()
        return list(await asyncio.gather(*tasks))

    assert asyncio.run(waiters()) == ["Europe/Oslo"] * 40
    leader.join(5)
    assert leader_out == ["Europe/Oslo"] and len(calls) == 1

    # the other way round: a task leads, a thread waits
    gate_in = threading.Event()
    other: List[str] = []

    async def lead() -> str:
        gate = asyncio.Event()

        async def slow() -> str:
            gate_in.set()
            await gate.wait()
            return "Asia/Seoul"

        t = asyncio.ensure_future(cache.alookup(addr(9), slow))
        await asyncio.sleep(0.02)
        waiter = threading.Thread(target=lambda: other.append(cache.lookup(addr(9), Counter("never"))))
        waiter.start()
        await asyncio.sleep(0.05)
        gate.set()
        out = await t
        await asyncio.get_running_loop().run_in_executor(None, waiter.join, 5)
        return out

    assert asyncio.run(lead()) == "Asia/Seoul" and other == ["Asia/Seoul"]


def test_a_cancelled_leader_keeps_nothing_and_a_waiter_asks_for_itself() -> None:
    cache = ExitCache(64)
    calls = 0

    async def main() -> str:
        started = asyncio.Event()

        async def hang() -> str:
            started.set()
            await asyncio.sleep(3600)
            return "Europe/Oslo"

        leader = asyncio.ensure_future(cache.alookup(addr(9), hang))
        await started.wait()

        async def own() -> str:
            nonlocal calls
            calls += 1
            return "America/Denver"

        waiter = asyncio.ensure_future(cache.alookup(addr(9), own))
        await asyncio.sleep(0.02)
        leader.cancel()
        with pytest.raises(asyncio.CancelledError):
            await leader
        return await waiter

    assert asyncio.run(main()) == "America/Denver" and calls == 1
    assert cache.lookup(addr(9), Counter("never")) == "America/Denver"  # the waiter's real answer is what stays
    assert cache._flights == {}


def test_a_cancelled_lookup_alone_leaves_nothing_behind() -> None:
    cache = ExitCache(64)

    async def main() -> None:
        started = asyncio.Event()

        async def hang() -> str:
            started.set()
            await asyncio.sleep(3600)
            return "never"

        task = asyncio.ensure_future(cache.alookup(addr(4), hang))
        await started.wait()
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task

    asyncio.run(main())
    assert size(cache) == 0 and cache._flights == {}

    # a deadline of the caller is the same thing
    async def deadline() -> None:
        async def slow() -> str:
            await asyncio.sleep(3600)
            return "never"

        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(cache.alookup(addr(5), slow), 0.05)

    asyncio.run(deadline())
    assert size(cache) == 0 and cache._flights == {}


def test_a_waiter_that_is_cancelled_leaves_the_request_alone() -> None:
    cache = ExitCache(64)

    async def main() -> List[str]:
        gate = asyncio.Event()

        async def ask() -> str:
            await gate.wait()
            return "Asia/Tokyo"

        leader = asyncio.ensure_future(cache.alookup(addr(6), ask))
        await asyncio.sleep(0.02)

        async def never() -> str:
            raise AssertionError("a waiter made its own request")

        waiter = asyncio.ensure_future(cache.alookup(addr(6), never))
        await asyncio.sleep(0.02)
        waiter.cancel()
        with pytest.raises(asyncio.CancelledError):
            await waiter
        gate.set()
        return [await leader]

    assert asyncio.run(main()) == ["Asia/Tokyo"]
    assert cache.lookup(addr(6), Counter("never")) == "Asia/Tokyo"


def test_an_async_request_that_raises_ends_its_flight() -> None:
    cache = ExitCache(64)

    async def main() -> None:
        async def bad() -> str:
            raise RuntimeError("boom")

        with pytest.raises(RuntimeError):
            await cache.alookup(addr(3), bad)
        assert cache._flights == {}

        async def good() -> str:
            return "Asia/Seoul"

        assert await asyncio.wait_for(cache.alookup(addr(3), good), 2) == "Asia/Seoul"

    asyncio.run(main())


def test_tasks_on_several_threads_and_loops_share_the_cache() -> None:
    cache = ExitCache(256)
    calls = 0
    lock = threading.Lock()
    results: List[str] = []

    async def one(n: int) -> str:
        async def ask() -> str:
            nonlocal calls
            with lock:
                calls += 1
            await asyncio.sleep(0.02)
            return "Europe/Madrid"

        return await cache.alookup(addr(n % 5), ask)

    def loop_thread() -> None:
        async def main() -> None:
            out = await asyncio.gather(*(one(n) for n in range(100)))
            with lock:
                results.extend(out)

        asyncio.run(main())

    threads = [threading.Thread(target=loop_thread) for _ in range(4)]
    for t in threads:
        t.start()
    for t in threads:
        t.join(30)
    assert results == ["Europe/Madrid"] * 400
    assert calls == 5  # one request per address, however many loops asked
    assert cache._flights == {}
