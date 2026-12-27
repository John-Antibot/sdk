"""Akamai Bot Manager: your client fetches the page and its scripts and posts every payload itself; the API makes the payloads.

The sensor, SBSD, telemetry and telemetry-params calls form chains. The first call of a page load sends ``script`` (or
``script_hash`` once the API has seen that body); each later call sends the last result's ``context``. A new page load, and every
SBSD block page, starts a new chain. When the API no longer holds a script it answers 422 ``script_required``: the client then
sends the same call once more with ``script``, so keep passing it.

The SEC-CPT (428) challenge is computed locally, with no API call: see parse_sec_challenge.
"""

from __future__ import annotations

import hashlib
import re
from dataclasses import dataclass, field
from typing import Any, Dict, Iterator, Optional, Tuple
from urllib.parse import SplitResult, parse_qs, urljoin, urlsplit

from ._exit import aexit_zone, exit_zone
from ._http import Call, Op, _Async, _Sync
from ._sec_cpt import SecChallenge, SecCptStep, parse_sec_challenge
from .errors import ApiError, is_script_required

__all__ = [
    "Akamai",
    "AsyncAkamai",
    "PayloadResult",
    "PixelRefs",
    "PixelResult",
    "SbsdScript",
    "SecChallenge",
    "SecCptStep",
    "SensorScript",
    "parse_pixel",
    "parse_pixel_script_var",
    "parse_sbsd_script",
    "parse_sec_challenge",
    "parse_sensor_script",
    "script_hash",
]

SERVICE = "akamai"
PATH = "/v1/akamai/"


def script_hash(script: str) -> str:
    """A script's SHA-256 as ``script_hash`` takes it: the digest of its bytes in lowercase hex."""
    return hashlib.sha256(script.encode()).hexdigest()


@dataclass
class PayloadResult:
    """The answer of a chained call."""

    # The sensor_data value, the SBSD body, the telemetry header value or the get_params path.
    payload: str
    # The chain's state: send it in the next call of this chain.
    context: str = ""
    # The sec-ch-ua headers of the device. Send them with your requests to the site.
    headers: Dict[str, str] = field(default_factory=dict)
    # Continues this browser identity in the next call, also in another chain.
    session: str = ""
    # The browser the payload was made as. Post with it.
    user_agent: str = ""


@dataclass
class PixelResult:
    """The pixel script's post: send payload to post_url as application/x-www-form-urlencoded."""

    payload: str
    post_url: str
    headers: Dict[str, str] = field(default_factory=dict)
    session: str = ""
    user_agent: str = ""


def _text(data: Dict[str, Any], key: str) -> str:
    value = data.get(key)
    return value if isinstance(value, str) else ""


def _headers(data: Dict[str, Any]) -> Dict[str, str]:
    raw = data.get("headers")
    return {str(k): str(v) for k, v in raw.items()} if isinstance(raw, dict) else {}


def _present(fields: Dict[str, str]) -> Dict[str, Any]:
    """Leaves out the empty optionals."""
    return {k: v for k, v in fields.items() if v}


def _chained(
    task: str,
    fields: Dict[str, str],
    *,
    script: str,
    script_hash: str,
    context: str,
    page_url: str,
    page_html: str,
    script_url: str,
    user_agent: str,
    session: str,
) -> Op[PayloadResult]:
    """One call of a chain, naming the script by context when there is one, else by script_hash, else by its body.

    A 422 script_required is answered once by sending the body: in place of the hash, or beside the context.
    """
    if not script and not script_hash and not context:
        raise ValueError("akamai: a call needs script, script_hash or context")
    if not page_url or not script_url:
        raise ValueError("akamai: a call needs page_url and script_url")
    named = {"context": context} if context else {"scriptHash": script_hash} if script_hash else {"script": script}
    body = _present({
        **fields, **named, "pageUrl": page_url, "pageHtml": page_html, "scriptUrl": script_url,
        "userAgent": user_agent, "session": session,
    })
    return _send(PATH + task, script, body)


