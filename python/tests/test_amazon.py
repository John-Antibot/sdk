from __future__ import annotations

import base64
from typing import Any, Dict, List

import pytest

import john_antibot as ja
from john_antibot import amazon

from .conftest import API

METADATA = {"metadata1": "ECdITeCs:abc", "waitMs": 4120, "session": "acct-17", "headers": {"sec-ch-ua-mobile": "?0"}}
WAF = {"path": "mp_verify", "contentType": "multipart/form-data; boundary=x", "body": "LS14DQo=", "waitMs": 900, "session": "acct-17", "headers": {"dpr": "2"}}
REQUIRED = (422, {"error": "script_required", "session": "acct-17"})
ROUTES = ("POST /v1/amazon/metadata", "POST /v1/amazon/waf")
RXC = "POST /v1/amazon/rxc"


def metadata_args(**more: Any) -> Dict[str, Any]:
    return {"script": "fwcim", "page_url": "https://www.example.com/ap/signin", **more}


def waf_args(**more: Any) -> Dict[str, Any]:
    return {
        "page_url": "https://www.example.com/", "script": "challenge", "goku": amazon.Goku("k", "i", "c"),
        "inputs": {"challenge": {"input": "x", "region": "us-east-1"}, "difficulty": 1}, **more,
    }


def test_metadata(make):
    api = API({ROUTES[0]: METADATA})
    out = make(ja.Amazon, api, org_key="org").metadata(**metadata_args(
        session="acct-17", user_agent="UA", timezone="America/Los_Angeles", referrer="https://www.example.com/",
        scripts=amazon.Scripts(["https://m.example.com/a.js"], [-314038750]),
        fields=[
            amazon.Field("ap_email_login", 16, checksum="616DF5A1"), amazon.Field("ap_otp_code", 6, "tel"),
            amazon.Field("auth-credential-autofill-hint"),
        ],
        loaded_at=1798257113.88,
    ))
    assert api.last.headers["x-api-key"] == "key" and api.last.headers["x-org-key"] == "org"
    assert sorted(api.last.body) == ["fields", "loadedAt", "pageUrl", "referrer", "script", "scripts", "session", "timezone", "userAgent"]
    assert api.last.body["fields"] == [
        {"id": "ap_email_login", "length": 16, "checksum": "616DF5A1"},
        {"id": "ap_otp_code", "type": "tel", "length": 6},
        {"id": "auth-credential-autofill-hint", "length": 0},
    ]
    assert api.last.body["scripts"] == {"urls": ["https://m.example.com/a.js"], "inlineHashes": [-314038750]}
    assert api.last.body["loadedAt"] == 1798257113880
    assert out == amazon.MetadataResult("ECdITeCs:abc", 4120, "acct-17", {"sec-ch-ua-mobile": "?0"})


def test_metadata_sends_empty_lists(make):
    api = API({ROUTES[0]: METADATA})
    make(ja.Amazon, api).metadata(**metadata_args())
    assert sorted(api.last.body) == ["fields", "pageUrl", "script", "scripts"]
    assert api.last.body["scripts"] == {"urls": [], "inlineHashes": []} and api.last.body["fields"] == []


def test_waf(make):
    api = API({ROUTES[1]: WAF})
    out = make(ja.Amazon, api).waf(**waf_args())
    assert sorted(api.last.body) == ["goku", "inputs", "pageUrl", "script"]
    assert api.last.body["goku"] == {"key": "k", "iv": "i", "context": "c"}
    assert api.last.body["inputs"] == waf_args()["inputs"]
    assert out == amazon.WafResult("mp_verify", "multipart/form-data; boundary=x", b"--x\r\n", 900, "acct-17", {"dpr": "2"})


def test_rxc(make):
    reply = {"url": "https://www.example.com/next?__rxc=a", "waitMs": 300, "session": "acct-17"}
    api = API({RXC: reply})
    client = make(ja.Amazon, api)
    out = client.rxc(session="acct-17", user_agent="UA", page_url="https://www.example.com/nojavascript", script="rx")
    assert sorted(api.last.body) == ["pageUrl", "script", "session", "userAgent"]
    assert out == amazon.RxcResult(url="https://www.example.com/next?__rxc=a", wait_ms=300, session="acct-17")
    for args in ({"page_url": "", "script": "rx"}, {"page_url": "https://e/"}):
        with pytest.raises(ValueError):
            client.rxc(**args)
    assert len(api.seen) == 1
    # A page that runs the check itself sends its key and zone, and gets its cookie's value.
    api = API({RXC: {"value": "AAB", "waitMs": 1200, "session": "acct-17"}})
    cookie = make(ja.Amazon, api).rxc(
        session="acct-17", user_agent="UA", timezone="America/Los_Angeles", ip="203.0.113.1",
        page_url="https://www.example.com/ax/claim", key="9f3a01c2", script="rx",
    )
    assert sorted(api.last.body) == ["ip", "key", "pageUrl", "script", "session", "timezone", "userAgent"]
    assert api.last.body["key"] == "9f3a01c2"
    assert cookie == amazon.RxcResult(value="AAB", wait_ms=1200, session="acct-17")
    with pytest.raises(ja.ApiError) as err:
        make(ja.Amazon, API({RXC: (422, {"error": "script_unsupported"})})).rxc(page_url="https://e/", script="rx")
    assert ja.is_script_unsupported(err.value) and not ja.is_script_required(err.value)
    with pytest.raises(ValueError, match="without a url or a value"):
        make(ja.Amazon, API({RXC: {"waitMs": 1}})).rxc(page_url="https://e/", script="rx")


