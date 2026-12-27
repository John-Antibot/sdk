//! Akamai Bot Manager: your client fetches the page and its scripts and posts every payload itself; the API makes the payloads.
//!
//! The sensor, SBSD, telemetry and telemetry-params calls form chains. The first call of a page load sends `script` (or
//! `script_hash` once the API has seen that body); each later call sends the last result's `context`. A new page load, and every
//! SBSD block page, starts a new chain. When the API no longer holds a script it answers `422 script_required`: the client then
//! sends the same call once more with `script`, so keep it set.
//!
//! ```no_run
//! use john_antibot::akamai;
//!
//! # async fn run(script: String, abck: String, bmsz: String) -> john_antibot::Result<()> {
//! let client = akamai::Client::new(&std::env::var("JOHNANTIBOT_API_KEY").unwrap());
//! let mut input = akamai::SensorInput {
//!     script,
//!     page_url: "https://www.example.com/".into(),
//!     script_url: "https://www.example.com/<the script tag's src>".into(),
//!     ip: "203.0.113.1".into(),
//!     accept_language: "en-US,en;q=0.9".into(),
//!     abck,
//!     bmsz,
//!     ..Default::default()
//! };
//! let res = client.generate_sensor(input.clone()).await?;
//! // POST {"sensor_data": res.payload} to script_url; for the next one set the new cookies and:
//! input.context = Some(res.context);
//! input.session = Some(res.session);
//! # Ok(())
//! # }
//! ```
//!
//! The SEC-CPT (428) challenge is computed locally, with no API call: see [`parse_sec_challenge`].

mod page;
mod sec;

use std::collections::BTreeMap;
use std::sync::Arc;
use std::time::Duration;

use serde::Deserialize;
use serde_json::{Map, Value};
use sha2::{Digest, Sha256};

use crate::http::{Builder, Core, put};
use crate::{Error, Result};

pub use page::{
    PixelRefs, SbsdScript, SensorScript, parse_pixel, parse_pixel_script_var, parse_sbsd_script,
    parse_sensor_script,
};
pub use sec::{SecChallenge, SecCptStep, parse_sec_challenge};

const DEFAULT_TIMEOUT: Duration = Duration::from_secs(60);

/// Sends API calls. Cheap to clone; safe to share across tasks.
#[derive(Debug, Clone)]
pub struct Client(Arc<Core>);

impl Builder<Client> {
    /// Turns the zone lookup off: by default a call without a `timezone` asks free geolocation services, directly, which zone
    /// its `ip` is in (once per address).
    pub fn no_exit_zone(mut self) -> Self {
        self.no_exit_zone = true;
        self
    }

    /// Builds the client.
    pub fn build(self) -> Result<Client> {
        Ok(Client(Arc::new(self.core(
            "akamai",
            "/v1/akamai",
            DEFAULT_TIMEOUT,
        )?)))
    }
}

/// A script's SHA-256 as `script_hash` takes it: the digest of its bytes in lowercase hex.
pub fn script_hash(script: &str) -> String {
    Sha256::digest(script.as_bytes())
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect()
}

/// One sensor_data call.
#[derive(Debug, Clone, Default)]
pub struct SensorInput {
    /// The Akamai script body, exactly as the page served it. Needed on a chain's first call (unless `script_hash` is set); keep
    /// it set on later calls too: it is sent only when the API asks for it.
    pub script: String,
    /// Sent in place of `script` on a chain's first call (see [`script_hash`]).
    pub script_hash: Option<String>,
    /// The last result's `context`. `None` starts a chain.
    pub context: Option<String>,
    /// The URL of the page that loaded the script. The site must be approved for your key.
    pub page_url: String,
    /// That page's HTML: the script then reads the page it thinks it is on.
    pub page_html: Option<String>,
    /// The absolute `src` of the script tag, query included.
    pub script_url: String,
    /// Chrome 157 or 158 on macOS (156 is deprecated: still served). `None`: the service picks one and the result's `user_agent`
    /// says which; use it for every request of the session.
    pub user_agent: Option<String>,
    /// The address the payload will be posted from.
    pub ip: String,
    /// The IANA zone of `ip`'s place, such as `Europe/London`. `None`: the client looks it up (see
    /// [`Builder::no_exit_zone`]), and the API places `ip` when the client cannot.
    pub timezone: Option<String>,
    /// That browser's Accept-Language value.
    pub accept_language: String,
    /// The value of the `_abck` cookie, as your cookie jar holds it now.
    pub abck: String,
    /// The value of the `bm_sz` cookie.
    pub bmsz: String,
    /// `"2"`, `"3"` or `"1.75"`.
    pub version: Option<String>,
    /// Continue a browser identity from an earlier result.
    pub session: Option<String>,
}

