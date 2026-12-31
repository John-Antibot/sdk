//! PerimeterX (HUMAN): earn a session's cookies (`sensor`) or answer a block's press-and-hold (`captcha`), as a job through
//! your own proxy. The worker loads the page and the site's PX script through the proxy, runs the served script in a live
//! sandbox, and answers with the cookies and the user agent the solve earned.
//!
//! ```no_run
//! use john_antibot::perimeterx;
//!
//! # async fn run() -> john_antibot::Result<()> {
//! let px = perimeterx::Client::new(&std::env::var("JOHNANTIBOT_API_KEY").unwrap());
//! let res = px
//!     .solve_sensor(perimeterx::Input {
//!         page_url: "https://www.example.com/".into(),
//!         proxy: "http://user:pass@host:port".into(),
//!         ..Default::default()
//!     })
//!     .await?;
//! println!("{} {}", res.user_agent, res.px3().unwrap_or(""));
//! # Ok(())
//! # }
//! ```

use std::collections::BTreeMap;
use std::sync::Arc;
use std::time::Duration;

use serde::Deserialize;
use serde_json::{Map, Value};

use crate::http::{Builder, Core, put, put_millis};
use crate::{Error, Result, jobs};

const DEFAULT_TIMEOUT: Duration = Duration::from_secs(40);

/// A PerimeterX job.
pub type Job = crate::Job<Solution>;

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

/// A sensor or captcha job: the page and the proxy (the same fields for either task).
#[derive(Debug, Clone, Default)]
pub struct Input {
    /// The page the sensor runs on (or the blocked page for a captcha). The site must be approved for your key.
    pub page_url: String,
    /// The proxy the solve goes through (`http://user:pass@host:port`, `socks5://...`, `host:port:user:pass`, ...). It must
    /// have a public address and hold it: the cookies are for the address it exits from.
    pub proxy: String,
    /// The sensor script's URL (init.js or main.min.js), or the block's captcha script URL with its query; absent, the API
    /// reads it off the page.
    pub script_url: Option<String>,
    /// Your client's user agent (the exact one of a Chrome 156, 157 or 158 on macOS); absent: use [`Solution::user_agent`].
    pub user_agent: Option<String>,
    /// The Accept-Language the solve sends (default `en-US,en;q=0.9`).
    pub accept_language: Option<String>,
    /// Names the device: the same session is the same device.
    pub session: Option<String>,
    /// How long the script runs on the page, 1,000 to 90,000; absent is the API's choice.
    pub dwell_ms: Option<u32>,
    /// Cookies seeding the jar for the page host (bare name/value pairs).
    pub cookies: BTreeMap<String, String>,
    /// Storage seeding the page's storage (this device's last result, for example).
    pub local_storage: BTreeMap<String, String>,
    /// sessionStorage seeding the page's storage (this device's last result, for example).
    pub session_storage: BTreeMap<String, String>,
    /// The job's wall, from 10 to 300 seconds; absent is 120.
    pub timeout: Option<Duration>,
}

/// A captcha job: the same fields, with `script_url` the block's captcha script when you know it.
pub type CaptchaInput = Input;

/// What a finished PerimeterX job holds.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct Solution {
    /// The task: `sensor` or `captcha`.
    pub task: String,
    /// The cookies a browser on the page would send now, by name: `_px3`, `_pxvid`, `_pxde` and the ones the solve left.
    pub cookies: BTreeMap<String, String>,
    /// The browser the cookies are for: send it in each request to the site, from the same proxy.
    pub user_agent: String,
    /// The device the solve ran as: send it as `session` in the next job for the same site session.
    pub session: String,
    /// The browser's client hints for `user_agent`.
    pub headers: BTreeMap<String, String>,
    /// What the script wrote to localStorage: send it in this device's next job.
    pub storage: BTreeMap<String, String>,
    /// What the script wrote to sessionStorage: send it in this device's next job.
    pub session_storage: BTreeMap<String, String>,
    /// The site's PerimeterX app id.
    pub app_id: String,
    /// The address the site saw.
    pub exit_ip: String,
    /// How many requests the solve made.
    pub requests: i64,
    /// How long the solve took, in milliseconds.
    pub ms: i64,
}

