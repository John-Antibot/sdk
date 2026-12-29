"""PerimeterX (HUMAN). ``sensor`` and ``captcha`` are for a client that sends the requests itself: each call is one round and
answers with the requests to send next."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Sequence

from . import _jobs
from ._http import Call, Op, _Async, _Sync
from .errors import ApiError, JohnAntibotError, is_script_required

__all__ = [
    "Answer",
    "AsyncPerimeterX",
    "PerimeterX",
    "Request",
    "RoundResult",
]

SERVICE = "perimeterx"
PATH = "/v1/perimeterx/"


@dataclass
class Answer:
    """The response to a request marked ``await_body``, or the body of a script the page loads.

    ``n`` is the request's ``n``; leave it out for the body of a script, which ``url`` names. An empty ``body`` with no ``status``
    says the fetch failed, and the round asks for the request again."""

    n: Optional[int] = None
    url: str = ""
    body: str = ""
    status: int = 0
    content_type: str = ""


@dataclass
class Request:
    """One request for your client to send."""

    method: str
    url: str
    n: int = 0  # the request's number: ``n`` of its answer
    kind: str = ""  # script, iframe, img, xhr, fetch, beacon or webrtc
    id: str = ""
    role: str = ""
    body: str = ""
    content_type: str = ""
    headers: Dict[str, str] = field(default_factory=dict)
    at_ms: int = 0  # when to send it, from the round's start
    await_body: bool = False  # send its response body in the next round


@dataclass
class RoundResult:
    """One round: send requests in order, then, unless done, call again."""

    requests: List[Request]
    context: str  # the chain's state: send it in the next round
    done: bool = False
    suspended: bool = False
    cookies: Dict[str, str] = field(default_factory=dict)  # what the page's script set that it can read, such as _px3
    storage: Dict[str, str] = field(default_factory=dict)  # send as local_storage in this device's next chain
    headers: Dict[str, str] = field(default_factory=dict)  # the client hints of the device
    session: str = ""
    user_agent: str = ""
    app_id: str = ""


def _strings(value: Any) -> Dict[str, str]:
    return {str(k): str(v) for k, v in value.items()} if isinstance(value, dict) else {}


def _request(data: Dict[str, Any]) -> Request:
    t = _jobs.text
    return Request(
        method=t(data, "method"),
        url=t(data, "url"),
        n=_jobs.number(data, "n"),
        kind=t(data, "kind"),
        id=t(data, "id"),
        role=t(data, "role"),
        body=t(data, "body"),
        content_type=t(data, "contentType"),
        headers=_strings(data.get("headers")),
        at_ms=_jobs.number(data, "atMs"),
        await_body=data.get("await") is True,
    )


def _present(fields: Dict[str, Any]) -> Dict[str, Any]:
    """Leaves out the empty optionals."""
    return {k: v for k, v in fields.items() if v}


def _answer(a: Answer) -> Dict[str, Any]:
    out: Dict[str, Any] = {"body": a.body, **_present({"url": a.url, "status": a.status, "contentType": a.content_type})}
    if a.n is not None:  # 0 is a request's number too
        out["n"] = a.n
    return out


def _round(
    task: str,
    page_url: str,
    script_url: str,
    ip: str,
    accept_language: str,
    script: str,
    script_hash: str,
    context: str,
    page_html: str,
    app_id: str,
    uuid: str,
    vid: str,
    user_agent: str,
    session: str,
    dwell_ms: int,
    answers: Sequence[Answer],
    cookies: Optional[Dict[str, str]],
    local_storage: Optional[Dict[str, str]],
) -> Op[RoundResult]:
    """A 422 script_required is answered once by sending the script: in place of the hash, or beside the context."""
    if not script and not script_hash and not context:
        raise ValueError("perimeterx: a round needs script, script_hash or context")
    if not page_url or not script_url or not ip or not accept_language:
        raise ValueError("perimeterx: a round needs page_url, script_url, ip and accept_language")
    named = {"context": context} if context else {"scriptHash": script_hash} if script_hash else {"script": script}
    body = _present({
        **named, "pageUrl": page_url, "pageHtml": page_html, "scriptUrl": script_url, "appId": app_id, "uuid": uuid, "vid": vid,
        "userAgent": user_agent, "ip": ip, "acceptLanguage": accept_language, "session": session, "dwellMs": dwell_ms,
        "answers": [_answer(a) for a in answers], "cookies": cookies, "localStorage": local_storage,
    })
    try:
        data: Dict[str, Any] = yield Call("POST", PATH + task, body)
    except ApiError as err:
        if not script or "script" in body or not is_script_required(err):
            raise
        again = {k: v for k, v in body.items() if k != "scriptHash"}
        again["script"] = script
        data = yield Call("POST", PATH + task, again)
    t = _jobs.text
    if not t(data, "context"):
        raise JohnAntibotError("perimeterx: the API answered without a context")
    requests = data.get("requests")
    return RoundResult(
        requests=[_request(r) for r in requests if isinstance(r, dict)] if isinstance(requests, list) else [],
        context=t(data, "context"),
        done=data.get("done") is True,
        suspended=data.get("suspended") is True,
        cookies=_strings(data.get("cookies")),
        storage=_strings(data.get("storage")),
        headers=_strings(data.get("headers")),
        session=t(data, "session"),
        user_agent=t(data, "userAgent"),
        app_id=t(data, "appId"),
    )


class PerimeterX(_Sync):
    """PerimeterX client. ``sensor`` and ``captcha`` are one round each: send the requests it returns, then call again with the
    last ``context`` and the ``answers`` to those marked ``await_body``, until ``done``. Keep ``script`` set on every round: it is
    sent only when the API asks for it."""

    _service = SERVICE

    def sensor(
        self,
        *,
        page_url: str,
        script_url: str,
        ip: str,
        accept_language: str,
        script: str = "",
        script_hash: str = "",
        context: str = "",
        page_html: str = "",
        app_id: str = "",
        uuid: str = "",
        vid: str = "",
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        answers: Sequence[Answer] = (),
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
    ) -> RoundResult:
        """One round of the regular session: the requests to send next. ``script_url`` is the URL the sensor script (init.js, or
        main.min.js from the PerimeterX cloud) was fetched from; ``user_agent`` is Chrome 156 to 158 on macOS, else the API
        picks one."""
        return self._run(_round(
            "sensor", page_url, script_url, ip, accept_language, script, script_hash, context, page_html, app_id, uuid, vid,
            user_agent, session, dwell_ms, answers, cookies, local_storage,
        ))

    def captcha(
        self,
        *,
        page_url: str,
        script_url: str,
        ip: str,
        accept_language: str,
        script: str = "",
        script_hash: str = "",
        context: str = "",
        page_html: str = "",
        app_id: str = "",
        uuid: str = "",
        vid: str = "",
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        answers: Sequence[Answer] = (),
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
    ) -> RoundResult:
        """One round of a block's captcha: the requests to send next. ``page_url`` is the blocked page and ``script_url`` the
        block's own script URL, with its query (``uuid`` is read from it, or sent as ``uuid``)."""
        return self._run(_round(
            "captcha", page_url, script_url, ip, accept_language, script, script_hash, context, page_html, app_id, uuid, vid,
            user_agent, session, dwell_ms, answers, cookies, local_storage,
        ))


