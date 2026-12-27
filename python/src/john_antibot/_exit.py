"""Where a DataDome session leaves from: the zone of its exit, found through the caller's own transport.

The browser a payload describes sits where its exit address is: the zone it reports (Intl's time zone, the clock's UTC offset, the date
strings) is checked against the address that posts it, and a session that leaves from the UK and reports America/Chicago is answered
t=bv by the interstitial. The service draws a US zone for a session it is told nothing about, so a caller whose exits are anywhere else
names the zone of its exit: ``timezone``, or what ``Session.resolve_exit`` finds out for it.

``lookup_exit`` asks free geolocation services (get.geojs.io, then ipwho.is, then ipinfo.io), over HTTPS, THROUGH THE CALLER'S OWN EXIT,
which zone the exit is in. Called without an address they answer for whoever asks, so one request gives the exit's address and its
zone and nothing has to be known beforehand; given an address (``ip``) they are asked about that address instead. Everything is
bounded (``EXIT_LOOKUP_TIMEOUT`` per service) and optional: an exit that cannot be placed is reported without a zone, and the service
then places the address (when it is known) or takes its default.
"""

from __future__ import annotations

import asyncio
import ipaddress
import json
import re
import threading
import time
from concurrent.futures import Future
from concurrent.futures import TimeoutError as FutureTimeout
from dataclasses import dataclass
from typing import Any, Awaitable, Callable, Dict, List, Optional, Tuple, Union
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

import httpx

__all__ = ["EXIT_LOOKUP_TIMEOUT", "Exit", "lookup_exit", "alookup_exit", "exit_zone", "aexit_zone"]

# Each geolocation request gets this many seconds.
EXIT_LOOKUP_TIMEOUT = 3.0

# What a caller's request function returns: the status and the (decoded) body.
Reply = Tuple[int, Union[bytes, str]]
# One GET through the caller's exit, without cookies: get(url, timeout_seconds) -> (status, body). It must give up after timeout_seconds.
Getter = Callable[[str, float], Reply]
AsyncGetter = Callable[[str, float], Awaitable[Reply]]


@dataclass(frozen=True)
class Exit:
    """What is known about where a session leaves from: the address and the IANA zone of its place; either may be empty."""

    ip: str = ""
    zone: str = ""


_CGNAT = ipaddress.ip_network("100.64.0.0/10")


def public_address(ip: str) -> Optional[str]:
    """ip as an address that has a place in the world, normalized; None for a private, loopback, unspecified, link-local, multicast,
    carrier-grade-NAT or unparseable one."""
    try:
        a: Any = ipaddress.ip_address((ip or "").strip().split("%", 1)[0])
    except ValueError:
        return None
    mapped = getattr(a, "ipv4_mapped", None)
    if mapped is not None:
        a = mapped
    if a.is_private or a.is_loopback or a.is_unspecified or a.is_link_local or a.is_multicast or a.is_reserved:
        return None
    if a.version == 4 and a in _CGNAT:
        return None
    return str(a)


_SHAPE = re.compile(r"^[A-Za-z][A-Za-z0-9_+\-]*(/[A-Za-z0-9_+\-]+){0,2}$")
_ZONE_NAME_MAX = 64  # the longest IANA name is 32 bytes; also bounds what a service can make the process hold
_tz_database: Optional[bool] = None


def usable_zone(name: str) -> bool:
    """A zone the tz database knows by that name (its shape alone when the host ships none); anything else is no zone."""
    global _tz_database
    if not name or name == "Local" or len(name) > _ZONE_NAME_MAX or not _SHAPE.match(name):
        return False
    if _tz_database is None:
        try:
            ZoneInfo("UTC")
            _tz_database = True
        except (ZoneInfoNotFoundError, ValueError, OSError):
            _tz_database = False
    if not _tz_database:
        return True
    try:
        ZoneInfo(name)
        return True
    except (ZoneInfoNotFoundError, ValueError, OSError):
        return False


def _ipwho(body: Dict[str, Any]) -> Tuple[str, str]:
    if body.get("success") is False:
        return "", ""
    tz = body.get("timezone")
    return str(body.get("ip") or ""), str(tz.get("id") or "") if isinstance(tz, dict) else ""


