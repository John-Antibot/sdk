"""Amazon sign-in: the parts that need John Antibot's compute, the answers to Amazon's two browser checks (RXC, and AWS WAF's
challenge) and the sign-in form's metadata1.

Your client makes every request to Amazon and reads its pages; the password, the 2FA key and the email are never sent to the API.
"""

from __future__ import annotations

import base64
from dataclasses import dataclass, field
from functools import cached_property
from typing import Any, Dict, List, Optional, Sequence, Set

from ._http import Call, Op, _Async, _Sync
from .akamai import script_hash
from .errors import ApiError, is_script_required

__all__ = [
    "Amazon",
    "AsyncAmazon",
    "Cmc",
    "Field",
    "Goku",
    "MetadataResult",
    "RxcResult",
    "Scripts",
    "WafResult",
    "script_hash",
]

SERVICE = "amazon"
PATH = "/v1/amazon/"


@dataclass
class Scripts:
    """What a page loads: the script URLs and the hash of each inline script."""

    urls: List[str] = field(default_factory=list)
    inline_hashes: List[int] = field(default_factory=list)


@dataclass
class Field:
    """One input of a form. It carries no value: the number of characters typed, and for the email their checksum."""

    # The input's id on the page.
    id: str
    # The number of characters typed, 0 for an input you did not touch.
    length: int = 0
    # The input's type attribute, when it is not text, password or email: tel.
    type: str = ""
    # The CRC32 of the email, in 8 hex digits. Send one for no other input.
    checksum: str = ""


@dataclass
class MetadataResult:
    """The answer of a metadata call."""

    # The value of the form's metadata1 field.
    metadata1: str
    # How long after loading the page the payload says the form was sent. Wait that long before you post.
    wait_ms: int = 0
    # The machine the payload was made as. Send it in the next call.
    session: str = ""
    # The client hints of that machine. Send them with your requests to Amazon.
    headers: Dict[str, str] = field(default_factory=dict)


@dataclass
class Goku:
    """window.gokuProps of a challenge page (status 202)."""

    key: str
    iv: str
    context: str


@dataclass
class WafResult:
    """What to post to <directory of challenge.js>/<path>?region=<inputs["challenge"]["region"]>. The reply of that post is
    {"token": ...}, the aws-waf-token cookie; when it has "inputs" instead, call waf with them."""

    path: str
    content_type: str
    body: bytes
    # How long the challenge should seem to have taken. Wait that long before you post.
    wait_ms: int = 0
    session: str = ""
    headers: Dict[str, str] = field(default_factory=dict)


@dataclass
class Cmc:
    """A page whose cookie cmc you want: what Amazon's latency script keeps of the visitor's mouse, clicks and scrolling on it.

    Set RxcResult.cmc with Domain=.amazon.com; Path=/; Max-Age=300; Secure; SameSite=Lax.
    """

    # rx.h("<NONE>" + window.ue.sid) as 8 hex digits, computed by you.
    key: str
    # The page's ue_id, 20 characters. It is not sent: the client puts it into the cookie.
    request_id: str
    # The page's ue_pty.
    page_type: str = ""
    # How long after loading the page you will send your next request. 0: a few seconds, see RxcResult.wait_ms.
    open_ms: int = 0
    # The cmc you hold. It is not sent; the result keeps it when the page would not rewrite it.
    previous: str = ""


@dataclass
class RxcResult:
    """The answer of Amazon's own browser check: url for /nojavascript, value for a page that runs the check itself."""

    # Where to go from /nojavascript, with that page as Referer.
    url: str = ""
    # The page's cookie rxc (path=/; max-age=86400, on the page's host).
    value: str = ""
    # How long after you loaded the page to go to url, to set value or to send your next request.
    wait_ms: int = 0
    session: str = ""
    # The page sets no cookie rxc (Amazon's order list).
    no_value: bool = False
    # The cookie cmc to hold when you leave the page, when you asked: a new one, or the previous you gave.
    cmc: str = ""


def _text(data: Dict[str, Any], key: str) -> str:
    value = data.get(key)
    return value if isinstance(value, str) else ""


def _number(data: Dict[str, Any], key: str) -> int:
    value = data.get(key)
    return value if isinstance(value, int) else 0


def _headers(data: Dict[str, Any]) -> Dict[str, str]:
    raw = data.get("headers")
    return {str(k): str(v) for k, v in raw.items()} if isinstance(raw, dict) else {}


def _with_request_id(cmc: str, request_id: str) -> str:
    """A cmc with the page's request id put into the 20 bytes the API left blank, after the time and "1|"."""
    value = bytearray(base64.b64decode(cmc))
    if len(value) < 26:
        raise ValueError("amazon: the API answered with a cmc that is none")
    for i, c in enumerate(request_id.encode()):
        value[6 + i] ^= c
    return base64.b64encode(value).decode()