impl Solution {
    /// The value of one cookie (absent when it has none).
    pub fn cookie(&self, name: &str) -> Option<&str> {
        self.cookies.get(name).map(String::as_str)
    }

    /// The `_px3` cookie of the result, when it has one.
    pub fn px3(&self) -> Option<&str> {
        self.cookie("_px3")
    }
}

fn input_body(input: &Input, what: &str) -> Result<Map<String, Value>> {
    if input.page_url.is_empty() || input.proxy.is_empty() {
        return Err(Error::Input(format!(
            "perimeterx: {what} needs page_url and a proxy"
        )));
    }
    let mut body = Map::new();
    put(&mut body, "pageUrl", Some(&input.page_url));
    put(&mut body, "proxy", Some(&input.proxy));
    put(&mut body, "scriptUrl", input.script_url.as_deref());
    put(&mut body, "userAgent", input.user_agent.as_deref());
    put(
        &mut body,
        "acceptLanguage",
        input.accept_language.as_deref(),
    );
    put(&mut body, "session", input.session.as_deref());
    if let Some(d) = input.dwell_ms.filter(|v| *v > 0) {
        body.insert("dwellMs".into(), Value::from(d));
    }
    if !input.cookies.is_empty() {
        body.insert(
            "cookies".into(),
            serde_json::to_value(&input.cookies).unwrap_or(Value::Null),
        );
    }
    if !input.local_storage.is_empty() {
        body.insert(
            "localStorage".into(),
            serde_json::to_value(&input.local_storage).unwrap_or(Value::Null),
        );
    }
    if !input.session_storage.is_empty() {
        body.insert(
            "sessionStorage".into(),
            serde_json::to_value(&input.session_storage).unwrap_or(Value::Null),
        );
    }
    put_millis(&mut body, input.timeout);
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

    /// A builder: `org_key`, `endpoint`, `timeout` (one call; default 40 s), `http_client`.
    pub fn builder(api_key: &str) -> Builder<Client> {
        Builder::new(api_key)
    }

    /// The API root this client calls.
    pub fn endpoint(&self) -> &str {
        &self.0.endpoint
    }

    /// Earns a session's PerimeterX cookies at `page_url` and waits for them.
    pub async fn solve_sensor(&self, input: Input) -> Result<Solution> {
        let job = self.submit_sensor(input).await?;
        self.wait(&job).await
    }

    /// Answers a block's captcha at `page_url` and waits for the result.
    pub async fn solve_captcha(&self, input: CaptchaInput) -> Result<Solution> {
        let job = self.submit_captcha(input).await?;
        self.wait(&job).await
    }

    /// Sends a sensor job and returns it queued. The price is charged now and returned if the job fails or is declined.
    pub async fn submit_sensor(&self, input: Input) -> Result<Job> {
        jobs::submit(&self.0, "/sensor", input_body(&input, "a sensor solve")?).await
    }

    /// Sends a captcha job and returns it queued.
    pub async fn submit_captcha(&self, input: CaptchaInput) -> Result<Job> {
        jobs::submit(&self.0, "/captcha", input_body(&input, "a captcha solve")?).await
    }

    /// Reads a job. With `wait` above zero the call returns as soon as the job has ended, or after `wait` (up to 25 seconds)
    /// with the state it has.
    pub async fn job(&self, id: &str, wait: Duration) -> Result<Job> {
        jobs::get(&self.0, id, wait).await
    }

    /// Follows a job until it ends. A job that failed or was declined is an [`Error::Job`]. Dropping the future ends the wait,
    /// not the job.
    pub async fn wait(&self, job: &Job) -> Result<Solution> {
        jobs::wait(&self.0, job).await
    }
}
