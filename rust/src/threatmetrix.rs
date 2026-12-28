//! ThreatMetrix sessions. [`Client::solve_session`] is a job: the API profiles a session through your proxy.
//!
//! ```no_run
//! use john_antibot::threatmetrix;
//!
//! # async fn run() -> john_antibot::Result<()> {
//! let tmx = threatmetrix::Client::new(&std::env::var("JOHNANTIBOT_API_KEY").unwrap());
//! let res = tmx
//!     .solve_session(threatmetrix::SessionInput {
//!         page_url: "https://www.example.com/login".into(),
//!         proxy: "http://user:pass@host:port".into(),
//!         ..Default::default()
//!     })
//!     .await?;
//! println!("{} {}", res.session_id, res.user_agent);
//! # Ok(())
//! # }
//! ```
//!
//! [`Client::tags`] and [`Client::profile`] are for a client that sends the profiling requests itself: `tags` gives the profiler
//! script's URL, and `profile` answers, one round at a time, with the requests to send.

use std::collections::BTreeMap;
use std::sync::Arc;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};

use crate::http::{Builder, Core, put, put_millis};
use crate::{Error, Result, jobs};

const DEFAULT_TIMEOUT: Duration = Duration::from_secs(60);

/// A session job.
pub type Job = crate::Job<Session>;

/// Sends API calls. Cheap to clone; safe to share across tasks.
#[derive(Debug, Clone)]
pub struct Client(Arc<Core>);

impl Builder<Client> {
    /// Builds the client.
    pub fn build(self) -> Result<Client> {
        Ok(Client(Arc::new(self.core(
            "threatmetrix",
            "/v1/threatmetrix",
            DEFAULT_TIMEOUT,
        )?)))
    }
}

/// One held profiling session: the API loads the page through your proxy and populates the session for you.
#[derive(Debug, Clone, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SessionInput {
    /// The guarded page the session is for, for example the sign-in page. The site must be approved for your key.
    pub page_url: String,
    /// The proxy the session goes through, in any form a provider prints. It must have a public address and keep it: send your
    /// request to the site from it.
    pub proxy: String,
    /// With `org_id` and `host`, profiles a session you already hold. Leave all three out and they are read off the page.
    pub session_id: Option<String>,
    /// The 8 character organization id.
    pub org_id: Option<String>,
    /// The site's ThreatMetrix host, such as `tmx.example.com`.
    pub host: Option<String>,
    /// The site's profiler generation, 3 or 5; absent is read off the page, else 5.
    pub version: Option<u8>,
    /// The Chrome on macOS to run as; absent: the API picks one, and the result's `user_agent` says which.
    pub user_agent: Option<String>,
    /// Keeps the same collected device across jobs.
    pub session: Option<String>,
    /// How long the profiler runs on the page, 1,000 to 60,000; absent is 4,000.
    pub dwell_ms: Option<u32>,
    /// The page's cookies your client already holds, by name.
    pub cookies: BTreeMap<String, String>,
    /// The `storage` of this device's last result.
    pub local_storage: BTreeMap<String, String>,
    /// The job's wall, from 10 seconds to the most the API allows (90 on the hosted API); absent is the API's default (60).
    #[serde(skip)]
    pub timeout: Option<Duration>,
}

/// What a finished job holds: the profiled session, and the browser it was made as. Use it from the same proxy.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct Session {
    /// The session's id.
    pub session_id: String,
    /// The site's organization id.
    pub org_id: String,
    /// The site's ThreatMetrix host.
    pub host: String,
    /// The browser's user agent.
    pub user_agent: String,
    /// Where the page load landed, when the job loaded the page.
    pub final_url: Option<String>,
    /// The page's and the ThreatMetrix host's cookies, by host then name.
    pub cookies: BTreeMap<String, BTreeMap<String, String>>,
    /// Send it as `local_storage` in this device's next session.
    pub storage: BTreeMap<String, String>,
    /// What the page's own call for the session's parameters answers.
    pub session_params: Option<String>,
    /// What the job sent.
    pub stats: Stats,
}

