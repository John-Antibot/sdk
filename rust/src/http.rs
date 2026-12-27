use std::io::Write;
use std::marker::PhantomData;
use std::time::Duration;

use flate2::Compression;
use flate2::write::GzEncoder;
use reqwest::Method;
use serde::de::DeserializeOwned;
use serde_json::{Map, Value};

use crate::{Error, Result};

/// The hosted API, used when no endpoint is set.
pub const DEFAULT_ENDPOINT: &str = "https://antibot.johnavenue.com";

/// Request bodies from this size up are gzipped.
const COMPRESS_ABOVE: usize = 32 << 10;

/// Builds a client: `datadome::Client::builder(&key).org_key(..).endpoint(..).timeout(..).build()?`.
#[must_use]
pub struct Builder<C> {
    api_key: String,
    org_key: Option<String>,
    endpoint: Option<String>,
    timeout: Option<Duration>,
    http: Option<reqwest::Client>,
    pub(crate) no_exit_zone: bool,
    _client: PhantomData<fn() -> C>,
}

impl<C> Builder<C> {
    pub(crate) fn new(api_key: &str) -> Self {
        Builder {
            api_key: api_key.to_string(),
            org_key: None,
            endpoint: None,
            timeout: None,
            http: None,
            no_exit_zone: false,
            _client: PhantomData,
        }
    }

    /// Sent as `x-org-key`: software distributed under an organization sends its key next to each user's own API key.
    pub fn org_key(mut self, key: impl Into<String>) -> Self {
        self.org_key = Some(key.into()).filter(|k| !k.is_empty());
        self
    }

    /// The API root, for example `https://antibot.johnavenue.com` (the default).
    pub fn endpoint(mut self, url: impl Into<String>) -> Self {
        self.endpoint = Some(url.into());
        self
    }

    /// The deadline of one HTTP call (not of a solve: wrap the call in `tokio::time::timeout` for that).
    pub fn timeout(mut self, timeout: Duration) -> Self {
        self.timeout = Some(timeout).filter(|t| !t.is_zero());
        self
    }

    /// The HTTP client for calls to the API (its proxy, TLS settings). It carries your calls to the API, not the solve.
    pub fn http_client(mut self, client: reqwest::Client) -> Self {
        self.http = Some(client);
        self
    }

    pub(crate) fn core(
        self,
        service: &'static str,
        prefix: &'static str,
        default_timeout: Duration,
    ) -> Result<Core> {
        let endpoint = self.endpoint.unwrap_or_default();
        let endpoint = match endpoint.trim_end_matches('/') {
            "" => DEFAULT_ENDPOINT.to_string(),
            e => e.to_string(),
        };
        match reqwest::Url::parse(&endpoint) {
            Ok(u) if u.scheme() == "http" || u.scheme() == "https" => {}
            _ => {
                return Err(Error::Input(format!(
                    "{service}: endpoint {endpoint:?} is not an http(s) URL"
                )));
            }
        }
        let http = match self.http {
            Some(c) => c,
            None => reqwest::Client::builder()
                .build()
                .map_err(Error::Transport)?,
        };
        Ok(Core {
            http,
            endpoint,
            prefix,
            service,
            api_key: self.api_key,
            org_key: self.org_key,
            timeout: self.timeout.unwrap_or(default_timeout),
            place_ips: !self.no_exit_zone,
        })
    }
}

/// What every client shares: the connection to the API.
#[derive(Debug)]
pub(crate) struct Core {
    http: reqwest::Client,
    pub(crate) endpoint: String,
    prefix: &'static str,
    pub(crate) service: &'static str,
    api_key: String,
    org_key: Option<String>,
    timeout: Duration,
    place_ips: bool,
}

impl Core {
    /// The zone a call reports: the caller's, else that of the address the payload is posted from. A looked-up zone outside
    /// `only` (when it names any) is not reported. `None` leaves the API to place the address.
    pub(crate) async fn zone(
        &self,
        timezone: Option<&str>,
        ip: &str,
        only: &[&str],
    ) -> Option<String> {
        match timezone.filter(|t| !t.is_empty()) {
            Some(t) => Some(t.to_string()),
            None if self.place_ips => crate::datadome::exit_zone(ip)
                .await
                .filter(|z| only.is_empty() || only.contains(&z.as_str())),
            None => None,
        }
    }

    pub(crate) async fn get<T: DeserializeOwned>(&self, path: &str) -> Result<T> {
        self.call(Method::GET, path, None).await
    }

    pub(crate) async fn post<T: DeserializeOwned>(
        &self,
        path: &str,
        body: Map<String, Value>,
    ) -> Result<T> {
        self.call(Method::POST, path, Some(body)).await
    }