def _send(path: str, script: str, body: Dict[str, Any]) -> Op[PayloadResult]:
    try:
        data: Dict[str, Any] = yield Call("POST", path, body)
    except ApiError as err:
        if not script or "script" in body or not is_script_required(err):
            raise
        again = {k: v for k, v in body.items() if k != "scriptHash"}
        again["script"] = script
        data = yield Call("POST", path, again)
    if not _text(data, "payload"):
        raise ValueError("akamai: the API answered without a payload")
    return PayloadResult(
        payload=_text(data, "payload"),
        context=_text(data, "context"),
        headers=_headers(data),
        session=_text(data, "session"),
        user_agent=_text(data, "userAgent"),
    )


def _require(what: str, **values: str) -> None:
    if not all(values.values()):
        raise ValueError(f"akamai: {what} needs {', '.join(values)}")


def _pixel(body: Dict[str, Any]) -> Op[PixelResult]:
    data: Dict[str, Any] = yield Call("POST", PATH + "pixel", body)
    if not _text(data, "payload") or not _text(data, "postUrl"):
        raise ValueError("akamai: the API answered without a payload")
    return PixelResult(
        payload=_text(data, "payload"),
        post_url=_text(data, "postUrl"),
        headers=_headers(data),
        session=_text(data, "session"),
        user_agent=_text(data, "userAgent"),
    )


def _pixel_body(
    *, script: str, html_var: str, script_var: str, script_url: str, page_url: str, user_agent: str, ip: str,
    accept_language: str, session: str, timezone: str,
) -> Dict[str, Any]:
    _require("a pixel", script=script, html_var=html_var, script_url=script_url, page_url=page_url, ip=ip, accept_language=accept_language)
    return _present({
        "script": script, "htmlVar": html_var, "scriptVar": script_var, "scriptUrl": script_url, "pageUrl": page_url,
        "userAgent": user_agent, "ip": ip, "acceptLanguage": accept_language, "session": session, "timezone": timezone,
    })


def _sensor(*, ip: str, accept_language: str, abck: str, bmsz: str, version: str, timezone: str, **chain: str) -> Op[PayloadResult]:
    _require("a sensor", ip=ip, accept_language=accept_language, abck=abck, bmsz=bmsz)
    fields = {"ip": ip, "acceptLanguage": accept_language, "abck": abck, "bmsz": bmsz, "version": version, "timezone": timezone}
    return _chained("sensor", fields, **chain)


def _sbsd(*, ip: str, accept_language: str, uuid: str, o: str, timezone: str, **chain: str) -> Op[PayloadResult]:
    _require("sbsd", ip=ip, accept_language=accept_language, uuid=uuid, o=o)
    fields = {"ip": ip, "acceptLanguage": accept_language, "uuid": uuid, "o": o, "timezone": timezone}
    return _chained("sbsd", fields, **chain)


def _telemetry(*, ip: str, accept_language: str, abck: str, bmsz: str, j: str, version: str, timezone: str, **chain: str) -> Op[PayloadResult]:
    _require("telemetry", ip=ip, accept_language=accept_language, abck=abck, bmsz=bmsz)
    fields = {"ip": ip, "acceptLanguage": accept_language, "abck": abck, "bmsz": bmsz, "j": j, "version": version, "timezone": timezone}
    return _chained("telemetry", fields, **chain)