class AsyncPerimeterX(_Async):
    """PerimeterX client for asyncio: the methods of PerimeterX, awaited."""

    _service = SERVICE

    async def sensor(
        self,
        *,
        page_url: str,
        script_url: str,
        ip: str,
        accept_language: str,
        script: str = "",
        script_hash: str = "",
        context: str = "",
        page_html: str = "",
        app_id: str = "",
        uuid: str = "",
        vid: str = "",
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        answers: Sequence[Answer] = (),
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
    ) -> RoundResult:
        return await self._run(_round(
            "sensor", page_url, script_url, ip, accept_language, script, script_hash, context, page_html, app_id, uuid, vid,
            user_agent, session, dwell_ms, answers, cookies, local_storage,
        ))

    async def captcha(
        self,
        *,
        page_url: str,
        script_url: str,
        ip: str,
        accept_language: str,
        script: str = "",
        script_hash: str = "",
        context: str = "",
        page_html: str = "",
        app_id: str = "",
        uuid: str = "",
        vid: str = "",
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        answers: Sequence[Answer] = (),
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
    ) -> RoundResult:
        return await self._run(_round(
            "captcha", page_url, script_url, ip, accept_language, script, script_hash, context, page_html, app_id, uuid, vid,
            user_agent, session, dwell_ms, answers, cookies, local_storage,
        ))
