"""Python client for the John Antibot DataDome, Cloudflare, reCAPTCHA, Kasada, Akamai, Amazon and ThreatMetrix APIs and your account's balance."""

from ._http import DEFAULT_ENDPOINT
from .account import Account, AsyncAccount
from .akamai import Akamai, AsyncAkamai
from .amazon import Amazon, AsyncAmazon
from .cloudflare import AsyncCloudflare, Cloudflare
from .datadome import AsyncDataDome, DataDome
from .recaptcha import AsyncRecaptcha, Recaptcha
from .kasada import AsyncKasada, Kasada
from .threatmetrix import AsyncThreatMetrix, ThreatMetrix
from .errors import (
    ApiError,
    JobError,
    JohnAntibotError,
    is_bad_key,
    is_bad_request,
    is_challenge_unsupported,
    is_declined,
    is_hardblock,
    is_insufficient_balance,
    is_no_challenge,
    is_puzzle_unsupported,
    is_rate_limited,
    is_rotating_proxy,
    is_script_required,
    is_script_unsupported,
    is_site_not_approved,
)

__version__ = "0.16.0"

__all__ = [
    "DEFAULT_ENDPOINT",
    "Account",
    "Akamai",
    "Amazon",
    "ApiError",
    "AsyncAccount",
    "AsyncAkamai",
    "AsyncAmazon",
    "AsyncCloudflare",
    "AsyncDataDome",
    "AsyncRecaptcha",
    "AsyncKasada",
    "AsyncThreatMetrix",
    "Cloudflare",
    "DataDome",
    "JobError",
    "JohnAntibotError",
    "Recaptcha",
    "Kasada",
    "ThreatMetrix",
    "is_bad_key",
    "is_bad_request",
    "is_challenge_unsupported",
    "is_declined",
    "is_hardblock",
    "is_insufficient_balance",
    "is_no_challenge",
    "is_puzzle_unsupported",
    "is_rate_limited",
    "is_rotating_proxy",
    "is_script_required",
    "is_script_unsupported",
    "is_site_not_approved",
]
