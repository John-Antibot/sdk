//! SEC-CPT, Akamai's HTTP 428 challenge. Its proof of work is computed here: no API call, no API key, no charge.
//!
//! For answer `i`, `SHA-256(sec + timestamp + nonce + (difficulty+i) + answer)`, read as a big-endian number, is divisible by
//! `difficulty+i`, where `sec` is the `sec_cpt` cookie up to its first `~`.

use std::collections::HashMap;

use base64::Engine;
use serde_json::Value;
use sha2::{Digest, Sha256};

use super::page::{attributes, tags};
use crate::{Error, Result};

/// What Akamai's own challenge script sends.
const SCRIPT_ANSWERS: i64 = 10;
// The work is the server's choice of input, so it is bounded. Expected hashes are about answers × difficulty: 150,000 for the
// observed difficulty of 15,000.
const MAX_ANSWERS: i64 = 32;
const MAX_WORK: i64 = 3_000_000;

/// A parsed 428 body, or the next round a reply carries (see [`parse_sec_challenge`]).
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct SecChallenge {
    /// `crypto`, `behavioral` or `adaptive`; empty for a later round parsed on its own.
    pub provider: String,
    /// The challenge's token.
    pub token: String,
    /// Hashed into the work.
    pub timestamp: i64,
    /// Hashed into the work.
    pub nonce: String,
    /// The divisor of the first answer.
    pub difficulty: i64,
    /// How many answers are asked for; 0 when the challenge does not say (ten are made).
    pub count: i64,
    /// The challenge's `timeout`.
    pub timeout: i64,
    /// How long the site makes a browser wait before it posts (`chlg_duration`).
    pub duration_sec: i64,
    /// The challenge page: `branding_cust_url`, else `branding_url_content`, else the iframe's `src`.
    pub branding_url: String,
    /// The `verify_url` of a behavioral challenge.
    pub verify_url: String,
}

/// What to do about one round of a challenge.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct SecCptStep {
    /// The challenge's provider.
    pub provider: String,
    /// The body to post as `text/plain;charset=UTF-8`; `None` for behavioral, which posts none.
    pub payload: Option<String>,
    /// Where `payload` posts, on the site.
    pub post_path: Option<String>,
    /// What to GET afterwards.
    pub verify_path: String,
    /// The challenge page, when the challenge names one.
    pub branding_path: Option<String>,
    /// How long to wait before posting.
    pub wait_seconds: u64,
    /// Whether a sensor chain is needed before verifying (behavioral and adaptive).
    pub sensors: bool,
}

/// How many answers to make, refusing a challenge that asks for more work than a real one does.
fn answer_count(difficulty: i64, count: i64) -> Result<i64> {
    let answers = if count > 0 { count } else { SCRIPT_ANSWERS };
    if difficulty <= 0 {
        return Err(Error::Input("akamai: challenge has no difficulty".into()));
    }
    if answers > MAX_ANSWERS || difficulty > MAX_WORK / answers {
        return Err(Error::Input(format!(
            "akamai: sec-cpt difficulty {difficulty} × {answers} answers is over the limit"
        )));
    }
    Ok(answers)
}

/// Whether `message`'s SHA-256, read big-endian, is divisible by `d`.
fn pow_hit(message: &[u8], d: u64) -> bool {
    Sha256::digest(message)
        .iter()
        .fold(0u64, |rem, &b| ((rem << 8) | u64::from(b)) % d)
        == 0
}

/// Appends a V8 `Math.random().toString(16)`: 53 random bits after the point, trailing zeros dropped.
fn push_math_random(out: &mut Vec<u8>, random: u64) {
    let v = (random >> 11).max(1) << 3;
    out.extend_from_slice(b"0.");
    for shift in (0..=52).rev().step_by(4) {
        out.push(b"0123456789abcdef"[((v >> shift) & 0xf) as usize]);
    }
    while out.last() == Some(&b'0') {
        out.pop();
    }
}

/// splitmix64: the answers only have to look like a browser's, not to be secret.
fn next_random(state: &mut u64) -> u64 {
    *state = state.wrapping_add(0x9e37_79b9_7f4a_7c15);
    let mut z = *state;
    z = (z ^ (z >> 30)).wrapping_mul(0xbf58_476d_1ce4_e5b9);
    z = (z ^ (z >> 27)).wrapping_mul(0x94d0_49bb_1331_11eb);
    z ^ (z >> 31)
}

/// The body to post, spaced as the challenge script writes it.
fn pow_payload(token: &str, answers: &[String]) -> String {
    format!(
        r#"{{"token": {}, "answers": {}}}"#,
        Value::from(token),
        Value::from(answers.to_vec())
    )
}

