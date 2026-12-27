from __future__ import annotations

import dataclasses
import hashlib
import json
import re
from pathlib import Path
from typing import Any, List

import pytest

import john_antibot as ja
from john_antibot import _exit, akamai
from john_antibot._sec_cpt import _answer_count, _math_random, _pow_hit, _pow_payload

from .conftest import API

VECTORS = json.loads((Path(__file__).resolve().parents[2] / "akamai" / "testdata" / "vectors.json").read_text())
CHROME = VECTORS["chrome"]

OK = {"payload": "3;0;1;0;123;x;y", "context": "ctx2", "headers": {"sec-ch-ua-mobile": "?0"}, "session": "sess_1", "userAgent": "UA/1"}
REQUIRED = (422, {"error": "script_required", "session": "sess_1"})
SENSOR = dict(
    script="script body", page_url="https://www.example.com/", script_url="https://www.example.com/a/b/c/d",
    ip="203.0.113.1", accept_language="en-US", abck="abck~-1~", bmsz="bmsz",
)
ROUTE = "POST /v1/akamai/sensor"


def test_sensor(make):
    api = API({ROUTE: OK})
    out = make(ja.Akamai, api, org_key="org").generate_sensor(**SENSOR)
    assert api.last.headers["x-api-key"] == "key" and api.last.headers["x-org-key"] == "org"
    assert sorted(api.last.body) == ["abck", "acceptLanguage", "bmsz", "ip", "pageUrl", "script", "scriptUrl"]
    assert (out.payload, out.context, out.session, out.user_agent) == (OK["payload"], "ctx2", "sess_1", "UA/1")
    assert out.headers == {"sec-ch-ua-mobile": "?0"}


def _named(api: API) -> List[List[str]]:
    return [sorted(k for k in s.body if k in ("context", "script", "scriptHash")) for s in api.seen]


@pytest.mark.parametrize(
    "extra,replies,want",
    [
        ({"context": "ctx"}, [OK], [["context"]]),
        ({"context": "ctx", "script_hash": "hash"}, [OK], [["context"]]),
        ({"script_hash": "hash"}, [OK], [["scriptHash"]]),
        ({"context": "ctx"}, [REQUIRED, OK], [["context"], ["context", "script"]]),
        ({"script_hash": "hash"}, [REQUIRED, OK], [["scriptHash"], ["script"]]),
    ],
)
def test_how_a_chain_names_its_script(make, extra, replies, want):
    api = API({ROUTE: list(replies)})
    make(ja.Akamai, api).generate_sensor(**{**SENSOR, **extra})
    assert _named(api) == want


@pytest.mark.parametrize(
    "extra,reply,calls",
    [
        ({"script": "", "context": "ctx"}, REQUIRED, 1),
        ({"context": "ctx"}, REQUIRED, 2),
        ({}, REQUIRED, 1),
        ({"context": "ctx"}, (422, {"error": "something else"}), 1),
    ],
)
def test_script_required_is_retried_once(make, extra, reply, calls):
    api = API({ROUTE: reply})
    with pytest.raises(ja.ApiError) as err:
        make(ja.Akamai, api).generate_sensor(**{**SENSOR, **extra})
    assert ja.is_script_required(err.value) == (reply is REQUIRED)
    assert len(api.seen) == calls


def test_other_tasks(make):
    api = API({f"POST /v1/akamai/{t}": OK for t in ("sbsd", "telemetry", "telemetry-params")})
    client = make(ja.Akamai, api)
    page = dict(page_url="https://e/", script_url="https://e/a")
    posting = dict(ip="1.2.3.4", accept_language="en")
    client.generate_sbsd(**page, **posting, script="s", uuid="u", o="o~1", session="sess_1", page_html="<html>", user_agent="UA")
    client.generate_telemetry(**page, **posting, context="c", abck="a", bmsz="b", j="j", version="3")
    client.telemetry_params(**page, script_hash="h")
    assert [(s.path, sorted(s.body)) for s in api.seen] == [
        ("/v1/akamai/sbsd", ["acceptLanguage", "ip", "o", "pageHtml", "pageUrl", "script", "scriptUrl", "session", "userAgent", "uuid"]),
        ("/v1/akamai/telemetry", ["abck", "acceptLanguage", "bmsz", "context", "ip", "j", "pageUrl", "scriptUrl", "version"]),
        ("/v1/akamai/telemetry-params", ["pageUrl", "scriptHash", "scriptUrl"]),
    ]


