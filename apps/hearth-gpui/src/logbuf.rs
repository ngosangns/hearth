//! Paged reads of a service log.
//!
//! `hearth logs --tail` only keeps the last lines of one 16 KiB snapshot, and
//! the daemon caps `GET /v1/logs/:id` at that same tail. Older bytes live in
//! `<runtime>/logs/<service>.log`, the file the daemon appends. This module
//! reads that file from the end, one page at a time.

use std::fs::File;
use std::io::{Read, Seek, SeekFrom};
use std::path::{Path, PathBuf};

use ns_ui::{Machine, RemoteFile};

use crate::LogKind;

pub const LOG_PAGE: u64 = 16 * 1024;
const MAX_WINDOW: u64 = 1024 * 1024;
const BACKSCAN: u64 = 4096;

/// A colour an escape sequence asked for: one of the eight named ones, which
/// the theme draws, or an exact `0xRRGGBB` from the 256 and 24-bit forms.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum AnsiColor {
    Named(u8),
    Rgb(u32),
}

/// One colored span on a plain log line. Offsets are bytes into that line.
/// Unset colors use the pane's own text color.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct LogPaint {
    pub start: usize,
    pub end: usize,
    pub fg: Option<AnsiColor>,
    pub bg: Option<AnsiColor>,
    pub bold: bool,
    pub dim: bool,
    pub italic: bool,
    pub underline: bool,
    pub reverse: bool,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct LogPage {
    pub lines: Vec<String>,
    /// Parallel to `lines`. Empty when that line has no SGR color.
    pub paints: Vec<Vec<LogPaint>>,
    pub origin: u64,
    pub end: u64,
    pub has_more: bool,
    /// Lines inserted in front of the previous window. Zero for a fresh tail.
    pub inserted: usize,
    /// Lines removed from the front because the window passed its cap.
    pub dropped: usize,
    /// The file shrank or was replaced. The page is a new tail.
    pub reset: bool,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum LogFetch {
    Page(LogPage),
    Same,
    Exhausted,
    Failed(String),
}

/// The log file for one service inside a runtime directory.
pub fn service_log_path(runtime: &Path, service: &str) -> Option<PathBuf> {
    if !service_id_ok(service) {
        return None;
    }
    Some(runtime.join("logs").join(format!("{service}.log")))
}

/// The same three reads of a log on another machine.
pub fn fetch_remote(machine: &Machine, path: &str, kind: &LogKind) -> LogFetch {
    if matches!(kind, LogKind::Earlier { origin: 0, .. }) {
        return LogFetch::Exhausted;
    }
    let mut file = match RemoteFile::open(machine, path) {
        Ok(file) => file,
        Err(error) if error.contains("is not on") => {
            return LogFetch::Failed("No log yet.".into());
        }
        Err(error) => return LogFetch::Failed(error),
    };
    let len = file.size();
    match *kind {
        LogKind::Tail => tail_of(&mut file, len, LOG_PAGE),
        LogKind::Earlier { origin, end } => earlier_of(&mut file, len, LOG_PAGE, origin, end),
        LogKind::Refresh { origin, end } => refresh_of(&mut file, len, LOG_PAGE, origin, end),
    }
}

pub fn fetch_tail(path: &Path, page: u64) -> LogFetch {
    let Ok((mut file, len)) = open_len(path) else {
        return LogFetch::Failed("No log yet.".into());
    };
    tail_of(&mut file, len, page)
}

fn tail_of(file: &mut (impl Read + Seek), len: u64, page: u64) -> LogFetch {
    page_from(file, len, 0, len, page, true).unwrap_or_else(LogFetch::Failed)
}

pub fn fetch_earlier(path: &Path, page: u64, origin: u64, end: u64) -> LogFetch {
    if origin == 0 {
        return LogFetch::Exhausted;
    }
    let Ok((mut file, len)) = open_len(path) else {
        return LogFetch::Failed("No log yet.".into());
    };
    earlier_of(&mut file, len, page, origin, end)
}

fn earlier_of(
    file: &mut (impl Read + Seek),
    len: u64,
    page: u64,
    origin: u64,
    end: u64,
) -> LogFetch {
    if len < end || origin > len {
        return tail_of(file, len, page);
    }
    let rough = origin.saturating_sub(page.max(1));
    let new_origin = match line_start_at_or_before(file, rough) {
        Ok(origin) => origin,
        Err(error) => return LogFetch::Failed(error),
    };
    // Nothing older, or the loaded window is as large as it may grow.
    if new_origin >= origin || len - new_origin > MAX_WINDOW {
        return LogFetch::Exhausted;
    }
    let inserted = match read_span(file, new_origin, origin) {
        Ok(prefix) => inserted_lines(&String::from_utf8_lossy(&prefix)),
        Err(error) => return LogFetch::Failed(error),
    };
    match page_from(file, len, new_origin, len, page, false) {
        Ok(LogFetch::Page(mut page)) => {
            page.inserted = inserted;
            page.reset = false;
            Ok(LogFetch::Page(page))
        }
        other => other,
    }
    .unwrap_or_else(LogFetch::Failed)
}

pub fn fetch_refresh(path: &Path, page: u64, origin: u64, end: u64) -> LogFetch {
    let Ok((mut file, len)) = open_len(path) else {
        return LogFetch::Failed("No log yet.".into());
    };
    refresh_of(&mut file, len, page, origin, end)
}

fn refresh_of(
    file: &mut (impl Read + Seek),
    len: u64,
    page: u64,
    origin: u64,
    end: u64,
) -> LogFetch {
    if len < end || origin > len {
        return tail_of(file, len, page);
    }
    if len == end {
        return LogFetch::Same;
    }
    if len.saturating_sub(origin) > MAX_WINDOW {
        return trim_window(file, len, origin).unwrap_or_else(LogFetch::Failed);
    }
    page_from(file, len, origin, len, page, false).unwrap_or_else(LogFetch::Failed)
}

/// Keep the newest bytes once the loaded window would pass [`MAX_WINDOW`].
fn trim_window(
    file: &mut (impl Read + Seek),
    len: u64,
    old_origin: u64,
) -> Result<LogFetch, String> {
    let rough = len.saturating_sub(MAX_WINDOW);
    let new_origin = align_forward(file, rough, len)?.max(old_origin);
    let dropped = if new_origin > old_origin {
        let prefix = read_span(file, old_origin, new_origin)?;
        inserted_lines(&String::from_utf8_lossy(&prefix))
    } else {
        0
    };
    match page_from(file, len, new_origin, len, MAX_WINDOW, false)? {
        LogFetch::Page(mut page) => {
            page.dropped = dropped;
            page.reset = false;
            Ok(LogFetch::Page(page))
        }
        other => Ok(other),
    }
}

fn page_from(
    file: &mut (impl Read + Seek),
    len: u64,
    requested: u64,
    end: u64,
    page: u64,
    tail: bool,
) -> Result<LogFetch, String> {
    let end = end.min(len);
    let origin = if tail {
        let rough = len.saturating_sub(page.max(1));
        align_forward(file, rough, len)?
    } else {
        requested.min(end)
    };
    if end < origin {
        return Err("log window is out of range".into());
    }
    let bytes = read_span(file, origin, end)?;
    let decoded = decode_log(&String::from_utf8_lossy(&bytes));
    let mut lines = decoded.lines;
    let mut paints = decoded.paints;
    let mut has_more = origin > 0 && end.saturating_sub(origin) < MAX_WINDOW;
    if lines.is_empty() {
        lines.push("Log is empty.".into());
        paints.push(Vec::new());
        has_more = false;
    }
    Ok(LogFetch::Page(LogPage {
        lines,
        paints,
        origin,
        end,
        has_more,
        inserted: 0,
        dropped: 0,
        reset: tail,
    }))
}

fn service_id_ok(service: &str) -> bool {
    !service.is_empty()
        && service.len() < 200
        && service != "."
        && service != ".."
        // Any name the daemon writes a log for, as long as it stays in the folder.
        && !service
            .chars()
            .any(|ch| ch.is_control() || matches!(ch, '/' | '\\'))
}

/// The runtime directory a project daemon writes to: `runtimeDirectory:` from
/// its `hearth.yaml`, else `.hearth/runtime-v1` under the root.
pub fn runtime_directory(root: &Path) -> PathBuf {
    let yaml = ["hearth.yaml", "hearth.yml"]
        .iter()
        .find_map(|name| std::fs::read_to_string(root.join(name)).ok())
        .unwrap_or_default();
    runtime_in(&yaml, root)
}

/// [`runtime_directory`] for a catalog already read.
pub fn runtime_in(yaml: &str, root: &Path) -> PathBuf {
    for raw in yaml.lines() {
        if raw.starts_with([' ', '\t', '#']) {
            continue;
        }
        let Some(rest) = raw.trim().strip_prefix("runtimeDirectory:") else {
            continue;
        };
        let value = match rest.trim() {
            quoted if quoted.starts_with(['"', '\'']) => {
                quoted[1..].split(&quoted[..1]).next().unwrap_or("")
            }
            plain => plain.split(" #").next().unwrap_or("").trim_end(),
        };
        if value.is_empty() || value.contains('\0') {
            break;
        }
        let path = PathBuf::from(value);
        return if path.is_absolute() {
            path
        } else {
            root.join(path)
        };
    }
    root.join(".hearth/runtime-v1")
}

/// The smp daemon's runtime directory. Its root is `~/.hearth/shared`, and the
/// runtime directory sits directly under it rather than in a nested `.hearth`,
/// because that root already is the hearth-namespaced directory.
pub fn shared_runtime_directory() -> PathBuf {
    ns_ui::home_dir().join(".hearth/shared/runtime-v1")
}

fn open_len(path: &Path) -> Result<(File, u64), String> {
    let file = File::open(path).map_err(|_| "No log yet.".to_string())?;
    let len = file.metadata().map_err(|error| error.to_string())?.len();
    Ok((file, len))
}

fn read_span(file: &mut (impl Read + Seek), start: u64, end: u64) -> Result<Vec<u8>, String> {
    if end < start {
        return Err("log window is out of range".into());
    }
    let len = (end - start) as usize;
    if len > MAX_WINDOW as usize {
        return Err("log window is too large".into());
    }
    file.seek(SeekFrom::Start(start))
        .map_err(|error| error.to_string())?;
    let mut buf = vec![0u8; len];
    file.read_exact(&mut buf)
        .map_err(|error| error.to_string())?;
    Ok(buf)
}

/// First byte of a line at or after `rough`. A cut through the middle of a
/// line waits for the next newline so the pane does not open on a fragment.
fn align_forward(file: &mut (impl Read + Seek), rough: u64, end: u64) -> Result<u64, String> {
    if rough == 0 || rough >= end {
        return Ok(rough.min(end));
    }
    let prev = read_span(file, rough - 1, rough)?;
    if prev.first() == Some(&b'\n') {
        return Ok(rough);
    }
    let buf = read_span(file, rough, end)?;
    if let Some(index) = buf.iter().position(|byte| *byte == b'\n') {
        let next = rough + index as u64 + 1;
        if next < end {
            return Ok(next);
        }
    }
    Ok(rough)
}

/// First byte of the line that contains `rough`, looking back at most
/// [`BACKSCAN`] bytes. Reaching byte 0 means the file start.
fn line_start_at_or_before(file: &mut (impl Read + Seek), rough: u64) -> Result<u64, String> {
    if rough == 0 {
        return Ok(0);
    }
    let from = rough.saturating_sub(BACKSCAN);
    let buf = read_span(file, from, rough)?;
    if let Some(index) = buf.iter().rposition(|byte| *byte == b'\n') {
        return Ok(from + index as u64 + 1);
    }
    if from == 0 { Ok(0) } else { Ok(rough) }
}

fn inserted_lines(prefix: &str) -> usize {
    if prefix.is_empty() {
        0
    } else {
        decode_log(prefix).plain.matches('\n').count()
    }
}

struct Decoded {
    plain: String,
    lines: Vec<String>,
    paints: Vec<Vec<LogPaint>>,
}

#[derive(Clone, Copy, PartialEq, Eq, Default)]
struct Sgr {
    fg: Option<AnsiColor>,
    bg: Option<AnsiColor>,
    bold: bool,
    dim: bool,
    italic: bool,
    underline: bool,
    reverse: bool,
}

impl Sgr {
    fn styled(self) -> bool {
        self.fg.is_some()
            || self.bg.is_some()
            || self.bold
            || self.dim
            || self.italic
            || self.underline
            || self.reverse
    }

    fn paint(self, start: usize, end: usize) -> LogPaint {
        LogPaint {
            start,
            end,
            fg: self.fg,
            bg: self.bg,
            bold: self.bold,
            dim: self.dim,
            italic: self.italic,
            underline: self.underline,
            reverse: self.reverse,
        }
    }

    fn apply(self, parts: &[u32]) -> Self {
        let mut next = self;
        let mut index = 0;
        while index < parts.len() {
            let code = parts[index];
            match code {
                0 => next = Sgr::default(),
                1 => next.bold = true,
                2 => next.dim = true,
                3 => next.italic = true,
                4 => next.underline = true,
                7 => next.reverse = true,
                22 => {
                    next.bold = false;
                    next.dim = false;
                }
                23 => next.italic = false,
                24 => next.underline = false,
                27 => next.reverse = false,
                39 => next.fg = None,
                49 => next.bg = None,
                30..=37 => next.fg = Some(ansi_color(code - 30)),
                40..=47 => next.bg = Some(ansi_color(code - 40)),
                90..=97 => next.fg = Some(ansi_color(code - 90 + 8)),
                100..=107 => next.bg = Some(ansi_color(code - 100 + 8)),
                38 | 48 => {
                    let foreground = code == 38;
                    if parts.get(index + 1) == Some(&5) && index + 2 < parts.len() {
                        if let Some(color) = indexed_color(parts[index + 2]) {
                            if foreground {
                                next.fg = Some(color)
                            } else {
                                next.bg = Some(color)
                            }
                        }
                        index += 2;
                    } else if parts.get(index + 1) == Some(&2) && index + 4 < parts.len() {
                        let color = AnsiColor::Rgb(
                            (parts[index + 2].min(255) << 16)
                                | (parts[index + 3].min(255) << 8)
                                | parts[index + 4].min(255),
                        );
                        if foreground {
                            next.fg = Some(color)
                        } else {
                            next.bg = Some(color)
                        }
                        index += 4;
                    }
                }
                _ => {}
            }
            index += 1;
        }
        next
    }
}

/// ANSI 0 is black. The log pane is dark, so foreground 0 is a readable gray.
/// The named colours: 0 to 7, and 8 to 15 for their bright forms.
fn ansi_color(index: u32) -> AnsiColor {
    AnsiColor::Named((index % 8) as u8)
}

fn indexed_color(index: u32) -> Option<AnsiColor> {
    if index <= 15 {
        return Some(ansi_color(index));
    }
    if (232..=255).contains(&index) {
        let level = 8 + (index - 232) * 10;
        return Some(AnsiColor::Rgb((level << 16) | (level << 8) | level));
    }
    if (16..=231).contains(&index) {
        let n = index - 16;
        let steps = [0, 95, 135, 175, 215, 255];
        let red = steps[(n / 36) as usize];
        let green = steps[((n / 6) % 6) as usize];
        let blue = steps[(n % 6) as usize];
        return Some(AnsiColor::Rgb((red << 16) | (green << 8) | blue));
    }
    None
}

/// Drop cursor, erase, and OSC sequences. SGR colors stay on the plain text.
fn decode_log(text: &str) -> Decoded {
    let mut log = Decoding {
        last_newline: text.is_empty(),
        ..Decoding::default()
    };
    vte::Parser::new().advance(&mut log, text.as_bytes());
    if !log.last_newline {
        log.end_line();
    }
    Decoded {
        plain: log.plain,
        lines: log.lines,
        paints: log.all,
    }
}

/// What `vte` has read so far: the open line, its styled runs, and the lines
/// before it.
#[derive(Default)]
struct Decoding {
    style: Sgr,
    plain: String,
    line: String,
    paints: Vec<LogPaint>,
    run_at: Option<usize>,
    lines: Vec<String>,
    all: Vec<Vec<LogPaint>>,
    last_newline: bool,
}

impl Decoding {
    fn end_run(&mut self) {
        let Some(start) = self.run_at.take() else {
            return;
        };
        if self.line.len() > start && self.style.styled() {
            self.paints.push(self.style.paint(start, self.line.len()));
        }
    }

    fn end_line(&mut self) {
        self.end_run();
        self.lines.push(std::mem::take(&mut self.line));
        self.all.push(std::mem::take(&mut self.paints));
    }
}

impl vte::Perform for Decoding {
    fn print(&mut self, ch: char) {
        if !self.style.styled() {
            self.run_at = None;
        } else if self.run_at.is_none() {
            self.run_at = Some(self.line.len());
        }
        self.line.push(ch);
        self.plain.push(ch);
        self.last_newline = false;
    }

    /// Of the control bytes only the tab is text and the newline ends a line.
    fn execute(&mut self, byte: u8) {
        match byte {
            b'\n' => {
                self.end_line();
                self.plain.push('\n');
                self.last_newline = true;
            }
            b'\t' => self.print('\t'),
            _ => {}
        }
    }

    fn csi_dispatch(
        &mut self,
        params: &vte::Params,
        intermediates: &[u8],
        ignore: bool,
        action: char,
    ) {
        if action != 'm' || ignore || !intermediates.is_empty() {
            return;
        }
        let codes: Vec<u32> = params
            .iter()
            .flatten()
            .map(|code| u32::from(*code))
            .collect();
        let updated = self.style.apply(&codes);
        if updated != self.style {
            self.end_run();
            self.style = updated;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp(name: &str) -> PathBuf {
        let path =
            std::env::temp_dir().join(format!("hearth-logbuf-{name}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&path);
        std::fs::create_dir_all(&path).unwrap();
        path
    }

    fn write(path: &Path, text: &str) {
        std::fs::write(path, text).unwrap();
    }

    fn page(fetch: LogFetch) -> LogPage {
        match fetch {
            LogFetch::Page(page) => page,
            other => panic!("expected a page, got {other:?}"),
        }
    }

    #[test]
    fn a_service_named_in_vietnamese_has_a_log_and_no_name_leaves_the_folder() {
        let runtime = Path::new("/work/.hearth/runtime-v1");
        for name in ["máy-chủ", "thông báo", "api@2"] {
            assert_eq!(
                service_log_path(runtime, name),
                Some(runtime.join("logs").join(format!("{name}.log")))
            );
        }
        for name in ["", ".", "..", "../x", "a/b", "a\\b", "a\0b"] {
            assert_eq!(service_log_path(runtime, name), None, "{name:?}");
        }
    }

    #[test]
    fn tail_of_a_short_file_is_the_whole_file() {
        let dir = temp("short");
        let path = dir.join("svc.log");
        write(&path, "one\ntwo\nthree\n");
        let page = page(fetch_tail(&path, 64));
        assert_eq!(page.lines, vec!["one", "two", "three"]);
        assert!(!page.has_more);
        assert_eq!(page.origin, 0);
        assert!(page.reset);
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn tail_opens_on_the_newest_line_and_earlier_pages_rebuild_the_file() {
        let dir = temp("pages");
        let path = dir.join("svc.log");
        let lines: Vec<String> = (0..40).map(|index| format!("line-{index:02}")).collect();
        write(&path, &(lines.join("\n") + "\n"));
        let mut window = page(fetch_tail(&path, 80));
        assert_eq!(window.lines.last().unwrap(), "line-39");
        assert!(window.has_more);
        assert_ne!(window.lines.first().unwrap(), "line-00");
        let mut guard = 0;
        while window.has_more {
            guard += 1;
            assert!(guard < 20, "paging did not reach the start");
            let next = page(fetch_earlier(&path, 80, window.origin, window.end));
            assert!(next.inserted > 0);
            assert_eq!(next.lines.len(), window.lines.len() + next.inserted);
            assert_eq!(next.lines[next.inserted..], window.lines[..]);
            window = next;
        }
        assert_eq!(window.lines, lines);
        assert!(matches!(
            fetch_earlier(&path, 80, window.origin, window.end),
            LogFetch::Exhausted
        ));
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn refresh_appends_and_a_shorter_file_resets_the_tail() {
        let dir = temp("refresh");
        let path = dir.join("svc.log");
        write(&path, "alpha\nbeta\n");
        let first = page(fetch_tail(&path, 64));
        assert!(matches!(
            fetch_refresh(&path, 64, first.origin, first.end),
            LogFetch::Same
        ));
        write(&path, "alpha\nbeta\ngamma\n");
        let grown = page(fetch_refresh(&path, 64, first.origin, first.end));
        assert_eq!(grown.lines, vec!["alpha", "beta", "gamma"]);
        assert!(!grown.reset);
        assert_eq!(grown.inserted, 0);
        write(&path, "only\n");
        let reset = page(fetch_refresh(&path, 64, grown.origin, grown.end));
        assert!(reset.reset);
        assert_eq!(reset.lines, vec!["only"]);
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn ansi_and_crlf_do_not_become_extra_lines() {
        let dir = temp("ansi");
        let path = dir.join("svc.log");
        write(&path, "plain\r\n\u{1b}[31mred\u{1b}[0m\r\n");
        let page = page(fetch_tail(&path, 64));
        assert_eq!(page.lines, vec!["plain", "red"]);
        assert!(page.paints[0].is_empty());
        assert_eq!(page.paints[1][0].fg, Some(AnsiColor::Named(1)));
        assert_eq!(page.paints[1][0].start, 0);
        assert_eq!(page.paints[1][0].end, 3);
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn sgr_colors_stay_on_the_plain_text_and_cross_lines() {
        let dir = temp("color");
        let path = dir.join("svc.log");
        write(
            &path,
            "\u{1b}[32mLOG\u{1b}[39m \u{1b}[38;5;3m[Nest]\u{1b}[0m\n\u{1b}[1;31mred\nstill\u{1b}[0m\n\u{1b}[2K\u{1b}[1Gkeep\n",
        );
        let page = page(fetch_tail(&path, 256));
        assert_eq!(page.lines, vec!["LOG [Nest]", "red", "still", "keep"]);
        assert_eq!(page.paints[0][0].fg, Some(AnsiColor::Named(2)));
        assert_eq!(
            &page.lines[0][page.paints[0][0].start..page.paints[0][0].end],
            "LOG"
        );
        assert_eq!(page.paints[0][1].fg, Some(AnsiColor::Named(3)));
        assert_eq!(
            &page.lines[0][page.paints[0][1].start..page.paints[0][1].end],
            "[Nest]"
        );
        assert!(page.paints[1][0].bold);
        assert_eq!(page.paints[1][0].fg, Some(AnsiColor::Named(1)));
        assert_eq!(page.paints[2][0].fg, Some(AnsiColor::Named(1)));
        assert!(page.paints[3].is_empty());
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn private_modes_and_bells_leave_no_text_and_tabs_stay() {
        let decoded =
            decode_log("\u{1b}[?25l\ta\u{7}b\u{1b}]0;title\u{7}\u{1b}[?25h\n\u{1b}[38:5:2mc\n");
        assert_eq!(decoded.lines, vec!["\tab", "c"]);
        assert_eq!(decoded.plain, "\tab\nc\n");
        assert_eq!(decoded.paints[1][0].fg, Some(AnsiColor::Named(2)));
    }

    #[test]
    fn missing_file_is_a_soft_failure() {
        let dir = temp("missing");
        assert!(matches!(
            fetch_tail(&dir.join("nope.log"), 64),
            LogFetch::Failed(_)
        ));
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn service_path_stays_inside_the_runtime_log_dir() {
        let dir = temp("path");
        write(
            &dir.join("hearth.yaml"),
            "runtimeDirectory: .hearth/runtime-v1\nservices:\n",
        );
        let runtime = runtime_directory(&dir);
        assert!(runtime.ends_with(".hearth/runtime-v1"));
        let path = service_log_path(&runtime, "config-server").unwrap();
        assert!(path.ends_with(".hearth/runtime-v1/logs/config-server.log"));
        assert!(service_log_path(&runtime, "../secret").is_none());
        assert!(service_log_path(&runtime, "a/b").is_none());
        assert!(service_log_path(&runtime, "").is_none());
        // A shared instance id carries its version, so `@` is a legal id.
        assert!(service_log_path(&runtime, "redis@8.2.10").is_some());
        assert!(shared_runtime_directory().ends_with(".hearth/shared/runtime-v1"));
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn refresh_drops_the_front_once_the_window_passes_a_megabyte() {
        let dir = temp("trim");
        let path = dir.join("svc.log");
        let mut body = String::new();
        for index in 0..1000 {
            body.push_str(&format!("A{index:06}\n"));
        }
        write(&path, &body);
        let first = page(fetch_tail(&path, 2 * 1024 * 1024));
        assert_eq!(first.origin, 0);
        assert_eq!(first.lines[0], "A000000");
        let mut file = std::fs::OpenOptions::new()
            .append(true)
            .open(&path)
            .unwrap();
        let mut extra = 0usize;
        while std::fs::metadata(&path).unwrap().len() <= 1024 * 1024 {
            use std::io::Write;
            file.write_all(b"B234567\n").unwrap();
            extra += 1;
        }
        let grown = page(fetch_refresh(&path, 1024 * 1024, first.origin, first.end));
        assert!(grown.dropped > 0, "dropped {}", grown.dropped);
        assert!(!grown.reset);
        assert!(grown.origin > 0);
        assert_eq!(grown.lines.last().map(String::as_str), Some("B234567"));
        assert_ne!(grown.lines[0], "A000000");
        assert_eq!(grown.lines.len() + grown.dropped, first.lines.len() + extra);
        let _ = std::fs::remove_dir_all(dir);
    }

    /// xorshift: the same cases on every run.
    fn random(seed: &mut u64, below: usize) -> usize {
        *seed ^= *seed << 13;
        *seed ^= *seed >> 7;
        *seed ^= *seed << 17;
        (*seed % below as u64) as usize
    }

    /// A service may print anything. Escape sequences, whole or cut short, next
    /// to any character never stop the window, and every colour span lies on
    /// whole characters of its line.
    #[test]
    fn any_output_decodes_into_whole_characters() {
        const PARTS: [&str; 26] = [
            "\x1b",
            "[",
            "]",
            "(",
            "0",
            "1",
            "3",
            "38",
            "48",
            ";",
            "5",
            "2",
            "255",
            "999999999999",
            "m",
            "K",
            "\\",
            "\x07",
            "\n",
            "\r",
            " ",
            "a",
            "é",
            "₫",
            "🙂",
            "\x1b[31m",
        ];
        let mut seed = 0x9E37_79B9_7F4A_7C15;
        for _ in 0..200_000 {
            let text: String = (0..random(&mut seed, 14))
                .map(|_| PARTS[random(&mut seed, PARTS.len())])
                .collect();
            let decoded = decode_log(&text);
            assert_eq!(decoded.lines.len(), decoded.paints.len(), "{text:?}");
            for (line, paints) in decoded.lines.iter().zip(&decoded.paints) {
                assert!(!line.contains(['\x1b', '\n', '\r']), "{text:?}");
                let mut from = 0;
                for paint in paints {
                    assert!(
                        from <= paint.start && paint.start < paint.end && paint.end <= line.len(),
                        "{text:?} {paints:?}"
                    );
                    assert!(line.is_char_boundary(paint.start) && line.is_char_boundary(paint.end));
                    from = paint.end;
                }
            }
        }
    }

    /// Reading a log page by page, while the service keeps writing, shows the
    /// lines that are in the file: none twice, none missing, none cut.
    #[test]
    fn paging_up_and_following_show_the_file_as_it_is() {
        let dir = temp("paging");
        let path = dir.join("web.log");
        let mut seed = 0x2545_F491_4F6C_DD1D;
        for run in 0..60 {
            let mut text = String::new();
            let mut number = 0;
            let mut more = |seed: &mut u64, text: &mut String| {
                for _ in 0..random(seed, 30) + 1 {
                    let width = random(seed, 50);
                    text.push_str(&format!("{number} {}\n", "đ".repeat(width)));
                    number += 1;
                }
            };
            more(&mut seed, &mut text);
            write(&path, &text);
            // At least one line: a line longer than a page is shown from its middle.
            let size = 128 + random(&mut seed, 600) as u64;
            let mut shown = page(fetch_tail(&path, size));
            for step in 0..20 {
                match random(&mut seed, 3) {
                    0 => {
                        more(&mut seed, &mut text);
                        write(&path, &text);
                    }
                    1 => match fetch_refresh(&path, size, shown.origin, shown.end) {
                        LogFetch::Page(next) => shown = next,
                        LogFetch::Same => assert_eq!(shown.end, text.len() as u64),
                        other => panic!("{other:?}"),
                    },
                    _ => match fetch_earlier(&path, size, shown.origin, shown.end) {
                        LogFetch::Page(next) => {
                            assert!(next.origin < shown.origin);
                            shown = next;
                        }
                        LogFetch::Exhausted => assert_eq!(shown.origin, 0),
                        other => panic!("{other:?}"),
                    },
                }
                let span = &text[shown.origin as usize..shown.end as usize];
                assert!(
                    shown.origin == 0 || text.as_bytes()[shown.origin as usize - 1] == b'\n',
                    "run {run} step {step}: the window opens inside a line"
                );
                assert_eq!(
                    shown.lines,
                    span.lines().collect::<Vec<_>>(),
                    "run {run} step {step}"
                );
            }
        }
        let _ = std::fs::remove_dir_all(dir);
    }
}