impl SecChallenge {
    /// Does the proof of work for this session's `sec_cpt` cookie and says what to do with it. It takes a fraction of a second at
    /// the difficulties seen (in an async task, run it with `tokio::task::spawn_blocking`). A behavioral challenge has no work,
    /// and needs no cookie.
    pub fn solve(&self, sec_cpt: &str) -> Result<SecCptStep> {
        let provider = self.provider.as_str();
        match provider {
            "crypto" | "behavioral" | "adaptive" => {}
            "" => {
                return Err(Error::Input(
                    "akamai: this sec-cpt round names no provider: set provider to the first challenge's (next_round does)"
                        .into(),
                ));
            }
            other => {
                return Err(Error::Input(format!(
                    "akamai: unknown sec-cpt provider {other:?}"
                )));
            }
        }
        let pow = provider != "behavioral";
        Ok(SecCptStep {
            provider: provider.into(),
            payload: pow
                .then(|| self.answers(sec_cpt).map(|a| pow_payload(&self.token, &a)))
                .transpose()?,
            post_path: pow.then(|| format!("/_sec/verify?provider={provider}")),
            verify_path: self.verify_path(),
            branding_path: Some(self.branding_url.clone()).filter(|b| !b.is_empty()),
            wait_seconds: u64::try_from(self.duration_sec).unwrap_or(0),
            sensors: provider != "crypto",
        })
    }

    /// Reads the reply to a posted proof of work, or to the verify request. A reply with a new token is another round: it keeps
    /// this challenge's provider and is solved and posted without waiting. `None` when the reply carries none.
    pub fn next_round(&self, reply: impl AsRef<[u8]>) -> Option<SecChallenge> {
        let mut next = parse_sec_challenge(reply).ok()?;
        if next.token.is_empty() || next.token == self.token {
            return None;
        }
        for (of_next, of_this) in [
            (&mut next.provider, &self.provider),
            (&mut next.branding_url, &self.branding_url),
            (&mut next.verify_url, &self.verify_url),
        ] {
            if of_next.is_empty() {
                of_next.clone_from(of_this);
            }
        }
        Some(next)
    }

    /// The final GET: the challenge's own for behavioral, else static.
    fn verify_path(&self) -> String {
        match self.verify_url.as_str() {
            url if self.provider != "behavioral" || url.is_empty() => {
                "/_sec/cp_challenge/verify".into()
            }
            url if url.starts_with('/') => url.into(),
            url => format!("/{url}"),
        }
    }

    fn answers(&self, sec_cpt: &str) -> Result<Vec<String>> {
        let sec = match sec_cpt.split_once('~') {
            Some((sec, _)) if !sec.is_empty() => sec,
            _ => {
                return Err(Error::Input(
                    "akamai: sec_cpt must be the sec_cpt cookie value (with its ~ fields)".into(),
                ));
            }
        };
        if self.token.is_empty() || self.nonce.is_empty() || self.timestamp <= 0 {
            return Err(Error::Input(
                "akamai: challenge has no token, timestamp and nonce".into(),
            ));
        }
        let count = answer_count(self.difficulty, self.count)?;
        let prefix = format!("{sec}{}{}", self.timestamp, self.nonce);
        let mut state = crate::kasada::random_u64();
        Ok((0..count)
            .map(|i| {
                let d = (self.difficulty + i) as u64;
                let mut message = format!("{prefix}{d}").into_bytes();
                let head = message.len();
                loop {
                    message.truncate(head);
                    push_math_random(&mut message, next_random(&mut state));
                    if pow_hit(&message, d) {
                        break String::from_utf8_lossy(&message[head..]).into_owned();
                    }
                }
            })
            .collect())
    }
}

/// The attributes of the first `<iframe>` that carries a challenge: `<iframe id="sec-cpt-if" provider="crypto"
/// challenge="<base64 JSON>" data-duration=5 src="…">`. Attributes may be unquoted, and the provider is on the tag.
fn challenge_iframe(body: &str) -> Option<HashMap<String, &str>> {
    tags(body, "<iframe")
        .into_iter()
        .map(|tag| attributes(tag).collect::<HashMap<_, _>>())
        .find(|attrs| attrs.contains_key("challenge"))
}

