from __future__ import annotations

import json

import httpx
import pytest

import john_antibot as ja
from john_antibot import _jobs
from john_antibot.perimeterx import Job, Result

from .conftest import API

RESULT = {"task": "sensor", "cookies": {"_px3": "earned", "_pxvid": "v"}, "userAgent": "UA", "headers": {"sec-ch-ua-mobile": "?0"}, "session": "s1", "storage": {"k": "v"}}
DONE = {"id": "job_1", "state": "done", "task": "sensor", "result": RESULT}
QUEUED = (202, {"id": "job_1", "state": "queued"})
RUNNING = {"id": "job_1", "state": "running"}
INPUT = {"page_url": "https://shop.example.com/", "proxy": "http://user:pass@8.8.8.8:1080"}


def stand_in(terminal, task="sensor"):
    return API({f"POST /v1/perimeterx/{task}": QUEUED, "GET /v1/perimeterx/jobs/job_1": [RUNNING, terminal]})


def test_solve_sensor_submits_and_waits(make):
    api = stand_in(DONE)
    res = make(ja.PerimeterX, api).solve_sensor(**INPUT, script_url="https://shop/px/PXAPP/init.js", user_agent="UA", session="s1", cookies={"a": "b"})
    assert res == Result(
        task="sensor", cookies={"_px3": "earned", "_pxvid": "v"}, user_agent="UA",
        headers={"sec-ch-ua-mobile": "?0"}, session="s1", storage={"k": "v"},
    )
    assert res.px3 == "earned" and res.cookie("_pxvid") == "v"
    submit, *polls = api.seen
    assert (submit.method, submit.path, submit.query) == ("POST", "/v1/perimeterx/sensor", {})
    assert submit.body == {
        "pageUrl": "https://shop.example.com/", "proxy": "http://user:pass@8.8.8.8:1080",
        "scriptUrl": "https://shop/px/PXAPP/init.js", "userAgent": "UA", "session": "s1", "cookies": {"a": "b"},
    }
    assert [(p.method, p.path, p.query) for p in polls] == [("GET", "/v1/perimeterx/jobs/job_1", {"wait": "25"})] * 2


def test_every_field_and_captcha(make):
    api = stand_in({"id": "job_1", "state": "done", "task": "captcha", "result": {**RESULT, "task": "captcha"}}, "captcha")
    res = make(ja.PerimeterX, api).solve_captcha(
        page_url="https://site/blocked", proxy="8.8.8.8:80", script_url="https://site/captcha.js?u=1", user_agent="UA",
        accept_language="en-US,en;q=0.9", session="s", dwell_ms=15000, cookies={"a": "b"}, local_storage={"l": "1"},
        session_storage={"ss": "2"}, timeout=90,
    )
    assert res.task == "captcha"
    assert api.seen[0].path == "/v1/perimeterx/captcha"
    assert api.seen[0].body == {
        "pageUrl": "https://site/blocked", "proxy": "8.8.8.8:80", "scriptUrl": "https://site/captcha.js?u=1",
        "userAgent": "UA", "acceptLanguage": "en-US,en;q=0.9", "session": "s", "dwellMs": 15000, "timeoutMs": 90000,
        "cookies": {"a": "b"}, "localStorage": {"l": "1"}, "sessionStorage": {"ss": "2"},
    }


def test_failed_and_declined_jobs_are_job_errors(make):
    for state, check, message in [
        ("failed", lambda e: not ja.is_declined(e), "the sensor chain ended without _px3"),
        ("declined", ja.is_declined, "try again"),
    ]:
        api = stand_in({"id": "job_1", "state": state, "error": message})
        with pytest.raises(ja.JobError) as err:
            make(ja.PerimeterX, api).solve_sensor(**INPUT)
        assert err.value.state == state and message in err.value.message and check(err.value)


@pytest.mark.parametrize("status,check", [(402, ja.is_insufficient_balance), (403, ja.is_site_not_approved), (400, ja.is_bad_request), (429, ja.is_rate_limited)])
def test_refusals_are_api_errors(make, status, check):
    api = API({"POST /v1/perimeterx/sensor": (status, {"error": "no"})})
    with pytest.raises(ja.ApiError) as err:
        make(ja.PerimeterX, api).solve_sensor(**INPUT)
    assert err.value.status == status and err.value.message == "no" and check(err.value)
    assert len(api.seen) == 1


def test_inputs_are_refused_before_any_call(make):
    api = API()
    px = make(ja.PerimeterX, api)
    with pytest.raises(ValueError, match="a sensor solve needs page_url and a proxy"):
        px.solve_sensor(page_url="https://site/", proxy="")
    with pytest.raises(ValueError, match="a captcha solve needs page_url and a proxy"):
        px.submit_captcha(page_url="", proxy="8.8.8.8:80")
    with pytest.raises(ValueError, match="a job id is required"):
        px.job("")
    assert api.seen == []


def test_job_and_wait_helpers(make):
    api = API({"GET /v1/perimeterx/jobs/job_1": DONE})
    px = make(ja.PerimeterX, api)
    job = px.job("job_1", wait=25)
    assert api.last.raw_path == b"/v1/perimeterx/jobs/job_1?wait=25"
    assert isinstance(job, Job) and job.terminal and job.result is not None and job.result.px3 == "earned"
    assert px.wait(job).user_agent == "UA" and len(api.seen) == 1


def test_per_call_timeout(make):
    api = API({"POST /v1/perimeterx/sensor": QUEUED, "GET /v1/perimeterx/jobs/job_1": httpx.ReadTimeout("slow")})
    px = make(ja.PerimeterX, api, timeout=3)
    job = px.submit_sensor(**INPUT)
    assert api.last.timeout == {"connect": 3, "read": 3, "write": 3, "pool": 3}
    with pytest.raises(httpx.ReadTimeout):
        px.wait(job)
    assert len(api.seen) == 1 + 1 + _jobs.POLL_RETRIES
    assert ja.PerimeterX("k").timeout == 40
