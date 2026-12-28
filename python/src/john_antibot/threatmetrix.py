"""ThreatMetrix. ``solve_session`` is a job: the API profiles a session through your proxy. ``tags`` and ``profile`` are for a
client that sends the profiling requests itself."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Sequence

from . import _jobs
from ._http import Call, Op, _Async, _Sync
from ._jobs import Job
from .errors import ApiError, JohnAntibotError, is_script_required

__all__ = [
    "Answer",
    "AsyncThreatMetrix",
    "Job",
    "ProfileResult",
    "Request",
    "Session",
    "TagsResult",
    "ThreatMetrix",
]

SERVICE = "threatmetrix"
PATH = "/v1/threatmetrix/"


@dataclass
class Session:
    """A profiled session, and the browser it was made as. Use it from the same proxy."""

    session_id: str
    org_id: str = ""
    host: str = ""
    user_agent: str = ""
    final_url: str = ""  # where the page load landed, when the job loaded the page
    cookies: Dict[str, Dict[str, str]] = field(default_factory=dict)  # by host, then name
    storage: Dict[str, str] = field(default_factory=dict)  # send as local_storage in this device's next session
    session_params: str = ""
    stats: Dict[str, Any] = field(default_factory=dict)


@dataclass
class TagsResult:
    """The profiler script's URL and what it carries."""

    url: str
    host: str = ""
    org_id: str = ""
    session_id: str = ""
    version: int = 0
    session: str = ""


@dataclass
class Answer:
    """The response to a request marked ``await_body``."""

    url: str
    body: str = ""
    status: int = 0
    id: str = ""
    content_type: str = ""


@dataclass
class Request:
    """One request for your client to send."""

    method: str
    url: str
    kind: str = ""  # script, iframe, img, xhr, fetch, beacon or webrtc
    id: str = ""
    role: str = ""
    body: str = ""
    content_type: str = ""
    headers: Dict[str, str] = field(default_factory=dict)
    at_ms: int = 0  # when to send it, from the session's start
    await_body: bool = False  # send its response body in the next round


@dataclass
class ProfileResult:
    """One round: send requests in order, then, unless done, call again."""

    requests: List[Request]
    context: str
    done: bool = False
    suspended: bool = False
    session_params: str = ""
    headers: Dict[str, str] = field(default_factory=dict)  # the client hints of the device
    session: str = ""
    user_agent: str = ""
    org_id: str = ""
    session_id: str = ""


def _strings(value: Any) -> Dict[str, str]:
    return {str(k): str(v) for k, v in value.items()} if isinstance(value, dict) else {}


def _session(data: Dict[str, Any]) -> Session:
    t = _jobs.text
    jars = data.get("cookies")
    stats = data.get("stats")
    return Session(
        session_id=t(data, "sessionId"),
        org_id=t(data, "orgId"),
        host=t(data, "host"),
        user_agent=t(data, "userAgent"),
        final_url=t(data, "finalUrl"),
        cookies={str(host): _strings(jar) for host, jar in jars.items()} if isinstance(jars, dict) else {},
        storage=_strings(data.get("storage")),
        session_params=t(data, "sessionParams"),
        stats=dict(stats) if isinstance(stats, dict) else {},
    )


