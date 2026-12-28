from __future__ import annotations

import pytest

import john_antibot as ja
from john_antibot.threatmetrix import Answer

from .conftest import API

ROUND = {"url": "https://example.com/", "script_url": "https://t.example.com/a.js", "ip": "203.0.113.9", "accept_language": "en-US"}


def test_solve_session_submits_and_waits(make):
    done = {"id": "job_1", "state": "done", "result": {"sessionId": "s", "cookies": {"t.example.com": {"thx_guid": "g"}}}}
    api = API({"POST /v1/threatmetrix/session": (202, {"id": "job_1", "state": "queued"}), "GET /v1/threatmetrix/jobs/job_1": done})
    got = make(ja.ThreatMetrix, api).solve_session(page_url="https://example.com/login", proxy="u:p@8.8.8.8:80")
    assert (got.session_id, got.cookies["t.example.com"]["thx_guid"]) == ("s", "g")
    assert api.seen[0].body == {"pageUrl": "https://example.com/login", "proxy": "u:p@8.8.8.8:80"}
    assert api.seen[1].query == {"wait": "25"}


def test_a_declined_job_raises(make):
    api = API({"POST /v1/threatmetrix/session": (202, {"id": "job_1", "state": "declined", "error": "no embed"})})
    with pytest.raises(ja.JobError) as err:
        make(ja.ThreatMetrix, api).solve_session(page_url="https://example.com/", proxy="p")
    assert ja.is_declined(err.value)


def test_profile_sends_the_script_only_when_asked(make):
    reply = {"context": "next", "done": True, "requests": [{"method": "GET", "url": "https://t.example.com/b", "atMs": 5, "await": True}]}
    api = API({"POST /v1/threatmetrix/profile": [(422, {"error": "script_required"}), reply]})
    out = make(ja.ThreatMetrix, api).profile(
        page_url=ROUND["url"], script_url=ROUND["script_url"], ip=ROUND["ip"], accept_language=ROUND["accept_language"],
        script="SCRIPT", context="ctx", answers=[Answer(url="https://t.example.com/c", body="", status=200)],
    )
    assert out.done and out.requests[0].at_ms == 5 and out.requests[0].await_body
    assert "script" not in api.seen[0].body
    assert api.seen[0].body["answers"] == [{"url": "https://t.example.com/c", "body": "", "status": 200}]
    assert (api.seen[1].body["script"], api.seen[1].body["context"]) == ("SCRIPT", "ctx")
