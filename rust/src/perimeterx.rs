//! PerimeterX (HUMAN). [`Client::sensor`] and [`Client::captcha`] are for a client that sends the requests itself: each call is
//! one round and answers with the requests to send next.
//!
//! ```no_run
//! use john_antibot::perimeterx;
//!
//! # async fn run(script: String) -> john_antibot::Result<()> {
//! let px = perimeterx::Client::new(&std::env::var("JOHNANTIBOT_API_KEY").unwrap());
//! let mut input = perimeterx::RoundInput {
//!     script,
//!     page_url: "https://www.example.com/".into(),
//!     script_url: "https://www.example.com/px/APPID/init.js".into(), // where the script was fetched from
//!     ip: "203.0.113.9".into(),                                      // the address your client sends from
//!     accept_language: "en-US,en;q=0.9".into(),
//!     ..Default::default()
//! };
//! loop {
//!     let round = px.sensor(input.clone()).await?;
//!     // send round.requests in order (your proxy, your cookie jar), keeping the bodies of those with `await_body`
//!     if round.done {
//!         break;
//!     }
//!     input.context = Some(round.context);
//!     input.answers = vec![/* perimeterx::Answer { n: Some(request.n), body, ..Default::default() } */];
//! }
//! # Ok(())
//! # }
//! ```

use std::collections::BTreeMap;
use std::sync::Arc;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};

use crate::http::{Builder, Core, put};
use crate::{Error, Result};

const DEFAULT_TIMEOUT: Duration = Duration::from_secs(60);

/// Sends API calls. Cheap to clone; safe to share across tasks.
#[derive(Debug, Clone)]
pub struct Client(Arc<Core>);

impl Builder<Client> {
    /// Builds the client.
    pub fn build(self) -> Result<Client> {
        Ok(Client(Arc::new(self.core(
            "perimeterx",
            "/v1/perimeterx",
            DEFAULT_TIMEOUT,
        )?)))
    }
}

/// One round, whichever the task. The first sends `script` (or `script_hash`); each later one the last result's `context` and,
/// in `answers`, the bodies of the requests marked `await_body`. Keep `script` set: it is sent only when the API asks for it.
#[derive(Debug, Clone, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RoundInput {
    /// The PerimeterX script, as the site served it: for [`Client::sensor`] the sensor script (`init.js`, or `main.min.js` from
    /// the PerimeterX cloud), for [`Client::captcha`] the block's captcha script.
    #[serde(skip)]
    pub script: String,
    /// Sent in place of `script` on the first round: its SHA-256 in lowercase hex.
    #[serde(skip)]
    pub script_hash: Option<String>,
    /// The last result's `context`. `None` starts a chain.
    #[serde(skip)]
    pub context: Option<String>,
    /// The page the script runs on; for a captcha, the blocked page. The site must be approved for your key.
    pub page_url: String,
    /// That page's HTML.
    pub page_html: Option<String>,
    /// The URL `script` was fetched from. For a captcha, the block's own script URL, with its query.
    pub script_url: String,
    /// Read from `script_url` when absent: the app id from its path.
    pub app_id: Option<String>,
    /// The block's uuid; read from `script_url`'s query when absent. A captcha needs it.
    pub uuid: Option<String>,
    /// The block's vid; read from `script_url`'s query when absent.
    pub vid: Option<String>,
    /// Chrome 156 to 158 on macOS; absent: the API picks one, and the result's `user_agent` says which. Send every request with it.
    pub user_agent: Option<String>,
    /// The address your client sends the requests from.
    pub ip: String,
    /// That browser's Accept-Language value.
    pub accept_language: String,
    /// Keeps the same device across rounds and calls.
    pub session: Option<String>,
    /// How long the script runs on the page, 1,000 to 90,000; absent is the API's choice.
    pub dwell_ms: Option<u32>,
    /// The responses to the last round's requests marked `await_body`.
    pub answers: Vec<Answer>,
    /// The cookies a script can read, by name: the first round only, the context carries them after.
    pub cookies: BTreeMap<String, String>,
    /// The `storage` of this device's last result: the first round only, the context carries it after.
    pub local_storage: BTreeMap<String, String>,
}

/// The response to a request marked `await_body`, or the body of a script the page loads.
#[derive(Debug, Clone, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Answer {
    /// The request's `n`. `None` for the body of a script, which `url` names.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub n: Option<u32>,
    /// The script's URL, when it is not a request of a round.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub url: Option<String>,
    /// The HTTP status.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub status: Option<u16>,
    /// The body. An empty one with no `status` says the fetch failed: the round asks for the request again.
    pub body: String,
    /// Its Content-Type.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub content_type: Option<String>,
}