/// One SBSD call.
#[derive(Debug, Clone, Default)]
pub struct SbsdInput {
    /// The SBSD script body. As [`SensorInput::script`].
    pub script: String,
    /// Sent in place of `script` on a chain's first call.
    pub script_hash: Option<String>,
    /// The last result's `context`. `None` starts a chain: on a new page load, and on every block page.
    pub context: Option<String>,
    /// The URL of the page that loaded the script.
    pub page_url: String,
    /// That page's HTML.
    pub page_html: Option<String>,
    /// The absolute `src` of the SBSD script tag, query included.
    pub script_url: String,
    /// As [`SensorInput::user_agent`].
    pub user_agent: Option<String>,
    /// The address the payload will be posted from.
    pub ip: String,
    /// The IANA zone of `ip`'s place, such as `Europe/London`. `None`: the client looks it up (see
    /// [`Builder::no_exit_zone`]), and the API places `ip` when the client cannot.
    pub timezone: Option<String>,
    /// That browser's Accept-Language value.
    pub accept_language: String,
    /// The `v` parameter of `script_url`.
    pub uuid: String,
    /// The value of the `sbsd_o` cookie, else of `bm_so`.
    pub o: String,
    /// Continue a browser identity from an earlier result.
    pub session: Option<String>,
}

/// One `Akamai-BM-Telemetry` call (version 3 scripts).
#[derive(Debug, Clone, Default)]
pub struct TelemetryInput {
    /// As [`SensorInput::script`].
    pub script: String,
    /// Sent in place of `script` on a chain's first call.
    pub script_hash: Option<String>,
    /// The last result's `context`, or the one of [`Client::telemetry_params`].
    pub context: Option<String>,
    /// The URL of the page that loaded the script.
    pub page_url: String,
    /// That page's HTML.
    pub page_html: Option<String>,
    /// The absolute `src` of the script tag.
    pub script_url: String,
    /// As [`SensorInput::user_agent`].
    pub user_agent: Option<String>,
    /// The address the request will be sent from.
    pub ip: String,
    /// The IANA zone of `ip`'s place, such as `Europe/London`. `None`: the client looks it up (see
    /// [`Builder::no_exit_zone`]), and the API places `ip` when the client cannot.
    pub timezone: Option<String>,
    /// That browser's Accept-Language value.
    pub accept_language: String,
    /// The value of the `_abck` cookie.
    pub abck: String,
    /// The value of the `bm_sz` cookie.
    pub bmsz: String,
    /// The `j` value of the site's `get_params` answer, exactly as received.
    pub j: Option<String>,
    /// `"3"`.
    pub version: Option<String>,
    /// Continue a browser identity from an earlier result.
    pub session: Option<String>,
}

/// Asks for the script's `get_params` path.
#[derive(Debug, Clone, Default)]
pub struct TelemetryParamsInput {
    /// As [`SensorInput::script`].
    pub script: String,
    /// Sent in place of `script`.
    pub script_hash: Option<String>,
    /// The last result's `context`.
    pub context: Option<String>,
    /// The URL of the page that loaded the script.
    pub page_url: String,
    /// That page's HTML.
    pub page_html: Option<String>,
    /// The absolute `src` of the script tag.
    pub script_url: String,
    /// As [`SensorInput::user_agent`].
    pub user_agent: Option<String>,
    /// That browser's Accept-Language value.
    pub accept_language: Option<String>,
    /// Continue a browser identity from an earlier result.
    pub session: Option<String>,
}

