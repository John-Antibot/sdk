"""SEC-CPT, Akamai's HTTP 428 challenge. Its proof of work is computed here: no API call, no API key, no charge.

For answer i, SHA-256(sec + timestamp + nonce + (difficulty+i) + answer), read as a big-endian number, is divisible by
difficulty+i, where sec is the sec_cpt cookie up to its first "~".
"""

from __future__ import annotations

import base64
import hashlib
import json
import random
import re
from dataclasses import dataclass
from typing import Any, Dict, List, Optional, Union

# What Akamai's own challenge script sends.
_SCRIPT_ANSWERS = 10
# The work is the server's choice of input, so it is bounded. Expected hashes are about answers x difficulty: 150,000 for the
# observed difficulty of 15,000.
_MAX_ANSWERS = 32
_MAX_WORK = 3_000_000


@dataclass
class SecCptStep:
    """What to do about one round of a challenge."""

    provider: str
    # The body to post as text/plain;charset=UTF-8; "" for behavioral, which posts none.
    payload: str
    # Where payload posts, on the site; "" when there is none.
    post_path: str
    # What to GET afterwards.
    verify_path: str
    # The challenge page, when the challenge names one.
    branding_path: str
    # How long to wait before posting.
    wait_seconds: int
    # Whether a sensor chain is needed before verifying (behavioral and adaptive).
    sensors: bool


def _answer_count(difficulty: int, count: int) -> int:
    """How many answers to make, refusing a challenge that asks for more work than a real one does."""
    answers = count if count > 0 else _SCRIPT_ANSWERS
    if difficulty <= 0:
        raise ValueError("akamai: challenge has no difficulty")
    if answers > _MAX_ANSWERS or difficulty > _MAX_WORK // answers:
        raise ValueError(f"akamai: sec-cpt difficulty {difficulty} x {answers} answers is over the limit")
    return answers


def _pow_hit(message: str, d: int) -> bool:
    """Whether message's SHA-256, read big-endian, is divisible by d."""
    return int.from_bytes(hashlib.sha256(message.encode()).digest(), "big") % d == 0


def _math_random() -> str:
    """A V8 Math.random().toString(16): 53 random bits after the point, trailing zeros dropped."""
    return "0." + format(max(random.getrandbits(53), 1) << 3, "014x").rstrip("0")


def _pow_payload(token: str, answers: List[str]) -> str:
    """The body to post, spaced as the challenge script writes it."""
    listed = json.dumps(answers, separators=(",", ":"))
    return f'{{"token": {json.dumps(token, ensure_ascii=False)}, "answers": {listed}}}'


@dataclass
class SecChallenge:
    """A parsed 428 body, or the next round a reply carries (see parse_sec_challenge)."""

    # "crypto", "behavioral" or "adaptive"; "" for a later round parsed on its own.
    provider: str = ""
    token: str = ""
    timestamp: int = 0
    nonce: str = ""
    difficulty: int = 0
    # How many answers are asked for; 0 when the challenge does not say (ten are made).
    count: int = 0
    timeout: int = 0
    # How long the site makes a browser wait before it posts (chlg_duration).
    duration_sec: int = 0
    # The challenge page: branding_cust_url, else branding_url_content, else the iframe's src.
    branding_url: str = ""
    # The verify_url of a behavioral challenge.
    verify_url: str = ""

    def solve(self, sec_cpt: str = "") -> SecCptStep:
        """Do the proof of work for this session's sec_cpt cookie and say what to do with it.

        It takes a fraction of a second at the difficulties seen; in asyncio, ``await asyncio.to_thread(challenge.solve, sec_cpt)``.
        A behavioral challenge has no work, and needs no cookie.
        """
        if not self.provider:
            raise ValueError("akamai: this sec-cpt round names no provider: set provider to the first challenge's (next_round does)")
        if self.provider not in ("crypto", "behavioral", "adaptive"):
            raise ValueError(f"akamai: unknown sec-cpt provider {self.provider!r}")
        pow_needed = self.provider != "behavioral"
        return SecCptStep(
            provider=self.provider,
            payload=_pow_payload(self.token, self._answers(sec_cpt)) if pow_needed else "",
            post_path=f"/_sec/verify?provider={self.provider}" if pow_needed else "",
            verify_path=self._verify_path(),
            branding_path=self.branding_url,
            wait_seconds=self.duration_sec,
            sensors=self.provider != "crypto",
        )

    def next_round(self, reply: Union[str, bytes]) -> Optional[SecChallenge]:
        """Read the reply to a posted proof of work, or to the verify request.

        A reply with a new token is another round: it keeps this challenge's provider and is solved and posted without waiting.
        None when the reply carries none.
        """
        try:
            nxt = parse_sec_challenge(reply)
        except ValueError:
            return None
        if not nxt.token or nxt.token == self.token:
            return None
        nxt.provider = nxt.provider or self.provider
        nxt.branding_url = nxt.branding_url or self.branding_url
        nxt.verify_url = nxt.verify_url or self.verify_url
        return nxt

    def _verify_path(self) -> str:
        if self.provider == "behavioral" and self.verify_url:
            return self.verify_url if self.verify_url.startswith("/") else "/" + self.verify_url
        return "/_sec/cp_challenge/verify"

    def _answers(self, sec_cpt: str) -> List[str]:
        sec, found, _ = sec_cpt.partition("~")
        if not found or not sec:
            raise ValueError("akamai: sec_cpt must be the sec_cpt cookie value (with its ~ fields)")
        if not self.token or not self.nonce or self.timestamp <= 0:
            raise ValueError("akamai: challenge has no token, timestamp and nonce")
        count = _answer_count(self.difficulty, self.count)
        prefix = f"{sec}{self.timestamp}{self.nonce}"
        answers: List[str] = []
        for i in range(count):
            d = self.difficulty + i
            head = f"{prefix}{d}"
            answer = _math_random()
            while not _pow_hit(head + answer, d):
                answer = _math_random()
            answers.append(answer)
        return answers


