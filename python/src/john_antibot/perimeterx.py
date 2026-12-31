"""PerimeterX (HUMAN): earn a session's cookies (``sensor``) or answer a block's press-and-hold (``captcha``), as a job through
your own proxy. The worker loads the page and the site's PX script through the proxy, runs the served script in a live sandbox,
and answers with the cookies and the user agent the solve earned."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Dict, Optional, Tuple

from . import _jobs
from ._http import _Async, _Sync
from ._jobs import Job

__all__ = ["AsyncPerimeterX", "Job", "PerimeterX", "Result"]

SERVICE = "perimeterx"


@dataclass
class Result:
    """What a finished PerimeterX job holds."""

    cookies: Dict[str, str] = field(default_factory=dict)  # the cookies a browser on the page would send now, by name (_px3, _pxvid, ...)
    user_agent: str = ""  # the browser the cookies are for: send it in each request to the site, from the same proxy
    session: str = ""  # the device the solve ran as: send it as session in the next job for the same site session
    task: str = ""
    headers: Dict[str, str] = field(default_factory=dict)  # the browser's client hints for user_agent
    storage: Dict[str, str] = field(default_factory=dict)  # localStorage the script wrote: carry to this device's next job
    session_storage: Dict[str, str] = field(default_factory=dict)  # sessionStorage the script wrote
    app_id: str = ""
    exit_ip: str = ""  # the address the site saw
    requests: int = 0
    ms: int = 0

    def cookie(self, name: str) -> str:
        """The value of one cookie ("" when it has none)."""
        return self.cookies.get(name, "")

    @property
    def px3(self) -> str:
        """The _px3 cookie of the result ("" when it has none)."""
        return self.cookie("_px3")


def _strings(value: Any) -> Dict[str, str]:
    return {str(k): str(v) for k, v in value.items()} if isinstance(value, dict) else {}


def _result(data: Dict[str, Any]) -> Result:
    t = _jobs.text
    return Result(
        cookies=_strings(data.get("cookies")),
        user_agent=t(data, "userAgent"),
        session=t(data, "session"),
        task=t(data, "task"),
        headers=_strings(data.get("headers")),
        storage=_strings(data.get("storage")),
        session_storage=_strings(data.get("sessionStorage")),
        app_id=t(data, "appId"),
        exit_ip=t(data, "exitIp"),
        requests=_jobs.number(data, "requests"),
        ms=_jobs.number(data, "ms"),
    )


def _body(
    page_url: str, proxy: str, script_url: str, user_agent: str, accept_language: str, session: str,
    dwell_ms: int, cookies: Optional[Dict[str, str]], local_storage: Optional[Dict[str, str]],
    session_storage: Optional[Dict[str, str]], timeout: Optional[float],
) -> Dict[str, Any]:  # fmt: skip
    body: Dict[str, Any] = {
        "pageUrl": page_url, "proxy": proxy, "scriptUrl": script_url, "userAgent": user_agent,
        "acceptLanguage": accept_language, "session": session, "dwellMs": dwell_ms,
        "timeoutMs": _jobs.seconds_to_ms(timeout),
        "cookies": cookies, "localStorage": local_storage, "sessionStorage": session_storage,
    }
    return {k: v for k, v in body.items() if v not in ("", 0, None)}


def _call(task: str, what: str, fields: Tuple[Any, ...]) -> Tuple[str, Dict[str, Any]]:
    page_url, proxy = fields[0], fields[1]
    if not page_url or not proxy:
        raise ValueError(f"perimeterx: {what} needs page_url and a proxy")
    return f"/v1/perimeterx/{task}", _body(*fields)


class PerimeterX(_Sync):
    """PerimeterX client. A solve is a job: ``solve_*`` submits it and waits; ``submit_*``, ``job`` and ``wait`` do it in steps."""

    _service = SERVICE
    _default_timeout = 40.0

    def solve_sensor(
        self, *, page_url: str, proxy: str, script_url: str = "", user_agent: str = "", accept_language: str = "",
        session: str = "", dwell_ms: int = 0, cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None, session_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None, max_wait: Optional[float] = None,
    ) -> Result:  # fmt: skip
        """Earn a session's PerimeterX cookies at page_url and wait for them."""
        fields = (page_url, proxy, script_url, user_agent, accept_language, session, dwell_ms, cookies, local_storage, session_storage, timeout)
        return self._run(_jobs.solve(SERVICE, *_call("sensor", "a sensor solve", fields), max_wait, _result))

    def solve_captcha(
        self, *, page_url: str, proxy: str, script_url: str = "", user_agent: str = "", accept_language: str = "",
        session: str = "", dwell_ms: int = 0, cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None, session_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None, max_wait: Optional[float] = None,
    ) -> Result:  # fmt: skip
        """Answer a block's captcha at page_url and wait for the result."""
        fields = (page_url, proxy, script_url, user_agent, accept_language, session, dwell_ms, cookies, local_storage, session_storage, timeout)
        return self._run(_jobs.solve(SERVICE, *_call("captcha", "a captcha solve", fields), max_wait, _result))

    def submit_sensor(
        self, *, page_url: str, proxy: str, script_url: str = "", user_agent: str = "", accept_language: str = "",
        session: str = "", dwell_ms: int = 0, cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None, session_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None,
    ) -> Job[Result]:  # fmt: skip
        """Send a sensor job; it comes back queued."""
        fields = (page_url, proxy, script_url, user_agent, accept_language, session, dwell_ms, cookies, local_storage, session_storage, timeout)
        return self._run(_jobs.submit(SERVICE, *_call("sensor", "a sensor solve", fields), _result))

    def submit_captcha(
        self, *, page_url: str, proxy: str, script_url: str = "", user_agent: str = "", accept_language: str = "",
        session: str = "", dwell_ms: int = 0, cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None, session_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None,
    ) -> Job[Result]:  # fmt: skip
        """Send a captcha job; it comes back queued."""
        fields = (page_url, proxy, script_url, user_agent, accept_language, session, dwell_ms, cookies, local_storage, session_storage, timeout)
        return self._run(_jobs.submit(SERVICE, *_call("captcha", "a captcha solve", fields), _result))

    def job(self, id: str, wait: float = 0) -> Job[Result]:
        """Read a job. With wait (seconds, up to 25), the API answers as soon as the job ends, or after wait with the state it has."""
        return self._run(_jobs.get(SERVICE, id, wait, _result))

    def wait(self, job: Job[Result], *, max_wait: Optional[float] = None) -> Result:
        """Follow a job until it ends. failed or declined is a JobError; past max_wait seconds, TimeoutError (the job runs on)."""
        return self._run(_jobs.wait(SERVICE, job, max_wait, _result))