def test_pixel(make):
    api = API({"POST /v1/akamai/pixel": {"payload": "ap=true", "postUrl": "https://e/akam/13/pixel_1", "headers": {}, "session": "s", "userAgent": "UA"}})
    out = make(ja.Akamai, api).generate_pixel(
        script="x" * (40 << 10), html_var="1", script_url="https://e/akam/13/1", page_url="https://e/", ip="1.2.3.4", accept_language="en",
    )
    assert out.post_url == "https://e/akam/13/pixel_1"
    assert api.last.headers["content-encoding"] == "gzip"
    assert sorted(api.last.body) == ["acceptLanguage", "htmlVar", "ip", "pageUrl", "script", "scriptUrl"]


def test_incomplete_inputs_and_refusals(make):
    api = API({ROUTE: OK})
    client = make(ja.Akamai, api)
    for gap in ("script", "page_url", "script_url", "ip", "abck"):
        with pytest.raises(ValueError, match="akamai:"):
            client.generate_sensor(**{**SENSOR, gap: ""})
    assert not api.seen
    for status, check in ((402, ja.is_insufficient_balance), (400, ja.is_bad_request)):
        with pytest.raises(ja.ApiError) as err:
            make(ja.Akamai, API({ROUTE: (status, {"error": "gateway: nope"})})).generate_sensor(**SENSOR)
        assert check(err.value)
    with pytest.raises(ValueError, match="without a payload"):
        make(ja.Akamai, API({ROUTE: {}})).generate_sensor(**SENSOR)


def test_script_hash():
    assert akamai.script_hash("é☃") == hashlib.sha256("é☃".encode()).hexdigest()


def _check_payload(payload: str, c: akamai.SecChallenge, want: int) -> None:
    """Checks a payload the long way round, apart from the solver."""
    assert re.fullmatch(rf'\{{"token": "{c.token}", "answers": \["0\.[0-9a-f]{{1,14}}"(,"0\.[0-9a-f]{{1,14}}")*\]\}}', payload)
    answers = json.loads(payload)["answers"]
    assert len(answers) == want
    sec = CHROME["cookie"].split("~")[0]
    for i, a in enumerate(answers):
        d = c.difficulty + i
        assert int(hashlib.sha256(f"{sec}{c.timestamp}{c.nonce}{d}{a}".encode()).hexdigest(), 16) % d == 0


def test_proof_of_work_vectors():
    prefix = f"{CHROME['cookie'].split('~')[0]}{CHROME['timestamp']}{CHROME['nonce']}"
    for i, a in enumerate(CHROME["answers"]):
        d = CHROME["difficulty"] + i
        assert _pow_hit(f"{prefix}{d}{a}", d), "the browser's answer"
    for h in VECTORS["hits"]:
        assert _pow_hit(f"{h['prefix']}{h['d']}{h['answer']}", h["d"]) is h["hit"], h
    assert _pow_payload(VECTORS["payload"]["token"], VECTORS["payload"]["answers"]) == VECTORS["payload"]["want"]
    for b in VECTORS["bounds"]:
        if b["answers"]:
            assert _answer_count(b["difficulty"], b["count"]) == b["answers"]
        else:
            with pytest.raises(ValueError, match="akamai:"):
                _answer_count(b["difficulty"], b["count"])


def test_sec_challenge_vectors():
    for want in VECTORS["challenges"]:
        c = akamai.parse_sec_challenge(want["body"])
        assert (c.provider, c.token, c.difficulty, c.count) == (want["provider"], want["token"], want["difficulty"], want["count"]), want["name"]
        assert akamai.parse_sec_challenge(want["body"].encode()) == c
        step = c.solve(CHROME["cookie"])
        assert (step.provider, step.post_path, step.verify_path, step.branding_path, step.wait_seconds, step.sensors) == (
            want["provider"], want["postPath"], want["verifyPath"], want["brandingPath"], want["waitSeconds"], want["sensors"],
        ), want["name"]
        if want["answers"]:
            _check_payload(step.payload, c, want["answers"])
        else:
            assert step.payload == ""
    for body in VECTORS["notChallenges"]:
        with pytest.raises(ValueError, match="akamai:"):
            akamai.parse_sec_challenge(body)