/// What a job sent.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct Stats {
    /// Requests sent.
    pub requests: u32,
    /// Those answered with a 2xx.
    pub accepted: u32,
    /// STUN and TURN probes, which no HTTP proxy carries.
    pub webrtc_skipped: u32,
    /// The collector script was fetched and run.
    pub collector: bool,
    /// Rounds.
    pub rounds: u32,
    /// The endpoints called.
    pub families: Vec<String>,
}

/// Asks for the profiler script's URL: name it by `host`, `org_id` and `session_id`, give the page's HTML, or a `url` to read back.
#[derive(Debug, Clone, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct TagsInput {
    /// The page that profiles. The site must be approved for your key.
    pub page_url: String,
    /// The site's ThreatMetrix host.
    pub host: Option<String>,
    /// The 8 character organization id.
    pub org_id: Option<String>,
    /// The session's id.
    pub session_id: Option<String>,
    /// The third argument some sites pass to `profile()`.
    pub extra: Option<String>,
    /// 3 or 5; absent is 5.
    pub version: Option<u8>,
    /// The `.htm` document form.
    pub iframe: Option<bool>,
    /// The page's HTML, to read the values from.
    pub page_html: Option<String>,
    /// Read this profiler URL instead of building one.
    pub url: Option<String>,
    /// Continue a browser identity from an earlier result.
    pub session: Option<String>,
}

/// The profiler URL and what it carries.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct TagsResult {
    /// The profiler script's URL.
    pub url: String,
    /// The site's ThreatMetrix host.
    pub host: String,
    /// The organization id.
    pub org_id: String,
    /// The session's id.
    pub session_id: String,
    /// 3 or 5.
    pub version: u8,
    /// Continues this browser identity in the next call.
    pub session: String,
}

/// One round of a session your client walks itself. The first sends `script` (or `script_hash`); each later one the last
/// result's `context` and, in `answers`, the bodies of the requests marked `await_body`. Keep `script` set: it is sent only when
/// the API asks for it.
#[derive(Debug, Clone, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProfileInput {
    /// The profiler script, as the site served it.
    #[serde(skip)]
    pub script: String,
    /// Sent in place of `script` on the first round: its SHA-256 in lowercase hex.
    #[serde(skip)]
    pub script_hash: Option<String>,
    /// The last result's `context`. `None` starts a session.
    #[serde(skip)]
    pub context: Option<String>,
    /// The page that profiles. The site must be approved for your key.
    pub page_url: String,
    /// That page's HTML.
    pub page_html: Option<String>,
    /// The URL `script` was fetched from.
    pub script_url: String,
    /// Read from `script_url` when absent, as is `session_id`.
    pub org_id: Option<String>,
    /// The session's id.
    pub session_id: Option<String>,
    /// The Chrome on macOS to answer as; absent: the API picks one, and the result's `user_agent` says which.
    pub user_agent: Option<String>,
    /// The address your client sends the requests from.
    pub ip: String,
    /// That browser's Accept-Language value.
    pub accept_language: String,
    /// Continue a browser identity from an earlier result.
    pub session: Option<String>,
    /// How long the profiler runs on the page, 1,000 to 60,000; absent is 4,000.
    pub dwell_ms: Option<u32>,
    /// The responses to the last round's requests marked `await_body`.
    pub answers: Vec<Answer>,
    /// The cookies a script can read: not `thx_guid` or `tmx_guid`, which stay in your cookie jar.
    pub cookies: BTreeMap<String, String>,
    /// The first round only; the context carries it after.
    pub local_storage: BTreeMap<String, String>,
}

/// The response to a request marked `await_body`.
#[derive(Debug, Clone, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Answer {
    /// The request's id.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub id: Option<String>,
    /// The request's URL.
    pub url: String,
    /// The HTTP status.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub status: Option<u16>,
    /// The body. An empty one is sent too.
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
    /// When to send it, in milliseconds from the session's start.
    pub at_ms: u32,
    /// Send its response body in the next round.
    #[serde(rename = "await")]
    pub await_body: bool,
}

