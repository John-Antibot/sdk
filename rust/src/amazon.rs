//! Amazon sign-in: the parts that need John Antibot's compute, the answers to Amazon's two browser checks (RXC, and AWS WAF's
//! challenge) and the sign-in form's `metadata1`. Your client makes every request to Amazon and reads its pages; the password, the 2FA key and the email are never
//! sent to the API.
//!
//! ```no_run
//! use john_antibot::amazon;
//!
//! # async fn run(goku: amazon::Goku, challenge_js: String, inputs: String, scripts: amazon::Scripts, fwcim_js: String)
//! #     -> john_antibot::Result<()> {
//! let client = amazon::Client::new(&std::env::var("JOHNANTIBOT_API_KEY").unwrap());
//!
//! // A 202 page: its gokuProps, its challenge.js and the reply of the challenge's /inputs.
//! let waf = client
//!     .waf(amazon::WafInput {
//!         page_url: "https://www.amazon.com/".into(),
//!         goku,
//!         script: challenge_js,
//!         inputs,
//!         ..Default::default()
//!     })
//!     .await?; // post waf.body to <directory of challenge.js>/<waf.path>?region=<region of the inputs>
//!
//! // A sign-in form.
//! let form = client
//!     .metadata(amazon::MetadataInput {
//!         session: Some(waf.session),
//!         page_url: "https://www.amazon.com/ap/signin".into(),
//!         script: fwcim_js,
//!         scripts,
//!         fields: vec![amazon::Field {
//!             id: "ap_password".into(),
//!             length: 12,
//!             ..Default::default()
//!         }],
//!         ..Default::default()
//!     })
//!     .await?; // post form.metadata1 as metadata1, form.wait_ms after you loaded the page
//! # Ok(())
//! # }
//! ```

use std::collections::{BTreeMap, HashSet};
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use base64::Engine as _;
use serde::de::{DeserializeOwned, Error as _};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::{Map, Value};

use crate::http::{Builder, Core, put};
use crate::{Error, Result};

pub use crate::akamai::script_hash;

const DEFAULT_TIMEOUT: Duration = Duration::from_secs(60);

/// Sends API calls. Cheap to clone; safe to share across tasks.
#[derive(Debug, Clone)]
pub struct Client {
    core: Arc<Core>,
    /// The hashes of the scripts the API has taken. A script changes a few times a day at most.
    held: Arc<Mutex<HashSet<String>>>,
}

impl Builder<Client> {
    /// Builds the client.
    pub fn build(self) -> Result<Client> {
        Ok(Client {
            core: Arc::new(self.core("amazon", "/v1/amazon", DEFAULT_TIMEOUT)?),
            held: Arc::default(),
        })
    }
}

/// What a page loads: the script URLs and the hash of each inline script.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct Scripts {
    /// The script URLs.
    pub urls: Vec<String>,
    /// The hash of each inline script.
    pub inline_hashes: Vec<i32>,
}

/// One input of a form. It carries no value: the number of characters typed, and for the email their checksum.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct Field {
    /// The input's id on the page.
    pub id: String,
    /// The input's type attribute, when it is not `text`, `password` or `email`: `tel`.
    #[serde(rename = "type", skip_serializing_if = "Option::is_none")]
    pub input_type: Option<String>,
    /// The number of characters typed; 0 for an input you did not touch.
    pub length: usize,
    /// The CRC32 of the email, in 8 hex digits. No other input has one.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub checksum: Option<String>,
}

/// `window.gokuProps` of a challenge page (status 202).
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct Goku {
    /// `key`.
    pub key: String,
    /// `iv`.
    pub iv: String,
    /// `context`.
    pub context: String,
}

/// One post of a sign-in form, for its `metadata1` field.
#[derive(Debug, Clone, Default)]
pub struct MetadataInput {
    /// Keeps one machine: the same session has the same screen, GPU, canvas, lsUbid and time zone. `None` for a new one; send the
    /// result's `session` from then on. Up to 256 characters.
    pub session: Option<String>,
    /// The browser you fetch and post as.
    pub user_agent: Option<String>,
    /// The zone of the exit, for example `America/Los_Angeles`. Or set `ip`, the exit's address, and it is looked up.
    pub timezone: Option<String>,
    /// The exit's address.
    pub ip: Option<String>,
    /// The URL of the page with the form.
    pub page_url: String,
    /// The page before it.
    pub referrer: Option<String>,
    /// The page's FWCIMAssets script. Keep it set: it is sent once, then only its hash.
    pub script: String,
    /// Sent in place of `script` when set (see [`script_hash`]).
    pub script_hash: Option<String>,
    /// What the page loads.
    pub scripts: Scripts,
    /// The form's inputs, in page order.
    pub fields: Vec<Field>,
    /// When you loaded the page.
    pub loaded_at: Option<SystemTime>,
}