/// Parses a 428 body in either form (JSON, or the HTML iframe), or a reply that carries the next round (a token, no provider).
pub fn parse_sec_challenge(body: impl AsRef<[u8]>) -> Result<SecChallenge> {
    let not_sec_cpt = || Error::Decode("akamai: body is not a sec-cpt challenge".into());
    let text = String::from_utf8_lossy(body.as_ref());
    let iframe = challenge_iframe(&text);
    let attr = |name: &str| {
        iframe
            .as_ref()
            .and_then(|a| a.get(name))
            .copied()
            .unwrap_or_default()
    };
    let decoded = match &iframe {
        Some(_) => Some(
            base64::engine::general_purpose::STANDARD
                .decode(attr("challenge"))
                .map_err(|_| {
                    Error::Decode("akamai: sec-cpt iframe challenge is not base64 JSON".into())
                })?,
        ),
        None => None,
    };
    let data: Value = serde_json::from_slice(decoded.as_deref().unwrap_or(body.as_ref()))
        .map_err(|_| not_sec_cpt())?;
    let data = data.as_object().ok_or_else(not_sec_cpt)?;
    let string = |key: &str| data.get(key).and_then(Value::as_str).unwrap_or_default();
    let integer = |key: &str| data.get(key).and_then(Value::as_i64).unwrap_or(0);
    let first = |values: &[&str]| {
        values
            .iter()
            .find(|v| !v.is_empty())
            .map_or_else(String::new, ToString::to_string)
    };
    let challenge = SecChallenge {
        provider: first(&[string("provider"), attr("provider")]),
        token: string("token").into(),
        timestamp: integer("timestamp"),
        nonce: string("nonce").into(),
        difficulty: integer("difficulty"),
        count: integer("count"),
        timeout: integer("timeout"),
        duration_sec: match integer("chlg_duration") {
            0 => attr("data-duration").parse().unwrap_or(0),
            seconds => seconds,
        },
        branding_url: first(&[
            string("branding_cust_url"),
            string("branding_url_content"),
            attr("src"),
        ]),
        verify_url: string("verify_url").into(),
    };
    if string("sec-cp-challenge") != "true"
        && challenge.provider.is_empty()
        && (challenge.token.is_empty() || challenge.nonce.is_empty() || challenge.difficulty <= 0)
    {
        return Err(not_sec_cpt());
    }
    Ok(challenge)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn vectors() -> Value {
        serde_json::from_str(include_str!("../../../akamai/testdata/vectors.json")).unwrap()
    }

    fn text(v: &Value) -> &str {
        v.as_str().unwrap()
    }

    #[test]
    fn proof_of_work_against_the_shared_vectors() {
        let v = vectors();
        let chrome = &v["chrome"];
        let sec = text(&chrome["cookie"]).split('~').next().unwrap();
        let prefix = format!("{sec}{}{}", chrome["timestamp"], text(&chrome["nonce"]));
        for (i, answer) in chrome["answers"].as_array().unwrap().iter().enumerate() {
            let d = chrome["difficulty"].as_u64().unwrap() + i as u64;
            let message = format!("{prefix}{d}{}", text(answer));
            assert!(
                pow_hit(message.as_bytes(), d),
                "the browser's answer {answer}"
            );
        }
        for hit in v["hits"].as_array().unwrap() {
            let d = hit["d"].as_u64().unwrap();
            let message = format!("{}{d}{}", text(&hit["prefix"]), text(&hit["answer"]));
            assert_eq!(
                pow_hit(message.as_bytes(), d),
                hit["hit"].as_bool().unwrap(),
                "{hit}"
            );
        }
        let answers: Vec<String> = serde_json::from_value(v["payload"]["answers"].clone()).unwrap();
        assert_eq!(
            pow_payload(text(&v["payload"]["token"]), &answers),
            text(&v["payload"]["want"])
        );
        for bound in v["bounds"].as_array().unwrap() {
            let got = answer_count(
                bound["difficulty"].as_i64().unwrap(),
                bound["count"].as_i64().unwrap(),
            );
            assert_eq!(
                got.unwrap_or(0),
                bound["answers"].as_i64().unwrap(),
                "{bound}"
            );
        }
    }

    #[test]
    fn answers_are_shaped_like_math_random() {
        let mut state = 428;
        let mut longest = 0;
        for _ in 0..2000 {
            let mut out = Vec::new();
            push_math_random(&mut out, next_random(&mut state));
            assert!(out.starts_with(b"0.") && out.len() > 2 && out.len() <= 16);
            assert!(out[2..].iter().all(u8::is_ascii_hexdigit) && out.last() != Some(&b'0'));
            // 53 bits: a 14th hex digit can only be 8
            assert!(out.len() < 16 || out[15] == b'8');
            longest = longest.max(out.len());
        }
        assert_eq!(longest, 16);
        let mut zero = Vec::new();
        push_math_random(&mut zero, 0);
        assert_eq!(zero, b"0.00000000000008");
    }
}
