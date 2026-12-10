"""Where a DataDome session leaves from: the zone of its exit, found through the caller's own transport.

The browser a payload describes sits where its exit address is: the zone it reports (Intl's time zone, the clock's UTC offset, the date
strings) is checked against the address that posts it, and a session that leaves from the UK and reports America/Chicago is answered
t=bv by the interstitial. The service draws a US zone for a session it is told nothing about, so a caller whose exits are anywhere else
names the zone of its exit: ``timezone``, or what ``Session.resolve_exit`` finds out for it.

``lookup_exit`` asks free geolocation services (ipwho.is, then get.geojs.io, then ipinfo.io), over HTTPS, THROUGH THE CALLER'S OWN EXIT,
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
from dataclasses import dataclass
from typing import Any, Awaitable, Callable, Dict, List, Optional, Tuple, Union
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

__all__ = ["EXIT_LOOKUP_TIMEOUT", "Exit", "lookup_exit", "alookup_exit"]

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
_tz_database: Optional[bool] = None


def usable_zone(name: str) -> bool:
    """A zone the tz database knows by that name (its shape alone when the host ships none); anything else is no zone."""
    global _tz_database
    if not name or name == "Local" or not _SHAPE.match(name):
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


# (url of the caller's own address, url for an address, how to read the answer)
_SOURCES: Tuple[Tuple[str, Callable[[str], str], Callable[[Dict[str, Any]], Tuple[str, str]]], ...] = (
    ("https://ipwho.is/", lambda ip: "https://ipwho.is/" + ip, _ipwho),
    ("https://get.geojs.io/v1/ip/geo.json", lambda ip: "https://get.geojs.io/v1/ip/geo/" + ip + ".json", _plain),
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


_MISS_TTL = 300.0
_CACHE_MAX = 4096


class ExitCache:
    """A client's memory of addresses it has placed: a zone is kept, an address no service could place is kept for five minutes so a
    burst of sessions does not ask again and again."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._m: Dict[str, Tuple[str, float]] = {}

    def get(self, ip: str) -> Optional[str]:
        with self._lock:
            hit = self._m.get(ip)
        if hit is None or (not hit[0] and time.monotonic() - hit[1] > _MISS_TTL):
            return None
        return hit[0]

    def put(self, ip: str, zone: str) -> None:
        with self._lock:
            if len(self._m) >= _CACHE_MAX:
                self._m = {}
            self._m[ip] = (zone, time.monotonic())


@dataclass
class ExitState:
    """What a session has resolved: the exit it asked through (key), the address the answer is for and the zone found."""

    done: bool = False
    key: Any = None
    ip: str = ""
    zone: str = ""