/// One request for your client to send.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct Request {
    /// The request's id.
    pub id: String,
    /// The request's number: `n` of its answer.
    pub n: u32,
    /// What it is for.
    pub role: String,
    /// `script`, `iframe`, `img`, `xhr`, `fetch`, `beacon` or `webrtc`.
    pub kind: String,
    /// The HTTP method.
    pub method: String,
    /// The URL.
    pub url: String,
    /// The body.
    pub body: Option<String>,
    /// The body's Content-Type.
    pub content_type: Option<String>,
    /// Headers of this request.
    pub headers: BTreeMap<String, String>,
    /// When to send it, in milliseconds from the round's start.
    pub at_ms: u32,
    /// Send its response body in the next round.
    #[serde(rename = "await")]
    pub await_body: bool,
}

/// One round: send `requests` in order, then, unless `done`, call again.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct RoundResult {
    /// The requests to send, in order.
    pub requests: Vec<Request>,
    /// The chain is complete once `requests` are sent.
    pub done: bool,
    /// The round stopped at a request marked `await_body`.
    pub suspended: bool,
    /// The chain's state: send it in the next round.
    pub context: String,
    /// What the page's script set that it can read, such as `_px3`, by name: put them in your jar.
    pub cookies: BTreeMap<String, String>,
    /// What the script wrote to localStorage: send it as `local_storage` in this device's next chain.
    pub storage: BTreeMap<String, String>,
    /// The client hints of the device.
    pub headers: BTreeMap<String, String>,
    /// Continues this browser identity in another round or chain.
    pub session: String,
    /// The browser the round was made as.
    pub user_agent: String,
    /// The site's PerimeterX app id.
    pub app_id: String,
}

/// An input as a request body: what is absent or empty is left out.
fn body(input: &impl Serialize) -> Result<Map<String, Value>> {
    let Ok(Value::Object(mut body)) = serde_json::to_value(input) else {
        return Err(Error::Input("perimeterx: encode request".into()));
    };
    body.retain(|_, v| match v {
        Value::Null => false,
        Value::String(s) => !s.is_empty(),
        Value::Array(a) => !a.is_empty(),
        Value::Object(o) => !o.is_empty(),
        _ => true,
    });
    Ok(body)
}

impl Client {
    /// A client for the hosted API with your API key.
    ///
    /// # Panics
    ///
    /// When the TLS backend cannot be initialized (as `reqwest::Client::new`). Use [`Client::builder`] to handle it.
    pub fn new(api_key: &str) -> Self {
        Self::builder(api_key)
            .build()
            .expect("john_antibot: build HTTP client")
    }

    /// A builder: `org_key`, `endpoint`, `timeout` (one call; default 60 s), `http_client`.
    pub fn builder(api_key: &str) -> Builder<Client> {
        Builder::new(api_key)
    }

    /// The API root this client calls.
    pub fn endpoint(&self) -> &str {
        &self.0.endpoint
    }

    /// One round of the regular session: the requests to send next. A `422 script_required` is answered once by sending
    /// `script`.
    pub async fn sensor(&self, input: RoundInput) -> Result<RoundResult> {
        self.round("/sensor", input).await
    }

    /// One round of a block's captcha: the requests to send next. A `422 script_required` is answered once by sending `script`.
    pub async fn captcha(&self, input: RoundInput) -> Result<RoundResult> {
        self.round("/captcha", input).await
    }

    async fn round(&self, path: &str, input: RoundInput) -> Result<RoundResult> {
        let context = input.context.as_deref().filter(|v| !v.is_empty());
        let hash = input.script_hash.as_deref().filter(|v| !v.is_empty());
        if input.script.is_empty() && context.is_none() && hash.is_none() {
            return Err(Error::Input(
                "perimeterx: a round needs script, script_hash or context".into(),
            ));
        }
        if [
            &input.page_url,
            &input.script_url,
            &input.ip,
            &input.accept_language,
        ]
        .iter()
        .any(|v| v.is_empty())
        {
            return Err(Error::Input(
                "perimeterx: a round needs page_url, script_url, ip and accept_language".into(),
            ));
        }
        let mut body = body(&input)?;
        // The script is named by the context when there is one, else by its hash, else by its body.
        match (context, hash) {
            (Some(context), _) => put(&mut body, "context", Some(context)),
            (None, Some(hash)) => put(&mut body, "scriptHash", Some(hash)),
            (None, None) => put(&mut body, "script", Some(&input.script)),
        }
        let out: RoundResult = if body.contains_key("script") || input.script.is_empty() {
            self.0.post(path, body).await?
        } else {
            match self.0.post(path, body.clone()).await {
                Err(err) if err.is_script_required() => {
                    body.remove("scriptHash");
                    put(&mut body, "script", Some(&input.script));
                    self.0.post(path, body).await?
                }
                other => other?,
            }
        };
        if out.context.is_empty() {
            return Err(Error::Decode(
                "perimeterx: the API answered without a context".into(),
            ));
        }
        Ok(out)
    }
}