/// The answer of a metadata call.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct MetadataResult {
    /// The value of the form's `metadata1` field.
    pub metadata1: String,
    /// How long after loading the page the payload says the form was sent. Wait that long before you post.
    pub wait_ms: u64,
    /// The machine the payload was made as. Send it in the next call.
    pub session: String,
    /// The client hints of that machine. Send them with your requests to Amazon.
    pub headers: BTreeMap<String, String>,
}

/// One answer to an AWS WAF challenge. The fields it shares with [`MetadataInput`] mean the same.
#[derive(Debug, Clone, Default)]
pub struct WafInput {
    /// As [`MetadataInput::session`].
    pub session: Option<String>,
    /// The browser you fetch and post as.
    pub user_agent: Option<String>,
    /// The zone of the exit, or set `ip`.
    pub timezone: Option<String>,
    /// The exit's address.
    pub ip: Option<String>,
    /// The page that was answered with the challenge.
    pub page_url: String,
    /// The page's `window.gokuProps`.
    pub goku: Goku,
    /// The page's challenge.js.
    pub script: String,
    /// Sent in place of `script` when set.
    pub script_hash: Option<String>,
    /// The reply of the challenge's `/inputs`, as it came.
    pub inputs: String,
    /// The aws-waf-token cookie you hold, when you hold one.
    pub existing_token: Option<String>,
}

/// What to post to `<directory of challenge.js>/<path>?region=<region>`, where `region` is `challenge.region` of the inputs. The
/// reply of that post is `{"token": …}`, the aws-waf-token cookie; when it has `inputs` instead, call [`Client::waf`] with them.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct WafResult {
    /// `mp_verify` or `verify`.
    pub path: String,
    /// The content type to post the body with.
    pub content_type: String,
    /// The body to post.
    #[serde(deserialize_with = "from_base64")]
    pub body: Vec<u8>,
    /// How long the challenge should seem to have taken. Wait that long before you post.
    pub wait_ms: u64,
    /// The machine the answer was made as.
    pub session: String,
    /// The client hints of that machine.
    pub headers: BTreeMap<String, String>,
}

/// One run of Amazon's own browser check (`window.rx`). A new browser is sent through a page of its own (`/nojavascript`) before
/// the sign-in form, and some pages run the check themselves and keep its answer in the cookie `rxc`.
#[derive(Debug, Clone, Default)]
pub struct RxcInput {
    /// As [`MetadataInput::session`].
    pub session: Option<String>,
    /// The browser you fetch and post as.
    pub user_agent: Option<String>,
    /// The zone of the exit, or set `ip`. For a page that runs the check itself.
    pub timezone: Option<String>,
    /// The exit's address.
    pub ip: Option<String>,
    /// The whole URL of the page.
    pub page_url: String,
    /// For a page that runs the check itself: `rx.h(userAgent + window.rx.sid)` as 8 hex digits, computed by you, so that the
    /// session id stays with you. `None` for `/nojavascript`.
    pub key: Option<String>,
    /// Every `rx.ex64("…","load")` call of the page, as written, in page order, joined by `"\n"`, and nothing else of the page.
    /// Keep it set: it is sent once, then only its hash.
    pub script: String,
    /// Sent in place of `script` when set.
    pub script_hash: Option<String>,
    /// Asks for the page's cookie `cmc` too: for a page that loads LatencyInteractiveAsset.
    pub cmc: Option<Cmc>,
}

/// A page whose cookie `cmc` you want: what Amazon's latency script keeps of the visitor's mouse, clicks and scrolling on it.
/// Set [`RxcResult::cmc`] with `Domain=.amazon.com; Path=/; Max-Age=300; Secure; SameSite=Lax`.
#[derive(Debug, Clone, Default)]
pub struct Cmc {
    /// `rx.h("<NONE>" + window.ue.sid)` as 8 hex digits, computed by you.
    pub key: String,
    /// The page's `ue_id`, 20 characters. It is not sent: the client puts it into the cookie.
    pub request_id: String,
    /// The page's `ue_pty`, empty when it has none.
    pub page_type: String,
    /// How long after loading the page you will send your next request. 0: a few seconds, see [`RxcResult::wait_ms`].
    pub open_ms: u64,
    /// The `cmc` you hold, empty without one. It is not sent; the result keeps it when the page would not rewrite it.
    pub previous: String,
}