def test_next_round_vectors():
    for round_ in VECTORS["rounds"]:
        nxt = akamai.parse_sec_challenge(round_["first"]).next_round(round_["reply"])
        want = round_["next"]
        assert (nxt is None) == (want is None), round_["name"]
        if nxt is None:
            continue
        step = nxt.solve(CHROME["cookie"])
        assert (nxt.token, step.provider, step.post_path, step.wait_seconds) == (want["token"], want["provider"], want["postPath"], want["waitSeconds"])
        _check_payload(step.payload, nxt, want["answers"])


def test_solve_refuses_bad_input():
    c = akamai.parse_sec_challenge(VECTORS["challenges"][0]["body"])
    for cookie in VECTORS["badCookies"]:
        with pytest.raises(ValueError, match="sec_cpt"):
            c.solve(cookie)
    bad: List[Any] = [{"token": ""}, {"nonce": ""}, {"timestamp": 0}, {"difficulty": 1 << 40}, {"provider": ""}, {"provider": "x&y"}]
    for change in bad:
        with pytest.raises(ValueError, match="akamai:"):
            dataclasses.replace(c, **change).solve(CHROME["cookie"])


def test_math_random_shape():
    answers = [_math_random() for _ in range(2000)]
    for a in answers:
        assert re.fullmatch(r"0\.[0-9a-f]{0,13}[1-9a-f]", a), a
        assert len(a) < 16 or a[15] == "8", "more than 53 bits"
    assert max(map(len, answers)) == 16


def test_page_vectors():
    for p in VECTORS["pages"]:
        sensor = akamai.parse_sensor_script(p["html"], p["pageUrl"])
        assert (dataclasses.asdict(sensor) if sensor else None) == p["sensor"], p["name"]
        sbsd = akamai.parse_sbsd_script(p["html"], p["pageUrl"])
        assert (dataclasses.asdict(sbsd) if sbsd else None) == p["sbsd"], p["name"]
        pixel = akamai.parse_pixel(p["html"], p["pageUrl"])
        got = {"htmlVar": pixel.html_var, "scriptUrl": pixel.script_url, "postUrl": pixel.post_url} if pixel else None
        assert got == p["pixel"], p["name"]
    for p in VECTORS["pixelScripts"]:
        assert akamai.parse_pixel_script_var(p["script"]) == p["want"], p["name"]


def test_a_call_without_a_timezone_reports_the_zone_of_its_ip(make, monkeypatch):
    asked: List[str] = []

    def get(url: str, timeout: float):
        asked.append(url)
        ip = url.rsplit("/", 1)[1][: -len(".json")]
        zone = "America/Los_Angeles" if ip == "93.0.0.9" else "Europe/London"
        return 200, json.dumps({"ip": ip, "timezone": zone}).encode()

    async def aget(url: str, timeout: float):
        return get(url, timeout)

    monkeypatch.setattr(_exit, "_direct_get", get)
    monkeypatch.setattr(_exit, "_adirect_get", aget)
    api = API({ROUTE: OK, "POST /v1/kasada/payload": {"payloadBase64": "AQ==", "tlUrl": "https://e/tl"}})
    call = {**SENSOR, "ip": "93.0.0.9"}
    client = make(ja.Akamai, api)
    client.generate_sensor(**call)
    client.generate_sensor(**call, timezone="Asia/Tokyo")
    make(ja.Akamai, api, no_exit_zone=True).generate_sensor(**call)
    ks = make(ja.Kasada, api)
    payload = dict(script="ips", ips_link="/x", page_url="https://e/", accept_language="en")
    ks.generate_payload(**payload, ip="93.0.0.9")
    # Kasada runs US zones only: a London exit sends none, and a given zone goes as it is.
    ks.generate_payload(**payload, ip="93.0.0.10")
    ks.generate_payload(**payload, ip="93.0.0.10", timezone="America/Chicago")
    zones = [s.body.get("timezone") for s in api.seen]
    assert zones == ["America/Los_Angeles", "Asia/Tokyo", None, "America/Los_Angeles", None, "America/Chicago"]
    assert asked == ["https://get.geojs.io/v1/ip/geo/93.0.0.9.json", "https://get.geojs.io/v1/ip/geo/93.0.0.10.json"]