/// One round: send `requests` in order, then, unless `done`, call again.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ProfileResult {
    /// The requests to send, in order.
    pub requests: Vec<Request>,
    /// The session is complete once `requests` are sent.
    pub done: bool,
    /// The round stopped at a request marked `await_body`.
    pub suspended: bool,
    /// The session's state: send it in the next round.
    pub context: String,
    /// What the page's own call for the session's parameters answers.
    pub session_params: Option<String>,
    /// The client hints of the device.
    pub headers: BTreeMap<String, String>,
    /// Continues this browser identity in another session.
    pub session: String,
    /// The browser the round was made as.
    pub user_agent: String,
    /// The organization id.
    pub org_id: String,
    /// The session's id.
    pub session_id: String,
}

/// An input as a request body: what is absent or empty is left out.
fn body(input: &impl Serialize) -> Result<Map<String, Value>> {
    let Ok(Value::Object(mut body)) = serde_json::to_value(input) else {
        return Err(Error::Input("threatmetrix: encode request".into()));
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

    /// Profiles a session through your proxy and waits for it.
    pub async fn solve_session(&self, input: SessionInput) -> Result<Session> {
        let job = self.submit_session(input).await?;
        self.wait(&job).await
    }

    /// Sends a session job and returns it queued. The price is charged now and returned if the job fails.
    pub async fn submit_session(&self, input: SessionInput) -> Result<Job> {
        if input.page_url.is_empty() || input.proxy.is_empty() {
            return Err(Error::Input(
                "threatmetrix: a session needs page_url and proxy".into(),
            ));
        }
        let mut body = body(&input)?;
        put_millis(&mut body, input.timeout);
        jobs::submit(&self.0, "/session", body).await
    }

    /// Reads a job. With `wait` above zero the call returns as soon as the job has ended, or after `wait` (up to 25 seconds)
    /// with the state it has.
    pub async fn job(&self, id: &str, wait: Duration) -> Result<Job> {
        jobs::get(&self.0, id, wait).await
    }

    /// Follows a job until it ends. A job that failed or was declined is an [`Error::Job`]. Dropping the future ends the wait,
    /// not the job.
    pub async fn wait(&self, job: &Job) -> Result<Session> {
        jobs::wait(&self.0, job).await
    }

    /// The URL of the profiler script for a page. Free.
    pub async fn tags(&self, input: TagsInput) -> Result<TagsResult> {
        if input.page_url.is_empty() {
            return Err(Error::Input("threatmetrix: tags needs page_url".into()));
        }
        let out: TagsResult = self.0.post("/tags", body(&input)?).await?;
        if out.url.is_empty() {
            return Err(Error::Decode(
                "threatmetrix: the API answered without a URL".into(),
            ));
        }
        Ok(out)
    }

    /// One round: the requests to send next. A `422 script_required` is answered once by sending `script`.
    pub async fn profile(&self, input: ProfileInput) -> Result<ProfileResult> {
        let context = input.context.as_deref().filter(|v| !v.is_empty());
        let hash = input.script_hash.as_deref().filter(|v| !v.is_empty());
        if input.script.is_empty() && context.is_none() && hash.is_none() {
            return Err(Error::Input(
                "threatmetrix: a round needs script, script_hash or context".into(),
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
                "threatmetrix: a round needs page_url, script_url, ip and accept_language".into(),
            ));
        }
        let mut body = body(&input)?;
        // The script is named by the context when there is one, else by its hash, else by its body.
        match (context, hash) {
            (Some(context), _) => put(&mut body, "context", Some(context)),
            (None, Some(hash)) => put(&mut body, "scriptHash", Some(hash)),
            (None, None) => put(&mut body, "script", Some(&input.script)),
        }
        let out: ProfileResult = if body.contains_key("script") || input.script.is_empty() {
            self.0.post("/profile", body).await?
        } else {
            match self.0.post("/profile", body.clone()).await {
                Err(err) if err.is_script_required() => {
                    body.remove("scriptHash");
                    put(&mut body, "script", Some(&input.script));
                    self.0.post("/profile", body).await?
                }
                other => other?,
            }
        };
        if out.context.is_empty() {
            return Err(Error::Decode(
                "threatmetrix: the API answered without a context".into(),
            ));
        }
        Ok(out)
    }
}