class AsyncPerimeterX(_Async):
    """PerimeterX client for asyncio: the methods of PerimeterX, awaited."""

    _service = SERVICE
    _default_timeout = 40.0

    async def solve_sensor(
        self, *, page_url: str, proxy: str, script_url: str = "", user_agent: str = "", accept_language: str = "",
        session: str = "", dwell_ms: int = 0, cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None, session_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None, max_wait: Optional[float] = None,
    ) -> Result:  # fmt: skip
        fields = (page_url, proxy, script_url, user_agent, accept_language, session, dwell_ms, cookies, local_storage, session_storage, timeout)
        return await self._run(_jobs.solve(SERVICE, *_call("sensor", "a sensor solve", fields), max_wait, _result))

    async def solve_captcha(
        self, *, page_url: str, proxy: str, script_url: str = "", user_agent: str = "", accept_language: str = "",
        session: str = "", dwell_ms: int = 0, cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None, session_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None, max_wait: Optional[float] = None,
    ) -> Result:  # fmt: skip
        fields = (page_url, proxy, script_url, user_agent, accept_language, session, dwell_ms, cookies, local_storage, session_storage, timeout)
        return await self._run(_jobs.solve(SERVICE, *_call("captcha", "a captcha solve", fields), max_wait, _result))

    async def submit_sensor(
        self, *, page_url: str, proxy: str, script_url: str = "", user_agent: str = "", accept_language: str = "",
        session: str = "", dwell_ms: int = 0, cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None, session_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None,
    ) -> Job[Result]:  # fmt: skip
        fields = (page_url, proxy, script_url, user_agent, accept_language, session, dwell_ms, cookies, local_storage, session_storage, timeout)
        return await self._run(_jobs.submit(SERVICE, *_call("sensor", "a sensor solve", fields), _result))

    async def submit_captcha(
        self, *, page_url: str, proxy: str, script_url: str = "", user_agent: str = "", accept_language: str = "",
        session: str = "", dwell_ms: int = 0, cookies: Optional[Dict[str, str]] = None,
        local_storage: Optional[Dict[str, str]] = None, session_storage: Optional[Dict[str, str]] = None,
        timeout: Optional[float] = None,
    ) -> Job[Result]:  # fmt: skip
        fields = (page_url, proxy, script_url, user_agent, accept_language, session, dwell_ms, cookies, local_storage, session_storage, timeout)
        return await self._run(_jobs.submit(SERVICE, *_call("captcha", "a captcha solve", fields), _result))

    async def job(self, id: str, wait: float = 0) -> Job[Result]:
        return await self._run(_jobs.get(SERVICE, id, wait, _result))

    async def wait(self, job: Job[Result], *, max_wait: Optional[float] = None) -> Result:
        return await self._run(_jobs.wait(SERVICE, job, max_wait, _result))
