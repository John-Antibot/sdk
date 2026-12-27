"""The exit-zone lookup: resolved through the caller's own request function, once per exit, followed on rotation, optional."""

from __future__ import annotations

import asyncio
import json
import time
from typing import Any, Callable, Dict, List, Optional

import pytest

import john_antibot as ja
from john_antibot import _exit
from john_antibot import datadome as dd
from john_antibot.datadome import AsyncSession

from .conftest import API

class FakeClock:
    def __init__(self) -> None:
        self.t = 5_000_000.0

    def __call__(self) -> float:
        return self.t


CLOCK = FakeClock()

OWN_WHO = "https://ipwho.is/"
OWN_GEO = "https://get.geojs.io/v1/ip/geo.json"
OWN_INFO = "https://ipinfo.io/json"


def who(ip: str, zone: str) -> str:
    return json.dumps({"ip": ip, "success": True, "timezone": {"id": zone}})


def plain(ip: str, zone: str) -> str:
    return json.dumps({"ip": ip, "timezone": zone})


class Net:
    """A fake network behind a request function: each URL answers what the test says; every request is kept."""

    def __init__(self, answers: Optional[Dict[str, Any]] = None) -> None:
        self.answers: Dict[str, Any] = answers or {}  # url -> body | (status, body) | Exception
        self.asked: List[str] = []
        self.timeouts: List[float] = []
        self.hang: set[str] = set()

    def reply(self, url: str, timeout: float) -> Any:
        self.asked.append(url)
        self.timeouts.append(timeout)
        if url in self.hang:
            return "hang"
        a = self.answers.get(url)
        if isinstance(a, Exception):
            raise a
        if a is None:
            return (500, "down")
        return a if isinstance(a, tuple) else (200, a)

    def sync(self) -> Callable[[str, float], Any]:
        def get(url: str, timeout: float) -> Any:
            out = self.reply(url, timeout)
            if out == "hang":
                raise TimeoutError(url)
            return out

        return get

    def aio(self) -> Callable[[str, float], Any]:
        async def get(url: str, timeout: float) -> Any:
            out = self.reply(url, timeout)
            if out == "hang":
                await asyncio.sleep(3600)
            return out

        return get

    def getter_for(self, session: Any) -> Callable[[str, float], Any]:
        return self.aio() if isinstance(getattr(session, "_target", session), AsyncSession) else self.sync()


def tags(session: Any, api: API) -> Dict[str, Any]:
    session.generate_tags(event="ch", cookie="c", site_key="k", referer="https://www.seatgeek.com/")
    return api.last.body


@pytest.fixture
def api() -> API:
    return API({"POST /v1/datadome/tags": {"payload": "jspl=x", "session": "s1", "userAgent": "UA"}})


@pytest.fixture(autouse=True)
def memory(monkeypatch: pytest.MonkeyPatch) -> dd.ExitCache:
    """The memory of placed addresses is one per process; each test gets an empty one (and a clock it can move)."""
    cache = dd.ExitCache(clock=CLOCK)
    monkeypatch.setattr(dd, "_EXITS", cache)
    return cache


def test_one_request_gives_the_address_and_the_zone(make: Any, api: API) -> None:
    net = Net({OWN_GEO: plain("81.2.69.142", "Europe/London")})
    client = make(ja.DataDome, api)
    session = client.session()
    assert "timezone" not in tags(session, api) and "ip" not in api.last.body
    session.resolve_exit(net.getter_for(session), "t1")
    body = tags(session, api)
    assert (body["timezone"], body["ip"]) == ("Europe/London", "81.2.69.142")
    assert net.asked == [OWN_GEO] and net.timeouts == [3.0]
    session.resolve_exit(net.getter_for(session), "t1")
    assert net.asked == [OWN_GEO]  # once per exit


def test_services_are_asked_in_order_and_failures_fall_through(make: Any, api: API) -> None:
    net = Net({OWN_WHO: json.dumps({"success": False}), OWN_GEO: RuntimeError("reset"), OWN_INFO: plain("81.2.69.142", "Europe/London")})
    session = make(ja.DataDome, api).session()
    session.resolve_exit(net.getter_for(session), None)
    assert net.asked == [OWN_GEO, OWN_WHO, OWN_INFO]
    assert tags(session, api)["timezone"] == "Europe/London"