/// One pixel call. It stands alone: there is no chain.
#[derive(Debug, Clone, Default)]
pub struct PixelInput {
    /// The pixel script body.
    pub script: String,
    /// The value of `bazadebezolkohpepadr` on the page.
    pub html_var: String,
    /// Accepted and not needed: the script computes it itself.
    pub script_var: Option<String>,
    /// The absolute URL of the pixel script.
    pub script_url: String,
    /// The URL of the page that loaded it.
    pub page_url: String,
    /// As [`SensorInput::user_agent`].
    pub user_agent: Option<String>,
    /// The address the payload will be posted from.
    pub ip: String,
    /// The IANA zone of `ip`'s place, such as `Europe/London`. `None`: the client looks it up (see
    /// [`Builder::no_exit_zone`]), and the API places `ip` when the client cannot.
    pub timezone: Option<String>,
    /// That browser's Accept-Language value.
    pub accept_language: String,
    /// Continue a browser identity from an earlier result.
    pub session: Option<String>,
}

/// The answer of a chained call.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct PayloadResult {
    /// The sensor_data value, the SBSD body, the telemetry header value or the get_params path.
    pub payload: String,
    /// The chain's state: send it in the next call of this chain.
    pub context: String,
    /// The `sec-ch-ua` headers of the device. Send them with your requests to the site.
    pub headers: BTreeMap<String, String>,
    /// Continues this browser identity in the next call, also in another chain.
    pub session: String,
    /// The browser the payload was made as. Post with it.
    pub user_agent: String,
}

/// The pixel script's post: send `payload` to `post_url` as `application/x-www-form-urlencoded`.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct PixelResult {
    /// The url-encoded form body.
    pub payload: String,
    /// Where the pixel script posts it.
    pub post_url: String,
    /// The `sec-ch-ua` headers of the device.
    pub headers: BTreeMap<String, String>,
    /// Continues this browser identity in the next call.
    pub session: String,
    /// The browser the payload was made as.
    pub user_agent: String,
}

/// What the chained calls share.
struct Chain<'a> {
    script: &'a str,
    script_hash: Option<&'a str>,
    context: Option<&'a str>,
    page_url: &'a str,
    page_html: Option<&'a str>,
    script_url: &'a str,
    user_agent: Option<&'a str>,
    session: Option<&'a str>,
}

macro_rules! chain {
    ($input:ident) => {
        Chain {
            script: &$input.script,
            script_hash: $input.script_hash.as_deref(),
            context: $input.context.as_deref(),
            page_url: &$input.page_url,
            page_html: $input.page_html.as_deref(),
            script_url: &$input.script_url,
            user_agent: $input.user_agent.as_deref(),
            session: $input.session.as_deref(),
        }
    };
}

/// A body of the required `fields`; `refusal` when one of them is empty.
fn required(fields: &[(&str, &str)], refusal: &str) -> Result<Map<String, Value>> {
    if fields.iter().any(|(_, value)| value.is_empty()) {
        return Err(Error::Input(refusal.into()));
    }
    let mut body = Map::new();
    for (key, value) in fields {
        put(&mut body, key, Some(value));
    }
    Ok(body)
}