def _post(task: str, fields: Dict[str, Any], script: str, given: str, held: Set[str]) -> Op[Dict[str, Any]]:
    """Posts a call, naming the script by the given hash, else by its own hash once the API has taken it, else by its text.

    A 422 script_required is answered once by sending the text.
    """
    body = {k: v for k, v in fields.items() if v != "" and v is not None}
    digest = script_hash(script) if script else ""
    named = given or (digest if digest in held else "")
    try:
        data: Dict[str, Any] = yield Call("POST", PATH + task, {**body, **({"scriptHash": named} if named else {"script": script})})
    except ApiError as err:
        if not named or not script or not is_script_required(err):
            raise
        held.discard(digest)
        named = ""
        data = yield Call("POST", PATH + task, {**body, "script": script})
    if not named:
        held.add(digest)
    return data


def _metadata(
    held: Set[str], *, page_url: str, script: str, script_hash: str, scripts: Optional[Scripts], fields: Sequence[Field],
    session: str, user_agent: str, timezone: str, ip: str, referrer: str, loaded_at: Optional[float],
) -> Op[MetadataResult]:
    if not page_url or not (script or script_hash):
        raise ValueError("amazon: metadata needs page_url and script or script_hash")
    scripts = scripts or Scripts()
    data = yield from _post("metadata", {
        "session": session, "userAgent": user_agent, "timezone": timezone, "ip": ip, "pageUrl": page_url, "referrer": referrer,
        "scripts": {"urls": scripts.urls, "inlineHashes": scripts.inline_hashes},
        "fields": [{k: v for k, v in (("id", f.id), ("type", f.type), ("length", f.length), ("checksum", f.checksum)) if v != ""} for f in fields],
        "loadedAt": None if loaded_at is None else round(loaded_at * 1000),
    }, script, script_hash, held)
    if not _text(data, "metadata1"):
        raise ValueError("amazon: the API answered without metadata1")
    return MetadataResult(metadata1=_text(data, "metadata1"), wait_ms=_number(data, "waitMs"), session=_text(data, "session"), headers=_headers(data))


def _waf(
    held: Set[str], *, page_url: str, goku: Goku, inputs: Dict[str, Any], script: str, script_hash: str, session: str,
    user_agent: str, timezone: str, ip: str, existing_token: str,
) -> Op[WafResult]:
    if not page_url or not (script or script_hash) or not (goku.key and goku.iv and goku.context) or not inputs:
        raise ValueError("amazon: waf needs page_url, goku, inputs and script or script_hash")
    data = yield from _post("waf", {
        "session": session, "userAgent": user_agent, "timezone": timezone, "ip": ip, "pageUrl": page_url,
        "goku": {"key": goku.key, "iv": goku.iv, "context": goku.context}, "inputs": inputs, "existingToken": existing_token,
    }, script, script_hash, held)
    if not _text(data, "path") or not _text(data, "body"):
        raise ValueError("amazon: the API answered without a body")
    return WafResult(
        path=_text(data, "path"), content_type=_text(data, "contentType"), body=base64.b64decode(_text(data, "body")),
        wait_ms=_number(data, "waitMs"), session=_text(data, "session"), headers=_headers(data),
    )


def _rxc(
    held: Set[str], *, page_url: str, script: str, script_hash: str, key: str, session: str, user_agent: str, timezone: str, ip: str,
    cmc: Optional[Cmc],
) -> Op[RxcResult]:
    if not page_url or not (script or script_hash):
        raise ValueError("amazon: rxc needs page_url and script or script_hash")
    if cmc and len(cmc.request_id.encode()) != 20:
        raise ValueError("amazon: rxc needs the page's request id (ue_id), 20 characters, for its cmc")
    # The request id and the cookie held stay here.
    page = None if cmc is None else {k: v for k, v in (
        ("key", cmc.key), ("pageType", cmc.page_type), ("openMs", cmc.open_ms), ("had", bool(cmc.previous))) if v}
    data = yield from _post("rxc", {
        "session": session, "userAgent": user_agent, "timezone": timezone, "ip": ip, "pageUrl": page_url, "key": key, "cmc": page,
    }, script, script_hash, held)
    no_value = data.get("noValue") is True
    if not _text(data, "url") and not _text(data, "value") and not no_value:
        raise ValueError("amazon: the API answered without a url or a value")
    held_cmc = ""
    if cmc:
        held_cmc = _with_request_id(_text(data, "cmc"), cmc.request_id) if _text(data, "cmc") else cmc.previous
    return RxcResult(
        url=_text(data, "url"), value=_text(data, "value"), wait_ms=_number(data, "waitMs"), session=_text(data, "session"),
        no_value=no_value, cmc=held_cmc,
    )