def test_an_explicit_timezone_wins_and_nothing_is_looked_up(make: Any, api: API) -> None:
    net = Net({OWN_GEO: plain("81.2.69.142", "Europe/London")})
    session = make(ja.DataDome, api).session(timezone="Asia/Tokyo", ip="81.2.69.142")
    session.resolve_exit(net.getter_for(session), "t1")
    body = tags(session, api)
    assert net.asked == []
    assert (body["timezone"], body["ip"]) == ("Asia/Tokyo", "81.2.69.142")  # the service skips its own lookup


def test_the_session_ip_is_looked_up_by_address_and_cached_per_address(make: Any, api: API) -> None:
    net = Net({"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")})
    client = make(ja.DataDome, api)
    a = client.session(ip="81.2.69.142")
    a.resolve_exit(net.getter_for(a), "ta")
    assert net.asked == ["https://get.geojs.io/v1/ip/geo/81.2.69.142.json"]
    assert tags(a, api)["timezone"] == "Europe/London"
    b = client.session(ip="81.2.69.142")
    b.resolve_exit(net.getter_for(b), "tb")
    assert len(net.asked) == 1  # per-address cache
    assert tags(b, api)["timezone"] == "Europe/London"


def test_the_zone_follows_the_address(make: Any, api: API) -> None:
    net = Net({"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London"), "https://get.geojs.io/v1/ip/geo/87.2.3.4.json": plain("87.2.3.4", "America/New_York")})
    session = make(ja.DataDome, api).session(ip="81.2.69.142")
    session.resolve_exit(net.getter_for(session), None)
    assert tags(session, api)["timezone"] == "Europe/London"
    session.ip = "87.2.3.4"  # moved, not resolved yet: the old zone is not sent for the new address
    body = tags(session, api)
    assert "timezone" not in body and body["ip"] == "87.2.3.4"
    session.resolve_exit(net.getter_for(session), None)
    body = tags(session, api)
    assert (body["timezone"], body["ip"]) == ("America/New_York", "87.2.3.4")
    session.ip = "9.9.9.9"  # an address no service places: no zone, and the address goes for the service to place
    session.resolve_exit(net.getter_for(session), None)
    body = tags(session, api)
    assert "timezone" not in body


def test_exit_changed_and_a_new_key_ask_again_and_a_failure_keeps_no_old_zone(make: Any, api: API) -> None:
    net = Net({OWN_GEO: plain("81.2.69.142", "Europe/London")})
    session = make(ja.DataDome, api).session()
    get = net.getter_for(session)
    session.resolve_exit(get, "t1")
    net.answers[OWN_GEO] = plain("87.2.3.4", "America/New_York")
    session.resolve_exit(get, "t2")  # another transport
    assert len(net.asked) == 2
    body = tags(session, api)
    assert (body["timezone"], body["ip"]) == ("America/New_York", "87.2.3.4")
    session.exit_changed()
    body = tags(session, api)
    assert "timezone" not in body and "ip" not in body
    net.answers.clear()
    session.resolve_exit(get, "t2")
    assert len(net.asked) == 5  # the three services
    body = tags(session, api)
    assert "timezone" not in body and "ip" not in body  # not New York
    session.resolve_exit(get, "t2")
    assert len(net.asked) == 5  # a failed exit is not asked again on every call


@pytest.mark.parametrize("ip", ["10.1.2.3", "127.0.0.1", "::1", "fe80::2", "100.64.9.9", "224.0.0.1", "0.0.0.0", "garbage"])
def test_private_and_unparseable_ips_are_neither_looked_up_nor_sent(make: Any, api: API, ip: str) -> None:
    net = Net()
    session = make(ja.DataDome, api).session(ip=ip)
    session.resolve_exit(net.getter_for(session), None)
    body = tags(session, api)
    assert net.asked == [] and "ip" not in body and "timezone" not in body


def test_lookup_refuses_what_it_cannot_trust() -> None:
    # an answer about another address, a zone no tz database knows, and an own-address answer without a public address
    net = Net(
        {
            "https://ipwho.is/81.2.69.142": who("8.8.8.8", "America/Chicago"),
            "https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Mars/Olympus"),
            "https://ipinfo.io/81.2.69.142/json": plain("81.2.69.142", ""),
        }
    )
    assert _exit.lookup_exit(net.sync(), "81.2.69.142") == _exit.Exit("81.2.69.142", "")
    net = Net({OWN_WHO: who("10.0.0.1", "Europe/London"), OWN_GEO: plain("127.0.0.1", "Europe/London"), OWN_INFO: plain("", "Europe/London")})
    assert _exit.lookup_exit(net.sync()) == _exit.Exit()
    net = Net({OWN_WHO: who("81.2.69.142", "Mars/Olympus"), OWN_GEO: plain("81.2.69.142", "")})
    assert _exit.lookup_exit(net.sync()) == _exit.Exit("81.2.69.142", "")  # the address is learned on the way
    net = Net({OWN_WHO: "not json", OWN_GEO: "[1,2]", OWN_INFO: (200, b'{"ip":"81.2.69.142","timezone":"Europe/Paris"}')})
    assert _exit.lookup_exit(net.sync()) == _exit.Exit("81.2.69.142", "Europe/Paris")  # bytes bodies are fine