def _plain(body: Dict[str, Any]) -> Tuple[str, str]:
    tz = body.get("timezone")
    return str(body.get("ip") or ""), tz if isinstance(tz, str) else ""


# (url of the caller's own address, url for an address, how to read the answer). geojs is first: ipwho.is and ipinfo.io put some
# addresses in the wrong zone (America/Toronto for exits in Los Angeles, which sites refused).
_SOURCES: Tuple[Tuple[str, Callable[[str], str], Callable[[Dict[str, Any]], Tuple[str, str]]], ...] = (
    ("https://get.geojs.io/v1/ip/geo.json", lambda ip: "https://get.geojs.io/v1/ip/geo/" + ip + ".json", _plain),
    ("https://ipwho.is/", lambda ip: "https://ipwho.is/" + ip, _ipwho),
    ("https://ipinfo.io/json", lambda ip: "https://ipinfo.io/" + ip + "/json", _plain),
)


def _read(reply: Reply, parse: Callable[[Dict[str, Any]], Tuple[str, str]]) -> Tuple[str, str]:
    status, body = reply
    if status != 200:
        return "", ""
    try:
        doc = json.loads(body)
    except (ValueError, TypeError):
        return "", ""
    return parse(doc) if isinstance(doc, dict) else ("", "")


class _Lookup:
    """One lookup: the plan (which URL next), and what each answer adds. Sync and async drivers share it."""

    def __init__(self, ip: str) -> None:
        self.asked = public_address(ip) if ip and ip.strip() else None
        self.refused = bool(ip and ip.strip()) and self.asked is None
        self.out = Exit(ip=self.asked or "")

    def urls(self) -> List[Tuple[str, Callable[[Dict[str, Any]], Tuple[str, str]]]]:
        if self.refused:
            return []
        return [((at(self.asked) if self.asked else own), parse) for own, at, parse in _SOURCES]

    def accept(self, got_ip: str, zone: str) -> bool:
        """Takes one service's answer; True when it names a zone and the lookup is done."""
        seen = public_address(got_ip)
        if seen is not None:
            if self.asked is not None:
                if seen != self.asked:
                    return False  # it answered about another address
            else:
                self.out = Exit(ip=seen, zone=self.out.zone)
        elif self.asked is None:
            return False  # the exit's own answer without a public address is no answer
        if usable_zone(zone):
            self.out = Exit(ip=self.out.ip, zone=zone)
            return True
        return False


def lookup_exit(get: Getter, ip: str = "") -> Exit:
    """Finds out where the exit behind get leaves from. With ip empty each service is asked for the zone of the address the request
    comes from (one request: the address and its zone); with ip set it is asked about that address, and an ip that has no place
    (private, loopback, not an address) is not looked up at all. A service that answers for another address than the one asked about,
    or a zone no tz database knows, counts as no answer. The first service with a zone wins; when none has one, the result holds
    the address learned on the way (if any) and no zone. get(url, timeout) makes one GET through the exit and must give up after timeout
    seconds; a failure of any kind is no answer."""
    plan = _Lookup(ip)
    for url, parse in plan.urls():
        try:
            got_ip, zone = _read(get(url, EXIT_LOOKUP_TIMEOUT), parse)
        except Exception:
            continue
        if plan.accept(got_ip, zone):
            break
    return plan.out


async def alookup_exit(get: AsyncGetter, ip: str = "") -> Exit:
    """lookup_exit for asyncio: get is awaited, and each request is cut at EXIT_LOOKUP_TIMEOUT."""
    plan = _Lookup(ip)
    for url, parse in plan.urls():
        try:
            got_ip, zone = _read(await asyncio.wait_for(get(url, EXIT_LOOKUP_TIMEOUT), EXIT_LOOKUP_TIMEOUT), parse)
        except asyncio.CancelledError:
            raise
        except Exception:
            continue
        if plan.accept(got_ip, zone):
            break
    return plan.out