# The HTML form: <iframe id="sec-cpt-if" provider="crypto" challenge="<base64 JSON>" data-duration=5 src="…">. Attributes may be
# unquoted, and the provider is on the tag, not in the JSON.
_IFRAME_TAG = re.compile(r"<iframe\b[^>]*\bchallenge\s*=[^>]*>", re.IGNORECASE | re.ASCII)
_IFRAME_ATTR = re.compile(r"""([^\s"'<>/=]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'<>]+))""", re.ASCII)

_NOT_SEC_CPT = "akamai: body is not a sec-cpt challenge"


def parse_sec_challenge(body: Union[str, bytes]) -> SecChallenge:
    """Parse a 428 body in either form (JSON, or the HTML iframe), or a reply that carries the next round (a token, no provider).

    ValueError when the body is neither.
    """
    text = body.decode("utf-8", "replace") if isinstance(body, bytes) else body
    attrs: Dict[str, str] = {}
    raw = text
    tag = _IFRAME_TAG.search(text)
    if tag:
        for name, double, single, bare in _IFRAME_ATTR.findall(tag.group(0)):
            attrs[name.lower()] = double or single or bare
        try:
            raw = base64.b64decode(attrs.get("challenge", ""), validate=True).decode()
        except ValueError as err:
            raise ValueError("akamai: sec-cpt iframe challenge is not base64 JSON") from err
    try:
        data: Any = json.loads(raw)
    except ValueError as err:
        raise ValueError(_NOT_SEC_CPT) from err
    if not isinstance(data, dict):
        raise ValueError(_NOT_SEC_CPT)

    def string(key: str) -> str:
        value = data.get(key)
        return value if isinstance(value, str) else ""

    def integer(key: str) -> int:
        value = data.get(key)
        return value if isinstance(value, int) and not isinstance(value, bool) else 0

    duration = attrs.get("data-duration", "")
    challenge = SecChallenge(
        provider=string("provider") or attrs.get("provider", ""),
        token=string("token"),
        timestamp=integer("timestamp"),
        nonce=string("nonce"),
        difficulty=integer("difficulty"),
        count=integer("count"),
        timeout=integer("timeout"),
        duration_sec=integer("chlg_duration") or (int(duration) if re.fullmatch(r"[0-9]+", duration) else 0),
        branding_url=string("branding_cust_url") or string("branding_url_content") or attrs.get("src", ""),
        verify_url=string("verify_url"),
    )
    if (
        string("sec-cp-challenge") != "true"
        and not challenge.provider
        and (not challenge.token or not challenge.nonce or challenge.difficulty <= 0)
    ):
        raise ValueError(_NOT_SEC_CPT)
    return challenge