def test_a_hung_service_is_cut_at_the_timeout(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_exit, "EXIT_LOOKUP_TIMEOUT", 0.15)
    net = Net({OWN_INFO: plain("81.2.69.142", "Europe/London")})
    net.hang = {OWN_WHO, OWN_GEO}
    start = time.monotonic()
    out = asyncio.run(_exit.alookup_exit(net.aio()))
    assert out == _exit.Exit("81.2.69.142", "Europe/London")
    assert 0.28 <= time.monotonic() - start < 2.0 and net.timeouts == [0.15, 0.15, 0.15]
    assert _exit.EXIT_LOOKUP_TIMEOUT == 0.15 and dd.EXIT_LOOKUP_TIMEOUT == 3.0  # the real bound is 3 s per service


def test_public_address_and_zone_checks() -> None:
    assert _exit.public_address("81.2.69.142") == "81.2.69.142"
    assert _exit.public_address(" ::ffff:81.2.69.142 ") == "81.2.69.142"
    assert _exit.public_address("2001:4860:4860::8888") == "2001:4860:4860::8888"
    assert _exit.public_address("fe80::1%en0") is None and _exit.public_address("") is None
    assert _exit.usable_zone("Europe/London") and _exit.usable_zone("America/Argentina/Buenos_Aires") and _exit.usable_zone("UTC")
    assert not _exit.usable_zone("") and not _exit.usable_zone("Local") and not _exit.usable_zone("Mars/Olympus") and not _exit.usable_zone("../etc/passwd")
    assert not _exit.usable_zone("Europe/" + "L" * 100)  # no IANA name is that long


# ---- the memory of placed addresses is one per process

def test_clients_and_transports_share_one_memory_and_the_address_is_the_key(make: Any, api: API) -> None:
    net = Net({"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")})
    zones = []
    for i, ip in enumerate(["81.2.69.142", " ::ffff:81.2.69.142 ", "81.2.69.142", "81.2.69.142"]):
        client = make(ja.DataDome, api)  # a new client each time, another transport key each time
        session = client.session(ip=ip)
        session.resolve_exit(net.getter_for(session), f"proxy-{i}")
        zones.append(tags(session, api)["timezone"])
    assert zones == ["Europe/London"] * 4
    assert net.asked == ["https://get.geojs.io/v1/ip/geo/81.2.69.142.json"]  # one request for one address


def test_the_address_found_by_asking_the_exit_is_kept_for_later_sessions(make: Any, api: API) -> None:
    net = Net({OWN_GEO: plain("81.2.69.142", "Europe/London")})
    client = make(ja.DataDome, api)
    a = client.session()
    a.resolve_exit(net.getter_for(a), "t1")
    b = client.session()
    b.resolve_exit(net.getter_for(b), "t2")
    assert net.asked == [OWN_GEO, OWN_GEO]  # the address is unknown until the exit says it: one request per session
    c = client.session(ip="81.2.69.142")
    c.resolve_exit(net.getter_for(c), "t3")
    assert net.asked == [OWN_GEO, OWN_GEO]  # a session that knows the address asks nothing
    body = tags(c, api)
    assert (body["timezone"], body["ip"]) == ("Europe/London", "81.2.69.142")


def test_a_discovery_without_a_zone_keeps_the_zone_found_before(make: Any, api: API) -> None:
    client = make(ja.DataDome, api)
    known = client.session(ip="81.2.69.142")
    known.resolve_exit(Net({"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")}).getter_for(known), None)
    blind = Net({OWN_GEO: plain("81.2.69.142", "Mars/Olympus")})
    s = client.session()
    s.resolve_exit(blind.getter_for(s), None)
    body = tags(s, api)
    assert (body["timezone"], body["ip"]) == ("Europe/London", "81.2.69.142")


