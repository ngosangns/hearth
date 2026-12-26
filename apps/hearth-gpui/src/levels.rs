//! Which lines of a log are warnings or errors. A record that announces a
//! level carries it to its continuation lines.

use std::ops::Range;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Level {
    None,
    Warn,
    Error,
}

/// The level a line carries, and the byte range of the word that named it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct LineLevel {
    pub level: Level,
    pub token: Option<Range<usize>>,
}

impl LineLevel {
    const NONE: Self = Self {
        level: Level::None,
        token: None,
    };
}

enum Seen {
    Level(Level, Range<usize>),
    /// A new record with no warning or error level.
    Record,
    /// Nothing recognised.
    Plain,
}

fn tokens(line: &str) -> Vec<(Range<usize>, &str)> {
    let mut out = Vec::new();
    let mut from = None;
    for (at, ch) in line.char_indices() {
        if ch.is_whitespace() {
            if let Some(start) = from.take() {
                out.push((start..at, &line[start..at]));
            }
        } else if from.is_none() {
            from = Some(at);
        }
        if out.len() == 4 {
            return out;
        }
    }
    if let Some(start) = from {
        out.push((start..line.len(), &line[start..]));
    }
    out
}

fn timestampish(token: &str) -> bool {
    token
        .trim_start_matches(['[', '('])
        .chars()
        .next()
        .is_some_and(|ch| ch.is_ascii_digit())
}

fn classify(token: &str) -> Option<Option<Level>> {
    let word = token
        .trim_matches(|ch: char| "[]():<>|=!-,".contains(ch))
        .to_ascii_lowercase();
    let word = word.strip_prefix("level=").unwrap_or(&word);
    match word {
        "error" | "err" | "fatal" | "panic" | "critical" | "crit" | "severe" | "exception" => {
            Some(Some(Level::Error))
        }
        "warn" | "warning" => Some(Some(Level::Warn)),
        "info" | "debug" | "trace" | "notice" | "log" | "verbose" => Some(None),
        _ => None,
    }
}

fn detect(line: &str) -> Seen {
    // An indented line continues the record above it.
    if line.starts_with(char::is_whitespace) {
        return Seen::Plain;
    }
    let mut stamped = false;
    for (range, token) in tokens(line).into_iter().take(3) {
        match classify(token) {
            Some(Some(level)) => return Seen::Level(level, range),
            Some(None) => return Seen::Record,
            None => {
                if timestampish(token) {
                    stamped = true;
                } else if token != "npm" {
                    break;
                }
            }
        }
    }
    if stamped { Seen::Record } else { Seen::Plain }
}

/// One entry per line. A line that names a level starts a block; the lines
/// after it keep that level until a blank line or a new record.
pub fn levels(lines: &[String]) -> Vec<LineLevel> {
    let mut carry = Level::None;
    lines
        .iter()
        .map(|line| {
            if line.trim().is_empty() {
                carry = Level::None;
                return LineLevel::NONE;
            }
            match detect(line) {
                Seen::Level(level, range) => {
                    carry = level;
                    LineLevel {
                        level,
                        token: Some(range),
                    }
                }
                Seen::Record => {
                    carry = Level::None;
                    LineLevel::NONE
                }
                Seen::Plain => LineLevel {
                    level: carry,
                    token: None,
                },
            }
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn lines(text: &[&str]) -> Vec<String> {
        text.iter().map(|line| line.to_string()).collect()
    }

    #[test]
    fn a_warning_record_colours_its_continuation_until_a_blank_line() {
        let source = lines(&[
            "Warning: /path/to/file.mjs depends on 'x'",
            "For more info see: https://example.dev",
            "",
            "NX   Successfully ran target build",
            "2025-01-01 10:00:00 ERROR boom",
            "    at main (index.js:1)",
            "2025-01-01 10:00:01 INFO fine",
            "    detail",
            "npm ERR! code E404",
        ]);
        let found = levels(&source);
        let kinds: Vec<Level> = found.iter().map(|line| line.level).collect();
        assert_eq!(
            kinds,
            vec![
                Level::Warn,
                Level::Warn,
                Level::None,
                Level::None,
                Level::Error,
                Level::Error,
                Level::None,
                Level::None,
                Level::Error,
            ]
        );
        assert_eq!(found[0].token, Some(0..8));
        assert_eq!(found[1].token, None);
        assert_eq!(found[4].token.clone().map(|r| &source[4][r]), Some("ERROR"));
    }

    #[test]
    fn a_level_word_inside_a_sentence_is_not_a_level() {
        let found = levels(&lines(&[
            "the error rate is fine",
            "Compiling errors-crate v1",
        ]));
        assert!(found.iter().all(|line| line.level == Level::None));
    }

    /// Whatever the lines hold, each gets one answer and a named word is a
    /// whole-character slice of its own line.
    #[test]
    fn any_lines_are_coloured_without_cutting_a_character() {
        const PARTS: [&str; 16] = [
            "error",
            "WARN:",
            "info",
            "level=",
            "[",
            "]",
            " ",
            "\t",
            "2025-01-01",
            "npm",
            "é",
            "🙂",
            "\u{3000}",
            "!",
            "",
            "Fatal",
        ];
        let mut seed: u64 = 0x9E37_79B9_7F4A_7C15;
        for _ in 0..50_000 {
            let mut next = |below: usize| {
                seed ^= seed << 13;
                seed ^= seed >> 7;
                seed ^= seed << 17;
                (seed % below as u64) as usize
            };
            let source: Vec<String> = (0..next(5))
                .map(|_| (0..next(8)).map(|_| PARTS[next(PARTS.len())]).collect())
                .collect();
            let found = levels(&source);
            assert_eq!(found.len(), source.len());
            for (line, level) in source.iter().zip(found) {
                if let Some(token) = level.token {
                    assert!(line.get(token).is_some(), "{line:?}");
                    assert_ne!(level.level, Level::None);
                }
                if line.trim().is_empty() {
                    assert_eq!(level.level, Level::None);
                }
            }
        }
    }
}