/// `url` for `/nojavascript`, `value` for a page that runs the check itself; the other is empty.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct RxcResult {
    /// Where to go from `/nojavascript`, with that page as Referer.
    pub url: String,
    /// The page's cookie `rxc` (`path=/; max-age=86400`, on the page's host).
    pub value: String,
    /// The page sets no cookie `rxc` (Amazon's order list).
    pub no_value: bool,
    /// The cookie `cmc` to hold when you leave the page, when you asked: a new one, or the `previous` you gave.
    pub cmc: String,
    /// How long after you loaded the page to go to `url`, to set `value` or to send your next request.
    pub wait_ms: u64,
    /// The machine the answer was made as.
    pub session: String,
}

/// A cmc with the page's request id put into the 20 bytes the API left blank, after the time and `1|`.
fn with_request_id(cmc: &str, request_id: &str) -> Result<String> {
    let engine = base64::engine::general_purpose::STANDARD;
    let mut value = engine.decode(cmc).unwrap_or_default();
    let blank = value
        .get_mut(6..26)
        .ok_or_else(|| Error::Decode("amazon: the API answered with a cmc that is none".into()))?;
    blank
        .iter_mut()
        .zip(request_id.bytes())
        .for_each(|(b, c)| *b ^= c);
    Ok(engine.encode(value))
}

fn from_base64<'de, D: Deserializer<'de>>(d: D) -> std::result::Result<Vec<u8>, D::Error> {
    base64::engine::general_purpose::STANDARD
        .decode(String::deserialize(d)?)
        .map_err(D::Error::custom)
}

impl Client {
    /// A client for the hosted API with your API key.
    ///
    /// # Panics
    ///
    /// When the TLS backend cannot be initialized. Use [`Client::builder`] to handle it.
    pub fn new(api_key: &str) -> Self {
        Self::builder(api_key)
            .build()
            .expect("john_antibot: build HTTP client")
    }

    /// A builder: `org_key`, `endpoint`, `timeout`, `http_client`.
    pub fn builder(api_key: &str) -> Builder<Client> {
        Builder::new(api_key)
    }

    /// The API root this client calls.
    pub fn endpoint(&self) -> &str {
        &self.core.endpoint
    }

    /// Amazon's own browser check: the URL that passes it, or the value of a page's `rxc` cookie.
    pub async fn rxc(&self, input: RxcInput) -> Result<RxcResult> {
        if input.page_url.is_empty() || (input.script.is_empty() && is_blank(&input.script_hash)) {
            return Err(Error::Input(
                "amazon: rxc needs page_url and script or script_hash".into(),
            ));
        }
        let mut body = Map::new();
        put(&mut body, "session", input.session.as_deref());
        put(&mut body, "userAgent", input.user_agent.as_deref());
        put(&mut body, "timezone", input.timezone.as_deref());
        put(&mut body, "ip", input.ip.as_deref());
        put(&mut body, "pageUrl", Some(&input.page_url));
        put(&mut body, "key", input.key.as_deref());
        if let Some(cmc) = &input.cmc {
            if cmc.request_id.len() != 20 {
                return Err(Error::Input(
                    "amazon: rxc needs the page's request id (ue_id), 20 characters, for its cmc"
                        .into(),
                ));
            }
            // The request id and the cookie held stay here.
            let mut page = Map::new();
            put(&mut page, "key", Some(&cmc.key));
            put(&mut page, "pageType", Some(&cmc.page_type));
            if cmc.open_ms > 0 {
                page.insert("openMs".into(), cmc.open_ms.into());
            }
            if !cmc.previous.is_empty() {
                page.insert("had".into(), true.into());
            }
            body.insert("cmc".into(), Value::Object(page));
        }
        let mut out: RxcResult = self
            .send("/rxc", body, &input.script, input.script_hash.as_deref())
            .await?;
        if out.url.is_empty() && out.value.is_empty() && !out.no_value {
            return Err(Error::Decode(
                "amazon: the API answered without a url or a value".into(),
            ));
        }
        if let Some(cmc) = input.cmc {
            out.cmc = match out.cmc.is_empty() {
                true => cmc.previous,
                false => with_request_id(&out.cmc, &cmc.request_id)?,
            };
        }
        Ok(out)
    }