fn without_payload() -> Error {
    Error::Decode("akamai: the API answered without a payload".into())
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
        &self.0.endpoint
    }

    /// The next `sensor_data`. Post `{"sensor_data": payload}` to `script_url` as `text/plain;charset=UTF-8`.
    pub async fn generate_sensor(&self, input: SensorInput) -> Result<PayloadResult> {
        let mut body = required(
            &[
                ("ip", &input.ip),
                ("acceptLanguage", &input.accept_language),
                ("abck", &input.abck),
                ("bmsz", &input.bmsz),
            ],
            "akamai: a sensor needs ip, accept_language, abck and bmsz",
        )?;
        put(&mut body, "version", input.version.as_deref());
        put(&mut body, "timezone", input.timezone.as_deref());
        self.chained("/sensor", chain!(input), body).await
    }

    /// The next SBSD body. Post `{"body": payload}` as `application/json` to `script_url` without its query (keep `?t=…`).
    pub async fn generate_sbsd(&self, input: SbsdInput) -> Result<PayloadResult> {
        let mut body = required(
            &[
                ("ip", &input.ip),
                ("acceptLanguage", &input.accept_language),
                ("uuid", &input.uuid),
                ("o", &input.o),
            ],
            "akamai: sbsd needs ip, accept_language, uuid and o",
        )?;
        put(&mut body, "timezone", input.timezone.as_deref());
        self.chained("/sbsd", chain!(input), body).await
    }

    /// A whole `Akamai-BM-Telemetry` header value. Make one for every protected request.
    pub async fn generate_telemetry(&self, input: TelemetryInput) -> Result<PayloadResult> {
        let mut body = required(
            &[
                ("ip", &input.ip),
                ("acceptLanguage", &input.accept_language),
                ("abck", &input.abck),
                ("bmsz", &input.bmsz),
            ],
            "akamai: telemetry needs ip, accept_language, abck and bmsz",
        )?;
        put(&mut body, "j", input.j.as_deref());
        put(&mut body, "version", input.version.as_deref());
        put(&mut body, "timezone", input.timezone.as_deref());
        self.chained("/telemetry", chain!(input), body).await
    }

    /// The path and query of the script's `get_params` request, as `payload`. GET it on the site and pass the `j` of the answer,
    /// with this result's `context`, to [`Client::generate_telemetry`]. Free.
    pub async fn telemetry_params(&self, input: TelemetryParamsInput) -> Result<PayloadResult> {
        let mut body = Map::new();
        put(
            &mut body,
            "acceptLanguage",
            input.accept_language.as_deref(),
        );
        self.chained("/telemetry-params", chain!(input), body).await
    }

    /// The pixel script's post.
    pub async fn generate_pixel(&self, input: PixelInput) -> Result<PixelResult> {
        let mut body = required(
            &[
                ("script", &input.script),
                ("htmlVar", &input.html_var),
                ("scriptUrl", &input.script_url),
                ("pageUrl", &input.page_url),
                ("ip", &input.ip),
                ("acceptLanguage", &input.accept_language),
            ],
            "akamai: a pixel needs script, html_var, script_url, page_url, ip and accept_language",
        )?;
        put(&mut body, "scriptVar", input.script_var.as_deref());
        put(&mut body, "userAgent", input.user_agent.as_deref());
        put(&mut body, "session", input.session.as_deref());
        let zone = self.0.zone(input.timezone.as_deref(), &input.ip, &[]).await;
        put(&mut body, "timezone", zone.as_deref());
        let out: PixelResult = self.0.post("/pixel", body).await?;
        if out.payload.is_empty() || out.post_url.is_empty() {
            return Err(without_payload());
        }
        Ok(out)
    }

    /// One call of a chain, naming the script by `context` when there is one, else by `script_hash`, else by its body. A `422
    /// script_required` is answered once by sending the body: in place of the hash, or beside the context.
    async fn chained(
        &self,
        route: &str,
        chain: Chain<'_>,
        mut body: Map<String, Value>,
    ) -> Result<PayloadResult> {
        let context = chain.context.filter(|v| !v.is_empty());
        let hash = chain.script_hash.filter(|v| !v.is_empty());
        if chain.script.is_empty() && context.is_none() && hash.is_none() {
            return Err(Error::Input(
                "akamai: a call needs script, script_hash or context".into(),
            ));
        }
        if chain.page_url.is_empty() || chain.script_url.is_empty() {
            return Err(Error::Input(
                "akamai: a call needs page_url and script_url".into(),
            ));
        }
        put(&mut body, "pageUrl", Some(chain.page_url));
        put(&mut body, "pageHtml", chain.page_html);
        put(&mut body, "scriptUrl", Some(chain.script_url));
        put(&mut body, "userAgent", chain.user_agent);
        put(&mut body, "session", chain.session);
        // (telemetry-params posts nothing and names no address)
        if let Some(ip) = body.get("ip").and_then(Value::as_str).map(String::from) {
            let given = body
                .get("timezone")
                .and_then(Value::as_str)
                .map(String::from);
            let zone = self.0.zone(given.as_deref(), &ip, &[]).await;
            put(&mut body, "timezone", zone.as_deref());
        }
        match (context, hash) {
            (Some(context), _) => put(&mut body, "context", Some(context)),
            (None, Some(hash)) => put(&mut body, "scriptHash", Some(hash)),
            (None, None) => put(&mut body, "script", Some(chain.script)),
        }
        let out: PayloadResult = if body.contains_key("script") || chain.script.is_empty() {
            self.0.post(route, body).await?
        } else {
            match self.0.post(route, body.clone()).await {
                Err(err) if err.is_script_required() => {
                    body.remove("scriptHash");
                    put(&mut body, "script", Some(chain.script));
                    self.0.post(route, body).await?
                }
                other => other?,
            }
        };
        if out.payload.is_empty() {
            return Err(without_payload());
        }
        Ok(out)
    }
}