class _Held:
    @cached_property
    def _held(self) -> Set[str]:
        """The hashes of the scripts the API has taken. A script changes a few times a day at most."""
        return set()


class Amazon(_Held, _Sync):
    """Amazon client: fetch and post with your client; this makes the answers to Amazon's browser checks and metadata1.

    Keep passing ``script``: it is sent once, then only its hash until the API asks for it again. ``session`` keeps one machine;
    ``timezone`` is the zone of the exit, or set ``ip``, its address. ``loaded_at`` is time.time() when you got the page.
    """

    _service = SERVICE
    _default_timeout = 60.0

    def rxc(
        self, *, page_url: str, script: str = "", script_hash: str = "", key: str = "", session: str = "", user_agent: str = "",
        timezone: str = "", ip: str = "", cmc: Optional[Cmc] = None,
    ) -> RxcResult:
        """Amazon's own browser check: the url that passes it, or the value of a page's rxc cookie.

        script is every rx.ex64("...","load") call of the page, joined by "\\n". For a page that runs the check itself, pass key,
        rx.h(user_agent + window.rx.sid) as 8 hex digits, computed by you, and timezone or ip. cmc asks for the page's cookie
        cmc too, for a page that loads LatencyInteractiveAsset.
        """
        return self._run(_rxc(
            self._held, page_url=page_url, script=script, script_hash=script_hash, key=key, session=session, user_agent=user_agent,
            timezone=timezone, ip=ip, cmc=cmc,
        ))

    def metadata(
        self, *, page_url: str, script: str = "", script_hash: str = "", scripts: Optional[Scripts] = None,
        fields: Sequence[Field] = (), session: str = "", user_agent: str = "", timezone: str = "", ip: str = "", referrer: str = "",
        loaded_at: Optional[float] = None,
    ) -> MetadataResult:
        """The metadata1 of one post of a sign-in form. scripts is what the page loads; fields are the form's inputs, in page order."""
        return self._run(_metadata(
            self._held, page_url=page_url, script=script, script_hash=script_hash, scripts=scripts, fields=fields, session=session,
            user_agent=user_agent, timezone=timezone, ip=ip, referrer=referrer, loaded_at=loaded_at,
        ))

    def waf(
        self, *, page_url: str, goku: Goku, inputs: Dict[str, Any], script: str = "", script_hash: str = "", session: str = "",
        user_agent: str = "", timezone: str = "", ip: str = "", existing_token: str = "",
    ) -> WafResult:
        """The answer to an AWS WAF challenge. goku is the page's window.gokuProps, inputs the reply of the challenge's /inputs."""
        return self._run(_waf(
            self._held, page_url=page_url, goku=goku, inputs=inputs, script=script, script_hash=script_hash, session=session,
            user_agent=user_agent, timezone=timezone, ip=ip, existing_token=existing_token,
        ))


class AsyncAmazon(_Held, _Async):
    """Amazon client for asyncio; see Amazon."""

    _service = SERVICE
    _default_timeout = 60.0

    async def rxc(
        self, *, page_url: str, script: str = "", script_hash: str = "", key: str = "", session: str = "", user_agent: str = "",
        timezone: str = "", ip: str = "", cmc: Optional[Cmc] = None,
    ) -> RxcResult:
        return await self._run(_rxc(
            self._held, page_url=page_url, script=script, script_hash=script_hash, key=key, session=session, user_agent=user_agent,
            timezone=timezone, ip=ip, cmc=cmc,
        ))

    async def metadata(
        self, *, page_url: str, script: str = "", script_hash: str = "", scripts: Optional[Scripts] = None,
        fields: Sequence[Field] = (), session: str = "", user_agent: str = "", timezone: str = "", ip: str = "", referrer: str = "",
        loaded_at: Optional[float] = None,
    ) -> MetadataResult:
        return await self._run(_metadata(
            self._held, page_url=page_url, script=script, script_hash=script_hash, scripts=scripts, fields=fields, session=session,
            user_agent=user_agent, timezone=timezone, ip=ip, referrer=referrer, loaded_at=loaded_at,
        ))

    async def waf(
        self, *, page_url: str, goku: Goku, inputs: Dict[str, Any], script: str = "", script_hash: str = "", session: str = "",
        user_agent: str = "", timezone: str = "", ip: str = "", existing_token: str = "",
    ) -> WafResult:
        return await self._run(_waf(
            self._held, page_url=page_url, goku=goku, inputs=inputs, script=script, script_hash=script_hash, session=session,
            user_agent=user_agent, timezone=timezone, ip=ip, existing_token=existing_token,
        ))