class Akamai(_Sync):
    """Akamai client: fetch and post with your client; this makes what you post.

    Every chained call takes ``page_url``, ``script_url`` and ``script``, ``script_hash`` or ``context``; optionally
    ``page_html``, ``user_agent`` (Chrome 157 or 158 on macOS; left out, the service picks one and the result says which),
    ``session`` and, where a call posts from ``ip``, ``timezone``: the IANA zone of that address. Left out, the client looks it up
    (free geolocation services, asked directly, once per address; ``no_exit_zone=True`` turns that off) and the API places the
    address when the client cannot.
    """

    _service = SERVICE
    _default_timeout = 60.0

    def __init__(self, api_key: str, *, no_exit_zone: bool = False, **options: Any) -> None:
        super().__init__(api_key, **options)
        self._no_exit_zone = no_exit_zone

    def _zone(self, timezone: str, ip: str) -> str:
        """The caller's timezone, else that of the address the payload is posted from; "" leaves the API to place it."""
        if timezone or self._no_exit_zone:
            return timezone
        return exit_zone(ip)

    def generate_sensor(
        self, *, page_url: str, script_url: str, ip: str, accept_language: str, abck: str, bmsz: str, script: str = "",
        script_hash: str = "", context: str = "", page_html: str = "", user_agent: str = "", version: str = "", session: str = "",
        timezone: str = "",
    ) -> PayloadResult:
        """The next sensor_data. Post {"sensor_data": payload} to script_url as text/plain;charset=UTF-8."""
        return self._run(_sensor(
            timezone=self._zone(timezone, ip),
            ip=ip, accept_language=accept_language, abck=abck, bmsz=bmsz, version=version, script=script, script_hash=script_hash,
            context=context, page_url=page_url, page_html=page_html, script_url=script_url, user_agent=user_agent, session=session,
        ))

    def generate_sbsd(
        self, *, page_url: str, script_url: str, ip: str, accept_language: str, uuid: str, o: str, script: str = "",
        script_hash: str = "", context: str = "", page_html: str = "", user_agent: str = "", session: str = "",
        timezone: str = "",
    ) -> PayloadResult:
        """The next SBSD body. Post {"body": payload} as application/json to script_url without its query (keep ?t=...)."""
        return self._run(_sbsd(
            timezone=self._zone(timezone, ip),
            ip=ip, accept_language=accept_language, uuid=uuid, o=o, script=script, script_hash=script_hash, context=context,
            page_url=page_url, page_html=page_html, script_url=script_url, user_agent=user_agent, session=session,
        ))

    def generate_telemetry(
        self, *, page_url: str, script_url: str, ip: str, accept_language: str, abck: str, bmsz: str, script: str = "",
        script_hash: str = "", context: str = "", page_html: str = "", user_agent: str = "", j: str = "", version: str = "",
        session: str = "",
        timezone: str = "",
    ) -> PayloadResult:
        """A whole Akamai-BM-Telemetry header value (version 3 scripts). Make one for every protected request."""
        return self._run(_telemetry(
            timezone=self._zone(timezone, ip),
            ip=ip, accept_language=accept_language, abck=abck, bmsz=bmsz, j=j, version=version, script=script,
            script_hash=script_hash, context=context, page_url=page_url, page_html=page_html, script_url=script_url,
            user_agent=user_agent, session=session,
        ))

    def telemetry_params(
        self, *, page_url: str, script_url: str, script: str = "", script_hash: str = "", context: str = "", page_html: str = "",
        user_agent: str = "", accept_language: str = "", session: str = "",
    ) -> PayloadResult:
        """The path and query of the script's get_params request, as payload. Free.

        GET it on the site and pass the j of the answer, with this result's context, to generate_telemetry.
        """
        return self._run(_chained(
            "telemetry-params", {"acceptLanguage": accept_language}, script=script, script_hash=script_hash, context=context,
            page_url=page_url, page_html=page_html, script_url=script_url, user_agent=user_agent, session=session,
        ))

    def generate_pixel(
        self, *, script: str, html_var: str, script_url: str, page_url: str, ip: str, accept_language: str, user_agent: str = "",
        script_var: str = "", session: str = "",
        timezone: str = "",
    ) -> PixelResult:
        """The pixel script's post. script_var is accepted and not needed: the script computes it itself."""
        return self._run(_pixel(_pixel_body(
            timezone=self._zone(timezone, ip),
            script=script, html_var=html_var, script_var=script_var, script_url=script_url, page_url=page_url,
            user_agent=user_agent, ip=ip, accept_language=accept_language, session=session,
        )))


