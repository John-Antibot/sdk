from __future__ import annotations

import pytest

import john_antibot as ja
from john_antibot.perimeterx import Answer

from .conftest import API

ROUND = {
    "page_url": "https://shop.example.com/",
    "script_url": "https://shop.example.com/px/PXAPP/init.js",
    "ip": "203.0.113.9",
    "accept_language": "en-US",
}
REPLY = {
    "context": "next",
    "done": False,
    "suspended": True,
    "appId": "PXAPP",
    "userAgent": "UA",
    "session": "s1",
    "headers": {"sec-ch-ua-mobile": "?0"},
    "cookies": {"_pxvid": "v"},
    "storage": {"k": "v"},
    "requests": [
        {"id": "r1", "n": 1, "role": "collector", "kind": "xhr", "method": "POST", "url": "https://c.example.net/api/v2/collector", "body": "payload=A", "atMs": 16, "await": True}
    ],
}


def test_sensor_sends_the_round_to_its_path(make):
    api = API({"POST /v1/perimeterx/sensor": REPLY})
    out = make(ja.PerimeterX, api).sensor(script="SCRIPT", **ROUND)
    assert (out.context, out.done, out.suspended, out.app_id, out.session, out.user_agent) == ("next", False, True, "PXAPP", "s1", "UA")
    assert (out.cookies, out.storage, out.headers) == ({"_pxvid": "v"}, {"k": "v"}, {"sec-ch-ua-mobile": "?0"})
    r = out.requests[0]
    assert (r.id, r.n, r.role, r.kind, r.method, r.body, r.at_ms, r.await_body) == ("r1", 1, "collector", "xhr", "POST", "payload=A", 16, True)
    assert api.last.path == "/v1/perimeterx/sensor"
    assert api.last.headers["x-api-key"] == "key"
    assert api.last.body == {
        "script": "SCRIPT", "pageUrl": ROUND["page_url"], "scriptUrl": ROUND["script_url"], "ip": ROUND["ip"], "acceptLanguage": "en-US",
    }


def test_captcha_has_its_own_path_and_sends_answers_as_given(make):
    api = API({"POST /v1/perimeterx/captcha": {**REPLY, "done": True, "suspended": False}})
    answers = [
        Answer(n=0, status=200, body='{"do":null}', content_type="application/json"),
        Answer(n=3),
        Answer(url="https://c.example.net/main.min.js", body="JS"),
    ]
    out = make(ja.PerimeterX, api).captcha(context="ctx", uuid="u1", dwell_ms=15000, answers=answers, **ROUND)
    assert out.done
    assert api.last.path == "/v1/perimeterx/captcha"
    assert api.last.body["answers"] == [
        {"body": '{"do":null}', "status": 200, "contentType": "application/json", "n": 0},
        {"body": "", "n": 3},
        {"body": "JS", "url": "https://c.example.net/main.min.js"},
    ]
    assert (api.last.body["uuid"], api.last.body["dwellMs"]) == ("u1", 15000)


def test_the_script_is_named_by_the_context_then_the_hash_then_the_body(make):
    api = API({"POST /v1/perimeterx/sensor": REPLY})
    px = make(ja.PerimeterX, api)
    px.sensor(script="S", script_hash="H", context="ctx", **ROUND)
    px.sensor(script="S", script_hash="H", **ROUND)
    px.sensor(script="S", **ROUND)
    named = [(s.body.get("context"), s.body.get("scriptHash"), s.body.get("script")) for s in api.seen]
    assert named == [("ctx", None, None), (None, "H", None), (None, None, "S")]


@pytest.mark.parametrize("script_hash", ["", "HASH"])
def test_the_script_is_sent_only_when_asked(make, script_hash):
    api = API({"POST /v1/perimeterx/sensor": [(422, {"error": "script_required"}), REPLY]})
    out = make(ja.PerimeterX, api).sensor(script="SCRIPT", script_hash=script_hash, context="ctx", **ROUND)
    assert out.context == "next" and len(api.seen) == 2
    assert "script" not in api.seen[0].body and api.seen[0].body["context"] == "ctx"
    assert (api.seen[1].body["script"], api.seen[1].body["context"]) == ("SCRIPT", "ctx")
    assert "scriptHash" not in api.seen[1].body


def test_script_required_is_asked_once(make):
    api = API({"POST /v1/perimeterx/sensor": (422, {"error": "script_required"}), "POST /v1/perimeterx/captcha": (422, {"error": "script_required"})})
    px = make(ja.PerimeterX, api)
    with pytest.raises(ja.ApiError) as err:
        px.sensor(script="SCRIPT", **ROUND)  # the body already went
    assert ja.is_script_required(err.value) and len(api.seen) == 1
    with pytest.raises(ja.ApiError):
        px.captcha(script="SCRIPT", context="ctx", **ROUND)
    assert len(api.seen) == 3


def test_the_reply_needs_a_context(make):
    api = API({"POST /v1/perimeterx/sensor": {"done": True, "requests": []}})
    with pytest.raises(ja.JohnAntibotError, match="without a context"):
        make(ja.PerimeterX, api).sensor(script="SCRIPT", **ROUND)


def test_a_round_without_its_fields_is_refused_before_any_call(make):
    api = API()
    px = make(ja.PerimeterX, api)
    with pytest.raises(ValueError, match="script, script_hash or context"):
        px.sensor(**ROUND)
    for field in ROUND:
        with pytest.raises(ValueError, match="page_url, script_url, ip and accept_language"):
            px.captcha(script="SCRIPT", **{**ROUND, field: ""})
    assert api.seen == []


@pytest.mark.parametrize(
    "status, check",
    [(400, ja.is_bad_request), (402, ja.is_insufficient_balance), (403, ja.is_site_not_approved), (429, ja.is_rate_limited)],
)
def test_errors_are_mapped(make, status, check):
    api = API({"POST /v1/perimeterx/sensor": (status, {"error": "no"})})
    with pytest.raises(ja.ApiError) as err:
        make(ja.PerimeterX, api).sensor(script="SCRIPT", **ROUND)
    assert err.value.status == status and "no" in err.value.message
    assert check(err.value) and not ja.is_script_required(err.value)
