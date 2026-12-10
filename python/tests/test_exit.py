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


def test_one_request_gives_the_address_and_the_zone(make: Any, api: API) -> None:
    net = Net({OWN_WHO: who("81.2.69.142", "Europe/London")})
    client = make(ja.DataDome, api)
    session = client.session()
    assert "timezone" not in tags(session, api) and "ip" not in api.last.body
    session.resolve_exit(net.getter_for(session), "t1")
    body = tags(session, api)
    assert (body["timezone"], body["ip"]) == ("Europe/London", "81.2.69.142")
    assert net.asked == [OWN_WHO] and net.timeouts == [3.0]
    session.resolve_exit(net.getter_for(session), "t1")
    assert net.asked == [OWN_WHO]  # once per exit


def test_services_are_asked_in_order_and_failures_fall_through(make: Any, api: API) -> None:
    net = Net({OWN_WHO: json.dumps({"success": False}), OWN_GEO: RuntimeError("reset"), OWN_INFO: plain("81.2.69.142", "Europe/London")})
    session = make(ja.DataDome, api).session()
    session.resolve_exit(net.getter_for(session), None)
    assert net.asked == [OWN_WHO, OWN_GEO, OWN_INFO]
    assert tags(session, api)["timezone"] == "Europe/London"


def test_an_explicit_timezone_wins_and_nothing_is_looked_up(make: Any, api: API) -> None:
    net = Net({OWN_WHO: who("81.2.69.142", "Europe/London")})
    session = make(ja.DataDome, api).session(timezone="Asia/Tokyo", ip="81.2.69.142")
    session.resolve_exit(net.getter_for(session), "t1")
    body = tags(session, api)
    assert net.asked == []
    assert (body["timezone"], body["ip"]) == ("Asia/Tokyo", "81.2.69.142")  # the service skips its own lookup


def test_the_session_ip_is_looked_up_by_address_and_cached_per_address(make: Any, api: API, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(dd, "_EXITS", dd.ExitCache())
    net = Net({"https://ipwho.is/81.2.69.142": who("81.2.69.142", "Europe/London")})
    client = make(ja.DataDome, api)
    a = client.session(ip="81.2.69.142")
    a.resolve_exit(net.getter_for(a), "ta")
    assert net.asked == ["https://ipwho.is/81.2.69.142"]
    assert tags(a, api)["timezone"] == "Europe/London"
    b = client.session(ip="81.2.69.142")
    b.resolve_exit(net.getter_for(b), "tb")
    assert len(net.asked) == 1  # per-address cache
    assert tags(b, api)["timezone"] == "Europe/London"


def test_the_zone_follows_the_address(make: Any, api: API, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(dd, "_EXITS", dd.ExitCache())
    net = Net({"https://ipwho.is/81.2.69.142": who("81.2.69.142", "Europe/London"), "https://ipwho.is/87.2.3.4": who("87.2.3.4", "America/New_York")})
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
    net = Net({OWN_WHO: who("81.2.69.142", "Europe/London")})
    session = make(ja.DataDome, api).session()
    get = net.getter_for(session)
    session.resolve_exit(get, "t1")
    net.answers[OWN_WHO] = who("87.2.3.4", "America/New_York")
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