def _request(data: Dict[str, Any]) -> Request:
    t = _jobs.text
    return Request(
        method=t(data, "method"),
        url=t(data, "url"),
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


def _session_body(
    page_url: str,
    proxy: str,
    session_id: str,
    org_id: str,
    host: str,
    version: int,
    user_agent: str,
    session: str,
    dwell_ms: int,
    cookies: Optional[Dict[str, str]],
    local_storage: Optional[Dict[str, str]],
    timeout: Optional[float],
) -> Dict[str, Any]:
    if not page_url or not proxy:
        raise ValueError("threatmetrix: a session needs page_url and proxy")
    return _present({
        "pageUrl": page_url, "proxy": proxy, "sessionId": session_id, "orgId": org_id, "host": host, "version": version,
        "userAgent": user_agent, "session": session, "dwellMs": dwell_ms, "cookies": cookies, "localStorage": local_storage,
        "timeoutMs": _jobs.seconds_to_ms(timeout),
    })


def _tags(
    page_url: str,
    host: str,
    org_id: str,
    session_id: str,
    extra: str,
    version: int,
    iframe: bool,
    page_html: str,
    url: str,
    session: str,
) -> Op[TagsResult]:
    if not page_url:
        raise ValueError("threatmetrix: tags needs page_url")
    body = _present({
        "pageUrl": page_url, "host": host, "orgId": org_id, "sessionId": session_id, "extra": extra, "version": version,
        "iframe": iframe, "pageHtml": page_html, "url": url, "session": session,
    })
    data: Dict[str, Any] = yield Call("POST", PATH + "tags", body)
    t = _jobs.text
    if not t(data, "url"):
        raise JohnAntibotError("threatmetrix: the API answered without a URL")
    return TagsResult(
        url=t(data, "url"),
        host=t(data, "host"),
        org_id=t(data, "orgId"),
        session_id=t(data, "sessionId"),
        version=_jobs.number(data, "version"),
        session=t(data, "session"),
    )


def _profile(
    page_url: str,
    script_url: str,
    ip: str,
    accept_language: str,
    script: str,
    script_hash: str,
    context: str,
    page_html: str,
    org_id: str,
    session_id: str,
    user_agent: str,
    session: str,
    dwell_ms: int,
    answers: Sequence[Answer],
    cookies: Optional[Dict[str, str]],
    local_storage: Optional[Dict[str, str]],
) -> Op[ProfileResult]:
    """A 422 script_required is answered once by sending the script: in place of the hash, or beside the context."""
    if not script and not script_hash and not context:
        raise ValueError("threatmetrix: a round needs script, script_hash or context")
    if not page_url or not script_url or not ip or not accept_language:
        raise ValueError("threatmetrix: a round needs page_url, script_url, ip and accept_language")
    named = {"context": context} if context else {"scriptHash": script_hash} if script_hash else {"script": script}
    body = _present({
        **named, "pageUrl": page_url, "pageHtml": page_html, "scriptUrl": script_url, "orgId": org_id, "sessionId": session_id,
        "userAgent": user_agent, "ip": ip, "acceptLanguage": accept_language, "session": session, "dwellMs": dwell_ms,
        "answers": [
            {"url": a.url, "body": a.body, **_present({"status": a.status, "id": a.id, "contentType": a.content_type})}
            for a in answers
        ],
        "cookies": cookies, "localStorage": local_storage,
    })
    try:
        data: Dict[str, Any] = yield Call("POST", PATH + "profile", body)
    except ApiError as err:
        if not script or "script" in body or not is_script_required(err):
            raise
        again = {k: v for k, v in body.items() if k != "scriptHash"}
        again["script"] = script
        data = yield Call("POST", PATH + "profile", again)
    t = _jobs.text
    if not t(data, "context"):
        raise JohnAntibotError("threatmetrix: the API answered without a context")
    requests = data.get("requests")
    return ProfileResult(
        requests=[_request(r) for r in requests if isinstance(r, dict)] if isinstance(requests, list) else [],
        context=t(data, "context"),
        done=data.get("done") is True,
        suspended=data.get("suspended") is True,
        session_params=t(data, "sessionParams"),
        headers=_strings(data.get("headers")),
        session=t(data, "session"),
        user_agent=t(data, "userAgent"),
        org_id=t(data, "orgId"),
        session_id=t(data, "sessionId"),
    )


class ThreatMetrix(_Sync):
    """ThreatMetrix client. ``solve_session`` submits a job and waits; ``submit_session``, ``job`` and ``wait`` do it in steps."""

    _service = SERVICE

    def solve_session(
        self,
        *,
        page_url: str,
        proxy: str,
        session_id: str = "",
        org_id: str = "",
        host: str = "",
        version: int = 0,
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None,
        max_wait: Optional[float] = None,
    ) -> Session:
        """Profile a session through your proxy and wait for it."""
        body = _session_body(page_url, proxy, session_id, org_id, host, version, user_agent, session, dwell_ms, cookies, local_storage, timeout)
        return self._run(_jobs.solve(SERVICE, PATH + "session", body, max_wait, _session))

    def submit_session(
        self,
        *,
        page_url: str,
        proxy: str,
        session_id: str = "",
        org_id: str = "",
        host: str = "",
        version: int = 0,
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None,
    ) -> Job[Session]:
        body = _session_body(page_url, proxy, session_id, org_id, host, version, user_agent, session, dwell_ms, cookies, local_storage, timeout)
        return self._run(_jobs.submit(SERVICE, PATH + "session", body, _session))

    def job(self, id: str, wait: float = 0) -> Job[Session]:
        """Read a job. With wait (seconds, up to 25), the API answers as soon as the job ends, or after wait with the state it has."""
        return self._run(_jobs.get(SERVICE, id, wait, _session))

    def wait(self, job: Job[Session], *, max_wait: Optional[float] = None) -> Session:
        """Follow a job until it ends. failed or declined is a JobError; past max_wait seconds, TimeoutError (the job runs on)."""
        return self._run(_jobs.wait(SERVICE, job, max_wait, _session))

    def tags(
        self,
        *,
        page_url: str,
        host: str = "",
        org_id: str = "",
        session_id: str = "",
        extra: str = "",
        version: int = 0,
        iframe: bool = False,
        page_html: str = "",
        url: str = "",
        session: str = "",
    ) -> TagsResult:
        """The URL of the profiler script for a page. Free."""
        return self._run(_tags(page_url, host, org_id, session_id, extra, version, iframe, page_html, url, session))

    def profile(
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
        org_id: str = "",
        session_id: str = "",
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        answers: Sequence[Answer] = (),
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
    ) -> ProfileResult:
        """One round: the requests to send next."""
        return self._run(_profile(
            page_url, script_url, ip, accept_language, script, script_hash, context, page_html, org_id, session_id, user_agent,
            session, dwell_ms, answers, cookies, local_storage,
        ))


class AsyncThreatMetrix(_Async):
    """ThreatMetrix client for asyncio: the methods of ThreatMetrix, awaited."""

    _service = SERVICE

    async def solve_session(
        self,
        *,
        page_url: str,
        proxy: str,
        session_id: str = "",
        org_id: str = "",
        host: str = "",
        version: int = 0,
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None,
        max_wait: Optional[float] = None,
    ) -> Session:
        body = _session_body(page_url, proxy, session_id, org_id, host, version, user_agent, session, dwell_ms, cookies, local_storage, timeout)
        return await self._run(_jobs.solve(SERVICE, PATH + "session", body, max_wait, _session))

    async def submit_session(
        self,
        *,
        page_url: str,
        proxy: str,
        session_id: str = "",
        org_id: str = "",
        host: str = "",
        version: int = 0,
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None,
    ) -> Job[Session]:
        body = _session_body(page_url, proxy, session_id, org_id, host, version, user_agent, session, dwell_ms, cookies, local_storage, timeout)
        return await self._run(_jobs.submit(SERVICE, PATH + "session", body, _session))

    async def job(self, id: str, wait: float = 0) -> Job[Session]:
        return await self._run(_jobs.get(SERVICE, id, wait, _session))

    async def wait(self, job: Job[Session], *, max_wait: Optional[float] = None) -> Session:
        return await self._run(_jobs.wait(SERVICE, job, max_wait, _session))

    async def tags(
        self,
        *,
        page_url: str,
        host: str = "",
        org_id: str = "",
        session_id: str = "",
        extra: str = "",
        version: int = 0,
        iframe: bool = False,
        page_html: str = "",
        url: str = "",
        session: str = "",
    ) -> TagsResult:
        return await self._run(_tags(page_url, host, org_id, session_id, extra, version, iframe, page_html, url, session))

    async def profile(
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
        org_id: str = "",
        session_id: str = "",
        user_agent: str = "",
        session: str = "",
        dwell_ms: int = 0,
        answers: Sequence[Answer] = (),
        cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None,
    ) -> ProfileResult:
        return await self._run(_profile(
            page_url, script_url, ip, accept_language, script, script_hash, context, page_html, org_id, session_id, user_agent,
            session, dwell_ms, answers, cookies, local_storage,
        ))