    async fn call<T: DeserializeOwned>(
        &self,
        method: Method,
        path: &str,
        body: Option<Map<String, Value>>,
    ) -> Result<T> {
        let url = format!("{}{}{}", self.endpoint, self.prefix, path);
        let mut req = self.http.request(method, url).timeout(self.timeout);
        if !self.api_key.is_empty() {
            req = req.header("x-api-key", &self.api_key);
        }
        if let Some(org) = &self.org_key {
            req = req.header("x-org-key", org);
        }
        if let Some(body) = body {
            let mut bytes = serde_json::to_vec(&body)
                .map_err(|e| Error::Input(format!("{}: encode request: {e}", self.service)))?;
            req = req.header("content-type", "application/json");
            if bytes.len() >= COMPRESS_ABOVE {
                bytes = gzip(&bytes);
                req = req.header("content-encoding", "gzip");
            }
            req = req.body(bytes);
        }
        let res = req.send().await.map_err(Error::Transport)?;
        let status = res.status();
        let data = res.bytes().await.map_err(Error::Transport)?;
        if !status.is_success() {
            let failure: Value = serde_json::from_slice(&data).unwrap_or(Value::Null);
            let mut message = failure
                .get("error")
                .and_then(Value::as_str)
                .unwrap_or_default()
                .to_string();
            if message.is_empty() {
                message = String::from_utf8_lossy(&data).trim().to_string();
            }
            if message.is_empty() {
                message = status.to_string();
            }
            let hardblock = failure
                .get("hardblock")
                .and_then(Value::as_bool)
                .unwrap_or(false);
            return Err(Error::Api {
                status: status.as_u16(),
                message,
                hardblock,
            });
        }
        serde_json::from_slice(&data)
            .map_err(|e| Error::Decode(format!("{}: decode response: {e}", self.service)))
    }
}

fn gzip(data: &[u8]) -> Vec<u8> {
    let mut enc = GzEncoder::new(Vec::with_capacity(data.len() / 2), Compression::fast());
    // (writing to a Vec cannot fail)
    enc.write_all(data).expect("gzip to memory");
    enc.finish().expect("gzip to memory")
}

/// Puts `value` under `key` unless it is absent or empty: an empty optional is left out.
pub(crate) fn put(body: &mut Map<String, Value>, key: &str, value: Option<&str>) {
    if let Some(v) = value.filter(|v| !v.is_empty()) {
        body.insert(key.to_string(), Value::from(v));
    }
}

/// A job's wall in the API's unit; zero is left out (the API's default).
pub(crate) fn put_millis(body: &mut Map<String, Value>, timeout: Option<Duration>) {
    if let Some(t) = timeout.filter(|t| !t.is_zero()) {
        body.insert("timeoutMs".into(), Value::from(t.as_millis() as u64));
    }
}

/// `s` with every byte but `A-Z a-z 0-9 - _ . ~` percent-encoded; a space is `+` when `plus` (a query) and `%20` otherwise (a path).
pub(crate) fn escape(s: &str, plus: bool) -> String {
    let mut out = String::with_capacity(s.len());
    for b in s.bytes() {
        match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(b as char)
            }
            b' ' if plus => out.push('+'),
            _ => out.push_str(&format!("%{b:02X}")),
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    fn core(no_exit_zone: bool) -> Core {
        let mut builder = Builder::<()>::new("key");
        builder.no_exit_zone = no_exit_zone;
        builder
            .core("akamai", "/v1/akamai", Duration::from_secs(1))
            .unwrap()
    }

    // The process's memory answers, so nothing leaves it.
    #[tokio::test]
    async fn a_call_reports_the_given_zone_else_that_of_its_ip() {
        let addr = "93.0.0.77".parse().unwrap();
        crate::datadome::exit_memory().learn(addr, Some("Europe/London".into()));
        let on = core(false);
        let zone = on.zone(None, "93.0.0.77", &[]).await;
        assert_eq!(zone.as_deref(), Some("Europe/London"));
        let given = on.zone(Some("Asia/Tokyo"), "93.0.0.77", &[]).await;
        assert_eq!(given.as_deref(), Some("Asia/Tokyo"));
        assert_eq!(on.zone(None, "10.0.0.1", &[]).await, None);
        assert_eq!(core(true).zone(None, "93.0.0.77", &[]).await, None);
        // A service that runs some zones only is not sent another one it did not ask for.
        let only = ["America/Chicago"];
        assert_eq!(on.zone(None, "93.0.0.77", &only).await, None);
        let given = on.zone(Some("Asia/Tokyo"), "93.0.0.77", &only).await;
        assert_eq!(given.as_deref(), Some("Asia/Tokyo"));
    }
}
