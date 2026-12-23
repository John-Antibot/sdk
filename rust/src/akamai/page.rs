//! Page parsing. Pure string work: no script runs here.
//!
//! - sensor: `<script src="/<seg>/…/<seg>">` (no `v=<uuid>`, no `.js`), the script whose posts carry `{"sensor_data":…}`.
//! - sbsd: `<script src="/<seg>/…?v=<uuid>[&t=<token>]">`; a `t` parameter is a hard challenge (block page or a 429).
//! - pixel: `bazadebezolkohpepadr="<n>"` plus `<script src="…/akam/<n>/<id>">`; the payload posts to `…/akam/<n>/pixel_<id>`.

use reqwest::Url;

/// A page's sensor script reference.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct SensorScript {
    /// Path (and query, normally none).
    pub path: String,
    /// Absolute.
    pub url: String,
}

/// A page's SBSD script reference.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct SbsdScript {
    /// Path without query: payloads post here (plus `?t=` on a hard block).
    pub path: String,
    /// The absolute `src`, query included.
    pub url: String,
    /// The `v` parameter.
    pub uuid: String,
    /// The `t` parameter: non-empty on a hard challenge.
    pub t: String,
}

/// A page's pixel check references.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct PixelRefs {
    /// The `bazadebezolkohpepadr` value.
    pub html_var: String,
    /// Absolute `…/akam/<n>/<id>`.
    pub script_url: String,
    /// Absolute `…/akam/<n>/pixel_<id>`.
    pub post_url: String,
}

fn is_word(b: u8) -> bool {
    b.is_ascii_alphanumeric() || b == b'_'
}

fn is_space(c: char) -> bool {
    c.is_ascii_whitespace()
}

fn is_quote(c: char) -> bool {
    c == '\'' || c == '"'
}

fn skip_space(s: &str) -> &str {
    s.trim_start_matches(is_space)
}

fn digits(s: &str) -> &str {
    &s[..s.bytes().take_while(u8::is_ascii_digit).count()]
}

/// Each `<name …>` tag of `html` (`open` is `<name` in lowercase, matched whatever its case), up to its `>`.
pub(super) fn tags<'a>(html: &'a str, open: &str) -> Vec<&'a str> {
    // (lowercasing ASCII keeps every byte where it was)
    let lower = html.to_ascii_lowercase();
    let mut out = Vec::new();
    let mut after = 0;
    for (start, _) in lower.match_indices(open) {
        let name_end = start + open.len();
        if start < after || lower.as_bytes().get(name_end).is_some_and(|&b| is_word(b)) {
            continue;
        }
        let Some(length) = lower[name_end..].find('>') else {
            break;
        };
        after = name_end + length + 1;
        out.push(&html[start..after - 1]);
    }
    out
}

/// A tag's attributes that have a value, quoted or not: the name in lowercase, and the value.
pub(super) fn attributes(tag: &str) -> impl Iterator<Item = (String, &str)> {
    let in_name = |c: char| !is_space(c) && !matches!(c, '"' | '\'' | '<' | '>' | '/' | '=');
    let mut rest = tag;
    std::iter::from_fn(move || {
        loop {
            rest = &rest[rest.find(in_name)?..];
            let (name, after) = rest.split_at(rest.find(|c| !in_name(c)).unwrap_or(rest.len()));
            rest = after;
            let Some(value) = skip_space(after).strip_prefix('=').map(skip_space) else {
                continue;
            };
            let quoted = value.chars().next().filter(|&c| is_quote(c)).and_then(|q| {
                let inner = &value[1..];
                inner.find(q).map(|end| (&inner[..end], &inner[end + 1..]))
            });
            let found = quoted.or_else(|| {
                let end = value
                    .find(|c: char| is_space(c) || matches!(c, '"' | '\'' | '<' | '>'))
                    .unwrap_or(value.len());
                (end > 0).then(|| value.split_at(end))
            });
            if let Some((value, after)) = found {
                rest = after;
                return Some((name.to_ascii_lowercase(), value));
            }
        }
    })
}

/// The quoted `src` of a script tag.
fn src(tag: &str) -> Option<&str> {
    let lower = tag.to_ascii_lowercase();
    lower.match_indices("src").find_map(|(i, name)| {
        if i > 0 && is_word(lower.as_bytes()[i - 1]) {
            return None;
        }
        let value = skip_space(skip_space(&tag[i + name.len()..]).strip_prefix('=')?)
            .strip_prefix(is_quote)?;
        let end = value.find(is_quote)?;
        (end > 0).then(|| &value[..end])
    })
}

/// Each script `src` of the page, resolved against it, with whether its tag defers.
fn script_tags(html: &str, page_url: &str) -> Vec<(Url, bool)> {
    let Ok(page) = Url::parse(page_url) else {
        return Vec::new();
    };
    tags(html, "<script")
        .into_iter()
        .filter_map(|tag| {
            let url = page.join(&src(tag)?.replace("&amp;", "&")).ok()?;
            Some((url, tag.to_ascii_lowercase().contains("defer")))
        })
        .collect()
}

fn query(url: &Url, name: &str) -> String {
    url.query_pairs()
        .find(|(k, _)| k == name)
        .map_or_else(String::new, |(_, v)| v.into_owned())
}

fn is_uuid(s: &str) -> bool {
    s.len() == 36
        && s.bytes().enumerate().all(|(i, b)| match i {
            8 | 13 | 18 | 23 => b == b'-',
            _ => matches!(b, b'0'..=b'9' | b'a'..=b'f'),
        })
}