class AsyncAkamai(_Async):
    """Akamai client for asyncio; see Akamai."""

    _service = SERVICE
    _default_timeout = 60.0

    def __init__(self, api_key: str, *, no_exit_zone: bool = False, **options: Any) -> None:
        super().__init__(api_key, **options)
        self._no_exit_zone = no_exit_zone

    async def _zone(self, timezone: str, ip: str) -> str:
        """The caller's timezone, else that of the address the payload is posted from; "" leaves the API to place it."""
        if timezone or self._no_exit_zone:
            return timezone
        return await aexit_zone(ip)

    async def generate_sensor(
        self, *, page_url: str, script_url: str, ip: str, accept_language: str, abck: str, bmsz: str, script: str = "",
        script_hash: str = "", context: str = "", page_html: str = "", user_agent: str = "", version: str = "", session: str = "",
        timezone: str = "",
    ) -> PayloadResult:
        return await self._run(_sensor(
            timezone=await self._zone(timezone, ip),
            ip=ip, accept_language=accept_language, abck=abck, bmsz=bmsz, version=version, script=script, script_hash=script_hash,
            context=context, page_url=page_url, page_html=page_html, script_url=script_url, user_agent=user_agent, session=session,
        ))

    async def generate_sbsd(
        self, *, page_url: str, script_url: str, ip: str, accept_language: str, uuid: str, o: str, script: str = "",
        script_hash: str = "", context: str = "", page_html: str = "", user_agent: str = "", session: str = "",
        timezone: str = "",
    ) -> PayloadResult:
        return await self._run(_sbsd(
            timezone=await self._zone(timezone, ip),
            ip=ip, accept_language=accept_language, uuid=uuid, o=o, script=script, script_hash=script_hash, context=context,
            page_url=page_url, page_html=page_html, script_url=script_url, user_agent=user_agent, session=session,
        ))

    async def generate_telemetry(
        self, *, page_url: str, script_url: str, ip: str, accept_language: str, abck: str, bmsz: str, script: str = "",
        script_hash: str = "", context: str = "", page_html: str = "", user_agent: str = "", j: str = "", version: str = "",
        session: str = "",
        timezone: str = "",
    ) -> PayloadResult:
        return await self._run(_telemetry(
            timezone=await self._zone(timezone, ip),
            ip=ip, accept_language=accept_language, abck=abck, bmsz=bmsz, j=j, version=version, script=script,
            script_hash=script_hash, context=context, page_url=page_url, page_html=page_html, script_url=script_url,
            user_agent=user_agent, session=session,
        ))

    async def telemetry_params(
        self, *, page_url: str, script_url: str, script: str = "", script_hash: str = "", context: str = "", page_html: str = "",
        user_agent: str = "", accept_language: str = "", session: str = "",
    ) -> PayloadResult:
        return await self._run(_chained(
            "telemetry-params", {"acceptLanguage": accept_language}, script=script, script_hash=script_hash, context=context,
            page_url=page_url, page_html=page_html, script_url=script_url, user_agent=user_agent, session=session,
        ))

    async def generate_pixel(
        self, *, script: str, html_var: str, script_url: str, page_url: str, ip: str, accept_language: str, user_agent: str = "",
        script_var: str = "", session: str = "",
        timezone: str = "",
    ) -> PixelResult:
        return await self._run(_pixel(_pixel_body(
            timezone=await self._zone(timezone, ip),
            script=script, html_var=html_var, script_var=script_var, script_url=script_url, page_url=page_url,
            user_agent=user_agent, ip=ip, accept_language=accept_language, session=session,
        )))


# Page parsing. Pure string work: no script runs here.

_SCRIPT_TAG = re.compile(r"<script\b([^>]*)>", re.IGNORECASE | re.ASCII)
_SRC = re.compile(r"""\bsrc\s*=\s*["']([^"']+)["']""", re.IGNORECASE | re.ASCII)
_UUID = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")
_PIXEL_PATH = re.compile(r"/akam/[0-9]+/([A-Za-z0-9_-]+)\Z")
_PIXEL_VAR = re.compile(r'bazadebezolkohpepadr\s*=\s*"?([0-9]+)"?', re.ASCII)
_PIXEL_INDEX = re.compile(r"\bg=_\[([0-9]+)\]", re.ASCII)
_PIXEL_STRING = re.compile(r'\s*"((?:[^"\\]|\\.)*)"\s*,?', re.ASCII)
_ESCAPE = re.compile(r"\\(?:x([0-9a-fA-F]{2})|u([0-9a-fA-F]{4})|(.))")