_CAPACITY = 4096  # addresses, two generations of half each
_FOUND_TTL = 24 * 3600.0
_MISS_TTL = 300.0
_NAME_LIMIT = 1024  # interned zone names: the tz database has about 600


class _Flight:
    """One request in progress for one address. done holds the zone it kept ("" = nothing placed it) or None when it ended early."""

    __slots__ = ("done",)

    def __init__(self) -> None:
        self.done: "Future[Optional[str]]" = Future()


def _wait_limit() -> float:
    """The longest a lookup can take when its request function honours the timeout it is given: a waiter gives up after it."""
    return len(_SOURCES) * EXIT_LOOKUP_TIMEOUT + 1.0


class ExitCache:
    """The memory of addresses this process has placed, shared by every session (sync and async, any thread or event loop).

    An address does not move between time zones, and a lookup is a request through the caller's own exit to up to three free
    services, so the zone of an exit address is looked up once.

    * The key is the exit ADDRESS, normalized (``public_address``), never the proxy or the transport: a rotating gateway is a
      different address per session.
    * Memory is bounded by construction: ``capacity`` addresses (4096) in two generations of half each. New answers go into the
      current one; when it is full it becomes the old one and a fresh one starts. A lookup reads the current one, then the old one,
      and a hit in the old one is promoted, so what is used stays and what is not falls out after one more half. No list, no
      per-entry bookkeeping, nothing that grows with the number of sessions. A full cache holds a few hundred KB.
    * An answer is kept 24 hours, "no service could place it" five minutes (a service that was down must not blind the address for
      long, and a miss never replaces a zone that is still fresh).
    * An answer that came while the caller was being cancelled (an asyncio cancellation, an exception that ended the request) is
      never kept: it says nothing about the address.
    * Concurrent lookups of one address, from threads and tasks of any loop, share one request. The flight ends the moment its
      request does, whatever way it ends; a waiter whose leader ended early asks for itself, once.
    * Zone names are interned in a table bounded by ``_NAME_LIMIT``, so a thousand addresses in one zone hold one string.

    A hit takes the lock for a dict read and builds no container.
    """

    def __init__(self, capacity: int = _CAPACITY, clock: Callable[[], float] = time.monotonic) -> None:
        self._lock = threading.Lock()
        self._half = max(capacity // 2, 1)
        self._clock = clock
        self._cur: Dict[str, Tuple[str, float]] = {}  # address -> (zone, expires); zone "" = nothing placed it
        self._old: Dict[str, Tuple[str, float]] = {}
        self._names: Dict[str, str] = {}
        self._flights: Dict[str, _Flight] = {}

    def _get_locked(self, addr: str) -> Optional[str]:
        """The fresh answer for addr, None when nothing fresh is known. An expired entry is dropped; one found in old is promoted."""
        now = self._clock()
        hit = self._cur.get(addr)
        if hit is not None:
            if hit[1] > now:
                return hit[0]
            del self._cur[addr]
            return None
        hit = self._old.pop(addr, None)
        if hit is not None and hit[1] > now:
            self._put_locked(addr, hit)  # used: it stays
            return hit[0]
        return None

    def _put_locked(self, addr: str, entry: Tuple[str, float]) -> None:
        if addr not in self._cur and len(self._cur) >= self._half:
            self._old, self._cur = self._cur, {}
        self._cur[addr] = entry

    def _store_locked(self, addr: str, zone: str) -> str:
        """Keeps zone ("" = nothing placed it) for addr; returns the zone the cache holds for it afterwards: a miss does not replace a
        zone that is still fresh."""
        ttl = _FOUND_TTL
        if not zone:
            known = self._get_locked(addr)
            if known:
                return known
            ttl = _MISS_TTL
        zone = self._intern(zone)
        self._put_locked(addr, (zone, self._clock() + ttl))
        return zone

    def _intern(self, zone: str) -> str:
        shared = self._names.get(zone)
        if shared is not None:
            return shared
        if zone and len(self._names) < _NAME_LIMIT:
            self._names[zone] = zone
        return zone

    def learn(self, addr: str, zone: str) -> str:
        """Keeps what asking the exit itself found out about addr (the address was unknown until the exit said it, so no lookup could
        have been skipped, but the next session that knows the address can). Returns the zone to report: the one found, or, when none
        was, the one an earlier answer found."""
        with self._lock:
            return self._store_locked(addr, zone)

    def _end(self, addr: str, flight: _Flight, answer: Optional[str]) -> str:
        """Ends the leader's flight: keeps the answer (None = the request ended early: nothing is kept) and wakes the waiters."""
        with self._lock:
            zone = None if answer is None else self._store_locked(addr, answer)
            if self._flights.get(addr) is flight:
                del self._flights[addr]
        flight.done.set_result(zone)
        return zone or ""

    def lookup(self, addr: str, ask: Callable[[], str]) -> str:
        """The zone of addr from memory, else ``ask()``'s, run once for every concurrent caller of addr and kept."""
        attempt = 0
        while True:
            with self._lock:
                zone = self._get_locked(addr)
                if zone is not None:
                    return zone
                flight = self._flights.get(addr)
                leader = flight is None
                if flight is None:
                    flight = self._flights[addr] = _Flight()
            if leader:
                answer: Optional[str] = None
                try:
                    answer = ask()
                finally:
                    zone = self._end(addr, flight, answer)
                return zone
            try:
                kept = flight.done.result(_wait_limit())
            except FutureTimeout:
                return ""  # the leader is stuck past the longest a lookup takes: this caller goes on without a zone
            if kept is not None or attempt:
                return kept or ""
            attempt += 1  # the leader ended early: ask for ourselves (once)

    async def alookup(self, addr: str, ask: Callable[[], Awaitable[str]]) -> str:
        """lookup for asyncio. A caller that is cancelled leaves its wait without touching the request."""
        attempt = 0
        while True:
            with self._lock:
                zone = self._get_locked(addr)
                if zone is not None:
                    return zone
                flight = self._flights.get(addr)
                leader = flight is None
                if flight is None:
                    flight = self._flights[addr] = _Flight()
            if leader:
                answer: Optional[str] = None
                try:
                    answer = await ask()
                finally:
                    zone = self._end(addr, flight, answer)
                return zone
            # shielded: cancelling this waiter must not cancel the flight's future, which every other waiter and the leader share
            waiting = asyncio.shield(asyncio.wrap_future(flight.done, loop=asyncio.get_running_loop()))
            try:
                kept = await asyncio.wait_for(waiting, _wait_limit())
            except asyncio.TimeoutError:
                return ""
            if kept is not None or attempt:
                return kept or ""
            attempt += 1


# The memory of placed addresses every client and session of the process shares.
EXITS = ExitCache()

# exit_zone's requests go straight from this host, with nothing in between, so each gets less than a lookup through a proxy.
_DIRECT_TIMEOUT = 1.5


def _direct_get(url: str, timeout: float) -> Reply:
    res = httpx.get(url, timeout=min(timeout, _DIRECT_TIMEOUT))
    return res.status_code, res.content


async def _adirect_get(url: str, timeout: float) -> Reply:
    async with httpx.AsyncClient() as http:
        res = await http.get(url, timeout=min(timeout, _DIRECT_TIMEOUT))
    return res.status_code, res.content


def exit_zone(ip: str) -> str:
    """The IANA zone of the address ip, "" when it has no place or no service can say: lookup_exit's services asked about that
    address directly from this host (for a caller that knows the address and not a way through the exit), remembered with the
    sessions' lookups. The Akamai and Kasada clients use it for a call without a timezone."""
    address = public_address(ip)
    if address is None:
        return ""
    return EXITS.lookup(address, lambda: lookup_exit(_direct_get, address).zone)


async def aexit_zone(ip: str) -> str:
    """exit_zone for asyncio."""
    address = public_address(ip)
    if address is None:
        return ""

    async def look() -> str:
        return (await alookup_exit(_adirect_get, address)).zone

    return await EXITS.alookup(address, look)


@dataclass
class ExitState:
    """What a session has resolved: the exit it asked through (key), the address the answer is for and the zone found."""

    done: bool = False
    key: Any = None
    ip: str = ""
    zone: str = ""