def test_exit_changed_does_not_clear_the_memory(make: Any, api: API) -> None:
    net = Net({"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")})
    session = make(ja.DataDome, api).session(ip="81.2.69.142")
    session.resolve_exit(net.getter_for(session), None)
    session.exit_changed()
    assert "timezone" not in tags(session, api)  # the session forgot its exit
    session.resolve_exit(net.getter_for(session), None)
    assert len(net.asked) == 1 and tags(session, api)["timezone"] == "Europe/London"  # the memory did not


def test_service_errors_are_a_miss_kept_five_minutes_and_nothing_escapes(make: Any, api: API) -> None:
    down = {
        "https://ipwho.is/81.2.69.142": RuntimeError("reset"),
        "https://get.geojs.io/v1/ip/geo/81.2.69.142.json": TimeoutError("slow"),
        "https://ipinfo.io/81.2.69.142/json": ConnectionError("refused"),
    }
    net = Net(dict(down))
    client = make(ja.DataDome, api)
    for _ in range(3):
        s = client.session(ip="81.2.69.142")
        s.resolve_exit(net.getter_for(s), None)
        body = tags(s, api)
        assert "timezone" not in body and body["ip"] == "81.2.69.142"
    assert len(net.asked) == 3  # three services, once for three sessions
    CLOCK.t += 301
    net.answers = {"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")}
    s = client.session(ip="81.2.69.142")
    s.resolve_exit(net.getter_for(s), None)
    assert tags(s, api)["timezone"] == "Europe/London"


def test_an_explicit_timezone_never_touches_the_memory(make: Any, api: API, memory: dd.ExitCache) -> None:
    net = Net({OWN_GEO: plain("81.2.69.142", "Europe/London")})
    session = make(ja.DataDome, api).session(timezone="Asia/Tokyo", ip="81.2.69.142")
    session.resolve_exit(net.getter_for(session), None)
    assert net.asked == [] and not memory._cur and not memory._old
    assert tags(session, api)["timezone"] == "Asia/Tokyo"


def test_sessions_of_threads_share_one_request_for_one_address(api: API) -> None:
    import threading

    import httpx

    release = threading.Event()
    asked: List[str] = []

    def get(url: str, timeout: float) -> Any:
        asked.append(url)
        release.wait(5)
        return 200, plain("81.2.69.142", "Europe/London")

    client = ja.DataDome(api_key="key", endpoint="http://api.test", http_client=httpx.Client(transport=httpx.MockTransport(api)))
    sessions = [client.session(ip="81.2.69.142") for _ in range(50)]
    threads = [threading.Thread(target=lambda s=s: s.resolve_exit(get, None)) for s in sessions]
    for t in threads:
        t.start()
    time.sleep(0.1)
    release.set()
    for t in threads:
        t.join(5)
    assert len(asked) == 1 and all(tags(s, api)["timezone"] == "Europe/London" for s in sessions)


def test_async_sessions_share_one_request_and_a_cancelled_one_keeps_nothing(api: API, memory: dd.ExitCache) -> None:
    import httpx

    async def main() -> None:
        client = ja.AsyncDataDome(api_key="key", endpoint="http://api.test", http_client=httpx.AsyncClient(transport=httpx.MockTransport(api)))
        asked: List[str] = []
        gate = asyncio.Event()

        async def get(url: str, timeout: float) -> Any:
            asked.append(url)
            await gate.wait()
            return 200, plain("81.2.69.142", "Europe/London")

        first = [client.session(ip="81.2.69.142") for _ in range(50)]
        tasks = [asyncio.ensure_future(s.resolve_exit(get, None)) for s in first]
        await asyncio.sleep(0.05)
        gate.set()
        await asyncio.gather(*tasks)
        assert len(asked) == 1
        for s in first:
            assert (s._exit.done, s._exit.zone) == (True, "Europe/London")

        # a lookup cancelled by its caller is kept nowhere: not in the session, not in the memory
        hang = asyncio.Event()

        async def stuck(url: str, timeout: float) -> Any:
            await hang.wait()
            return 200, plain("87.2.3.4", "America/New_York")

        s = client.session(ip="87.2.3.4")
        task = asyncio.ensure_future(s.resolve_exit(stuck, None))
        await asyncio.sleep(0.05)
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        assert not s._exit.done and "87.2.3.4" not in memory._cur and not memory._flights
        asked.clear()
        gate.set()

        async def live(url: str, timeout: float) -> Any:
            asked.append(url)
            return 200, plain("87.2.3.4", "America/New_York")

        await s.resolve_exit(live, None)
        assert s._exit.zone == "America/New_York" and len(asked) == 1  # the next call asks again

    asyncio.run(main())