@dataclass
class SensorScript:
    # path (and query, normally none)
    path: str
    # absolute
    url: str


@dataclass
class SbsdScript:
    # path without query: payloads post here (plus ?t= on a hard block)
    path: str
    # the absolute src, query included
    url: str
    # the v parameter
    uuid: str
    # the t parameter: non-empty on a hard challenge
    t: str


@dataclass
class PixelRefs:
    # the bazadebezolkohpepadr value
    html_var: str
    # absolute .../akam/<n>/<id>
    script_url: str
    # absolute .../akam/<n>/pixel_<id>
    post_url: str


def _script_tags(html: str, page_url: str) -> Iterator[Tuple[SplitResult, bool]]:
    """Each script src of the page, resolved against it, with whether its tag defers."""
    for tag in _SCRIPT_TAG.finditer(html):
        src = _SRC.search(tag.group(1))
        if not src:
            continue
        try:
            url = urlsplit(urljoin(page_url, src.group(1).replace("&amp;", "&")))
        except ValueError:
            continue
        yield url, "defer" in tag.group(1).lower()


def _query(url: SplitResult, name: str) -> str:
    return parse_qs(url.query).get(name, [""])[0]


def parse_sensor_script(html: str, page_url: str) -> Optional[SensorScript]:
    """The sensor script: a script src with no uuid query, no .js suffix and at least four path segments, pixel excluded.

    Tags without defer win, and among equals the last. A page can carry a second look-alike script: when the body you fetch is
    not Akamai's, try the other.
    """
    best: Optional[SplitResult] = None
    best_deferred = True
    for url, deferred in _script_tags(html, page_url):
        if _PIXEL_PATH.search(url.path) or _UUID.fullmatch(_query(url, "v")) or url.path.lower().endswith(".js"):
            continue
        if len([s for s in url.path.split("/") if s]) < 4:
            continue
        if best is None or not deferred or best_deferred:
            best, best_deferred = url, deferred
    if best is None:
        return None
    return SensorScript(path=best.path + (f"?{best.query}" if best.query else ""), url=best.geturl())


def parse_sbsd_script(html: str, page_url: str) -> Optional[SbsdScript]:
    """The SBSD script: its src carries ?v=<uuid>."""
    for url, _ in _script_tags(html, page_url):
        uuid = _query(url, "v")
        if _UUID.fullmatch(uuid):
            return SbsdScript(path=url.path, url=url.geturl(), uuid=uuid, t=_query(url, "t"))
    return None


def parse_pixel(html: str, page_url: str) -> Optional[PixelRefs]:
    """The pixel's HTML var and its script and post URLs."""
    var = _PIXEL_VAR.search(html)
    if not var:
        return None
    for url, _ in _script_tags(html, page_url):
        match = _PIXEL_PATH.search(url.path)
        if not match:
            continue
        ident = match.group(1)
        post = url._replace(path=url.path[: -len(ident)] + "pixel_" + ident)
        return PixelRefs(html_var=var.group(1), script_url=url.geturl(), post_url=post.geturl())
    return None


def _unescape(match: "re.Match[str]") -> str:
    hexed = match.group(1) or match.group(2)
    if hexed:
        return chr(int(hexed, 16))
    char = match.group(3)
    return {"n": "\n", "r": "\r", "t": "\t"}.get(char, char)


def parse_pixel_script_var(script: str) -> Optional[str]:
    """The pixel payload's u value, from the pixel script: the string g=_[N] takes from var _=["…",…]."""
    index = _PIXEL_INDEX.search(script)
    start = script.find("var _=[")
    if not index or start < 0:
        return None
    n, at = int(index.group(1)), start + len("var _=[")
    while True:
        literal = _PIXEL_STRING.match(script, at)
        if not literal:
            return None
        if n == 0:
            return _ESCAPE.sub(_unescape, literal.group(1)) or None
        n, at = n - 1, literal.end()