def test_rxc_with_cmc(make):
    rid = "ABCDEFGHIJ0123456789"
    blank = base64.b64encode(b"time1|" + bytes(20) + b"|rest").decode()
    api = API({RXC: {"value": "AAB", "cmc": blank, "waitMs": 4000, "session": "s"}})
    page = amazon.Cmc(key="9f3a01c2", request_id=rid, page_type="Detail", open_ms=4000, previous="held")
    out = make(ja.Amazon, api).rxc(page_url="https://e/", script="rx", cmc=page)
    # The request id and the cmc held stay here.
    assert api.last.body["cmc"] == {"key": "9f3a01c2", "pageType": "Detail", "openMs": 4000, "had": True}
    assert out.cmc == base64.b64encode(f"time1|{rid}|rest".encode()).decode()
    # The order list sets no rxc, and a page left at once keeps the cmc held.
    api = API({RXC: {"noValue": True, "waitMs": 900, "session": "s"}})
    client = make(ja.Amazon, api)
    kept = client.rxc(page_url="https://e/", script="rx", cmc=amazon.Cmc(key="9f3a01c2", request_id=rid, previous="held"))
    assert (kept.cmc, kept.no_value, api.last.body["cmc"]) == ("held", True, {"key": "9f3a01c2", "had": True})
    with pytest.raises(ValueError, match="ue_id"):
        client.rxc(page_url="https://e/", script="rx", cmc=amazon.Cmc(key="9f3a01c2", request_id="short"))
    assert len(api.seen) == 1


def _named(api: API) -> List[str]:
    return ["+".join(k for k in ("script", "scriptHash") if k in s.body) for s in api.seen]


def test_a_script_is_sent_once(make):
    api = API({ROUTES[0]: [METADATA, METADATA, REQUIRED, METADATA]})
    client = make(ja.Amazon, api)
    for _ in range(3):
        client.metadata(**metadata_args())
    assert _named(api) == ["script", "scriptHash", "scriptHash", "script"]
    assert api.seen[1].body["scriptHash"] == amazon.script_hash("fwcim")


@pytest.mark.parametrize(
    "extra,replies,sent",
    [
        ({"script_hash": "ab"}, [REQUIRED, WAF], ["scriptHash", "script"]),
        ({"script": "", "script_hash": "ab"}, [REQUIRED], ["scriptHash"]),
        ({"script_hash": "ab"}, [REQUIRED], ["scriptHash", "script"]),
        ({}, [REQUIRED], ["script"]),
    ],
)
def test_script_required_is_retried_once(make, extra, replies, sent):
    api = API({ROUTES[1]: list(replies)})
    client = make(ja.Amazon, api)
    if len(replies) == 1:
        with pytest.raises(ja.ApiError) as err:
            client.waf(**waf_args(**extra))
        assert ja.is_script_required(err.value)
    else:
        client.waf(**waf_args(**extra))
    assert _named(api) == sent


def test_a_large_script_is_compressed(make):
    api = API({ROUTES[1]: WAF})
    make(ja.Amazon, api).waf(**waf_args(script="x" * (40 << 10)))
    assert api.last.headers["content-encoding"] == "gzip"


def test_missing_inputs_are_refused_before_the_call(make):
    api = API({})
    client = make(ja.Amazon, api)
    for args in (metadata_args(page_url=""), metadata_args(script="")):
        with pytest.raises(ValueError):
            client.metadata(**args)
    for extra in ({"page_url": ""}, {"script": ""}, {"goku": amazon.Goku("k", "i", "")}, {"inputs": {}}):
        with pytest.raises(ValueError):
            client.waf(**waf_args(**extra))
    assert not api.seen


@pytest.mark.parametrize(
    "status,predicate",
    [(400, ja.is_bad_request), (402, ja.is_insufficient_balance), (403, ja.is_site_not_approved), (429, ja.is_rate_limited)],
)
def test_refusals(make, status, predicate):
    with pytest.raises(ja.ApiError) as err:
        make(ja.Amazon, API({ROUTES[0]: (status, {"error": "no"})})).metadata(**metadata_args())
    assert predicate(err.value) and err.value.message == "no"


def test_unsupported_challenges_and_empty_answers(make):
    with pytest.raises(ja.ApiError) as err:
        make(ja.Amazon, API({ROUTES[1]: (422, {"error": "challenge_unsupported"})})).waf(**waf_args())
    assert ja.is_challenge_unsupported(err.value) and not ja.is_script_required(err.value)
    empty = make(ja.Amazon, API({ROUTES[0]: {}, ROUTES[1]: {}}))
    with pytest.raises(ValueError, match="without metadata1"):
        empty.metadata(**metadata_args())
    with pytest.raises(ValueError, match="without a body"):
        empty.waf(**waf_args())