    /// The `metadata1` of one post of a sign-in form.
    pub async fn metadata(&self, input: MetadataInput) -> Result<MetadataResult> {
        if input.page_url.is_empty() || (input.script.is_empty() && is_blank(&input.script_hash)) {
            return Err(Error::Input(
                "amazon: metadata needs page_url and script or script_hash".into(),
            ));
        }
        let mut body = Map::new();
        put(&mut body, "session", input.session.as_deref());
        put(&mut body, "userAgent", input.user_agent.as_deref());
        put(&mut body, "timezone", input.timezone.as_deref());
        put(&mut body, "ip", input.ip.as_deref());
        put(&mut body, "pageUrl", Some(&input.page_url));
        put(&mut body, "referrer", input.referrer.as_deref());
        body.insert("scripts".into(), json(&input.scripts)?);
        body.insert("fields".into(), json(&input.fields)?);
        if let Some(at) = input
            .loaded_at
            .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
        {
            body.insert("loadedAt".into(), Value::from(at.as_millis() as u64));
        }
        let out: MetadataResult = self
            .send(
                "/metadata",
                body,
                &input.script,
                input.script_hash.as_deref(),
            )
            .await?;
        if out.metadata1.is_empty() {
            return Err(Error::Decode(
                "amazon: the API answered without metadata1".into(),
            ));
        }
        Ok(out)
    }

    /// The answer to an AWS WAF challenge.
    pub async fn waf(&self, input: WafInput) -> Result<WafResult> {
        let goku = &input.goku;
        if input.page_url.is_empty()
            || (input.script.is_empty() && is_blank(&input.script_hash))
            || goku.key.is_empty()
            || goku.iv.is_empty()
            || goku.context.is_empty()
            || input.inputs.is_empty()
        {
            return Err(Error::Input(
                "amazon: waf needs page_url, goku, inputs and script or script_hash".into(),
            ));
        }
        let inputs: Value = serde_json::from_str(&input.inputs)
            .map_err(|e| Error::Input(format!("amazon: inputs is not JSON: {e}")))?;
        let mut body = Map::new();
        put(&mut body, "session", input.session.as_deref());
        put(&mut body, "userAgent", input.user_agent.as_deref());
        put(&mut body, "timezone", input.timezone.as_deref());
        put(&mut body, "ip", input.ip.as_deref());
        put(&mut body, "pageUrl", Some(&input.page_url));
        body.insert("goku".into(), json(goku)?);
        body.insert("inputs".into(), inputs);
        put(&mut body, "existingToken", input.existing_token.as_deref());
        let out: WafResult = self
            .send("/waf", body, &input.script, input.script_hash.as_deref())
            .await?;
        if out.path.is_empty() || out.body.is_empty() {
            return Err(Error::Decode(
                "amazon: the API answered without a body".into(),
            ));
        }
        Ok(out)
    }

    fn held(&self) -> MutexGuard<'_, HashSet<String>> {
        self.held.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// Posts `body`, naming the script by the `given` hash, else by its own hash once the API has taken it, else by its text. A
    /// `422 script_required` is answered once by sending the text.
    async fn send<T: DeserializeOwned>(
        &self,
        route: &str,
        mut body: Map<String, Value>,
        script: &str,
        given: Option<&str>,
    ) -> Result<T> {
        let digest = (!script.is_empty()).then(|| script_hash(script));
        let named = match given.filter(|h| !h.is_empty()) {
            Some(hash) => Some(hash.to_string()),
            None => digest.clone().filter(|d| self.held().contains(d)),
        };
        if let Some(hash) = named {
            put(&mut body, "scriptHash", Some(&hash));
            match self.core.post(route, body.clone()).await {
                Err(err) if err.is_script_required() && !script.is_empty() => {
                    body.remove("scriptHash");
                }
                other => return other,
            }
        }
        put(&mut body, "script", Some(script));
        let out = self.core.post(route, body).await?;
        if let Some(digest) = digest {
            self.held().insert(digest);
        }
        Ok(out)
    }
}

fn is_blank(value: &Option<String>) -> bool {
    value.as_deref().unwrap_or_default().is_empty()
}

fn json(value: &impl Serialize) -> Result<Value> {
    serde_json::to_value(value).map_err(|e| Error::Input(format!("amazon: encode request: {e}")))
}