/// The `<id>` of a path that ends in `/akam/<n>/<id>`.
fn pixel_id(path: &str) -> Option<&str> {
    let (head, id) = path.rsplit_once('/')?;
    let (head, number) = head.rsplit_once('/')?;
    let is_id = !id.is_empty() && id.bytes().all(|b| is_word(b) || b == b'-');
    let is_number = !number.is_empty() && digits(number) == number;
    (is_id && is_number && head.ends_with("/akam")).then_some(id)
}

/// The sensor script: a script `src` with no uuid query, no `.js` suffix and at least four path segments, pixel excluded. Tags
/// without `defer` win, and among equals the last. A page can carry a second look-alike script: when the body you fetch is not
/// Akamai's, try the other.
pub fn parse_sensor_script(html: &str, page_url: &str) -> Option<SensorScript> {
    let found: Vec<_> = script_tags(html, page_url)
        .into_iter()
        .filter(|(url, _)| {
            pixel_id(url.path()).is_none()
                && !is_uuid(&query(url, "v"))
                && !url.path().to_ascii_lowercase().ends_with(".js")
                && url.path().split('/').filter(|s| !s.is_empty()).count() >= 4
        })
        .collect();
    let (url, _) = found
        .iter()
        .rfind(|(_, deferred)| !deferred)
        .or_else(|| found.last())?;
    let path = match url.query().filter(|q| !q.is_empty()) {
        Some(query) => format!("{}?{query}", url.path()),
        None => url.path().to_string(),
    };
    Some(SensorScript {
        path,
        url: url.to_string(),
    })
}

/// The SBSD script: its `src` carries `?v=<uuid>`.
pub fn parse_sbsd_script(html: &str, page_url: &str) -> Option<SbsdScript> {
    script_tags(html, page_url)
        .into_iter()
        .find_map(|(url, _)| {
            let uuid = query(&url, "v");
            is_uuid(&uuid).then(|| SbsdScript {
                path: url.path().to_string(),
                url: url.to_string(),
                t: query(&url, "t"),
                uuid,
            })
        })
}

/// The pixel's HTML var and its script and post URLs.
pub fn parse_pixel(html: &str, page_url: &str) -> Option<PixelRefs> {
    const VAR: &str = "bazadebezolkohpepadr";
    let html_var = html.match_indices(VAR).find_map(|(i, name)| {
        let value = skip_space(skip_space(&html[i + name.len()..]).strip_prefix('=')?);
        Some(digits(value.strip_prefix('"').unwrap_or(value))).filter(|d| !d.is_empty())
    })?;
    script_tags(html, page_url)
        .into_iter()
        .find_map(|(url, _)| {
            let id = pixel_id(url.path())?;
            let mut post = url.clone();
            post.set_path(&format!(
                "{}pixel_{id}",
                &url.path()[..url.path().len() - id.len()]
            ));
            Some(PixelRefs {
                html_var: html_var.to_string(),
                script_url: url.to_string(),
                post_url: post.to_string(),
            })
        })
}

/// The `"…"` literal at the start of `s` (still escaped), and what follows it and its comma.
fn string_literal(s: &str) -> Option<(&str, &str)> {
    let body = skip_space(s).strip_prefix('"')?;
    let mut escaped = false;
    let end = body.char_indices().find_map(|(i, c)| {
        if escaped {
            escaped = false;
        } else if c == '\\' {
            escaped = true;
        } else if c == '"' {
            return Some(i);
        }
        None
    })?;
    let after = skip_space(&body[end + 1..]);
    Some((&body[..end], after.strip_prefix(',').unwrap_or(after)))
}

/// Undoes a JavaScript string literal's escapes.
fn unescape(literal: &str) -> String {
    let mut out = String::with_capacity(literal.len());
    let mut chars = literal.chars();
    while let Some(c) = chars.next() {
        if c != '\\' {
            out.push(c);
            continue;
        }
        let Some(escape) = chars.next() else { break };
        let length = match escape {
            'x' => 2,
            'u' => 4,
            _ => 0,
        };
        let code = chars
            .as_str()
            .get(..length)
            .filter(|h| length > 0 && h.bytes().all(|b| b.is_ascii_hexdigit()))
            .and_then(|h| u32::from_str_radix(h, 16).ok())
            .and_then(char::from_u32);
        if let Some(code) = code {
            out.push(code);
            chars = chars.as_str()[length..].chars();
            continue;
        }
        out.push(match escape {
            'n' => '\n',
            'r' => '\r',
            't' => '\t',
            other => other,
        });
    }
    out
}

/// The pixel payload's `u` value, from the pixel script: the string `g=_[N]` takes from `var _=["…",…]`.
pub fn parse_pixel_script_var(script: &str) -> Option<String> {
    let index: usize = script.match_indices("g=_[").find_map(|(i, open)| {
        if i > 0 && is_word(script.as_bytes()[i - 1]) {
            return None;
        }
        let rest = &script[i + open.len()..];
        let number = digits(rest);
        (rest[number.len()..].starts_with(']'))
            .then(|| number.parse().ok())
            .flatten()
    })?;
    const ARRAY: &str = "var _=[";
    let mut rest = &script[script.find(ARRAY)? + ARRAY.len()..];
    for left in (0..=index).rev() {
        let (literal, after) = string_literal(rest)?;
        if left == 0 {
            return Some(unescape(literal)).filter(|v| !v.is_empty());
        }
        rest = after;
    }
    None
}
