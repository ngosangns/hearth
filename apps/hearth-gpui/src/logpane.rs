//! Hearth's side of the shared log pane: what `ns_ui::LogView` is given, and
//! the colour of each line. Wrapping, selection, copy, search, following and
//! keeping the place when older lines load are the view's job.

use std::cell::RefCell;
use std::rc::Rc;

use gpui::{AppContext as _, Context, Entity, FontStyle, FontWeight, HighlightStyle, Hsla, Window};
use gpui::{UnderlineStyle, px};
use gpui_kit::component::{ActiveTheme as _, Theme};
use ns_ui::{LineStyle, LogView};

use crate::levels::{self, Level, LineLevel};
use crate::logbuf::{AnsiColor, LogPage, LogPaint};

/// The theme colours a log line can use.
#[derive(Clone, Copy, Default)]
struct Colors {
    ansi: [Hsla; 8],
    foreground: Hsla,
    background: Hsla,
    warning: Hsla,
    danger: Hsla,
    error_wash: Hsla,
}

impl Colors {
    fn of(theme: &Theme) -> Self {
        Colors {
            // ANSI order: black, red, green, yellow, blue, magenta, cyan, white.
            ansi: [
                theme.muted_foreground,
                theme.red,
                theme.green,
                theme.yellow,
                theme.blue,
                theme.magenta,
                theme.cyan,
                theme.foreground,
            ],
            foreground: theme.foreground,
            background: theme.background,
            warning: theme.warning,
            danger: theme.danger,
            error_wash: theme.danger.opacity(0.12),
        }
    }

    fn resolve(&self, color: AnsiColor) -> Hsla {
        match color {
            AnsiColor::Named(index) => self.ansi[usize::from(index % 8)],
            AnsiColor::Rgb(rgb) => gpui::rgb(rgb).into(),
        }
    }
}

/// What the line style reads. Line numbers from the view count down below
/// zero for lines added above the first text, so `above` shifts them back.
#[derive(Default)]
struct Painted {
    above: usize,
    paints: Vec<Vec<LogPaint>>,
    levels: Vec<LineLevel>,
    colors: Colors,
}

impl Painted {
    fn style(&self, number: isize, text: &str) -> Vec<(std::ops::Range<usize>, HighlightStyle)> {
        let Some(index) = number.checked_add_unsigned(self.above) else {
            return Vec::new();
        };
        let Ok(index) = usize::try_from(index) else {
            return Vec::new();
        };
        let level = self.levels.get(index);
        let paints = self.paints.get(index).map(Vec::as_slice).unwrap_or(&[]);
        let error = level.is_some_and(|line| line.level == Level::Error);
        let token = level.and_then(|line| {
            let color = match line.level {
                Level::Warn => self.colors.warning,
                Level::Error => self.colors.danger,
                Level::None => return None,
            };
            line.token.clone().map(|range| (range, color))
        });
        let clamp = |at: usize| {
            let mut at = at.min(text.len());
            while !text.is_char_boundary(at) {
                at -= 1;
            }
            at
        };
        let mut cuts = vec![0, text.len()];
        for paint in paints {
            cuts.extend([clamp(paint.start), clamp(paint.end)]);
        }
        if let Some((range, _)) = &token {
            cuts.extend([clamp(range.start), clamp(range.end)]);
        }
        cuts.sort_unstable();
        cuts.dedup();
        let mut out = Vec::new();
        for pair in cuts.windows(2) {
            let (start, end) = (pair[0], pair[1]);
            let within = |from: usize, to: usize| from <= start && to >= end;
            let paint = paints.iter().find(|paint| within(paint.start, paint.end));
            let mut style = paint.map(|paint| self.painted(paint)).unwrap_or_default();
            if let Some((range, color)) = &token
                && within(range.start, range.end)
            {
                style.color.get_or_insert(*color);
                style.font_weight = Some(FontWeight::BOLD);
            }
            // An error line has a wash behind its text, not across the row.
            if error {
                style.background_color.get_or_insert(self.colors.error_wash);
            }
            if style != HighlightStyle::default() {
                out.push((start..end, style));
            }
        }
        out
    }

    fn painted(&self, paint: &LogPaint) -> HighlightStyle {
        let mut foreground = paint.fg.map(|color| self.colors.resolve(color));
        let mut background = paint.bg.map(|color| self.colors.resolve(color));
        if paint.reverse {
            let fore = foreground.unwrap_or(self.colors.foreground);
            let back = background.unwrap_or(self.colors.background);
            foreground = Some(back);
            background = Some(fore);
        }
        HighlightStyle {
            color: foreground,
            background_color: background,
            font_weight: paint.bold.then_some(FontWeight::BOLD),
            font_style: paint.italic.then_some(FontStyle::Italic),
            underline: paint.underline.then(|| UnderlineStyle {
                thickness: px(1.),
                color: foreground,
                wavy: false,
            }),
            fade_out: paint.dim.then_some(0.45),
            ..Default::default()
        }
    }
}

/// The log view and the text it holds.
pub(crate) struct LogPane {
    pub view: Entity<LogView>,
    painted: Rc<RefCell<Painted>>,
    /// The text last given to the view.
    shown: String,
}

impl LogPane {
    pub fn new<V: 'static>(window: &mut Window, cx: &mut Context<V>) -> Self {
        let painted = Rc::new(RefCell::new(Painted::default()));
        painted.borrow_mut().colors = Colors::of(cx.theme());
        let read = painted.clone();
        let style: LineStyle = Rc::new(move |number, text| read.borrow().style(number, text));
        let view = cx.new(|cx| LogView::new("Service log", style, window, cx));
        LogPane {
            view,
            painted,
            shown: String::new(),
        }
    }

    pub fn is_empty(&self) -> bool {
        self.shown.is_empty()
    }

    /// True when `text` is everything the view holds.
    pub fn is_shown(&self, text: &str) -> bool {
        self.shown == text
    }

    #[cfg(feature = "devtools")]
    pub fn lines(&self) -> usize {
        self.painted.borrow().paints.len()
    }

    /// Follows the theme on screen. The view asks for the styles again itself.
    pub fn theme(&self, theme: &Theme) {
        self.painted.borrow_mut().colors = Colors::of(theme);
    }

    pub fn clear<V: 'static>(&mut self, window: &mut Window, cx: &mut Context<V>) {
        self.shown.clear();
        {
            let mut painted = self.painted.borrow_mut();
            painted.above = 0;
            painted.paints.clear();
            painted.levels.clear();
        }
        self.view
            .update(cx, |view, cx| view.set_text(String::new(), window, cx));
    }

    /// Gives the view the difference between `page` and what it holds: older
    /// lines above, newer text at the end, or a fresh text when neither fits.
    pub fn show<V: 'static>(&mut self, page: &LogPage, window: &mut Window, cx: &mut Context<V>) {
        let split = page.inserted.min(page.lines.len());
        let older = page.lines[..split].join("\n");
        let rest = page.lines[split..].join("\n");
        let grown = !page.reset
            && page.dropped == 0
            && !self.shown.is_empty()
            && rest.starts_with(&self.shown);
        {
            let mut painted = self.painted.borrow_mut();
            painted.above = if grown { painted.above + split } else { 0 };
            painted.levels = levels::levels(&page.lines);
            painted.paints = page.paints.clone();
        }
        if grown {
            let added = rest[self.shown.len()..].to_string();
            self.view.update(cx, |view, cx| {
                if !added.is_empty() {
                    view.append(added, window, cx);
                }
                if split > 0 {
                    view.prepend(older.clone(), window, cx);
                }
            });
            self.shown = if split > 0 {
                format!("{older}\n{rest}")
            } else {
                rest
            };
        } else {
            let text = page.lines.join("\n");
            self.shown.clone_from(&text);
            self.view
                .update(cx, |view, cx| view.set_text(text, window, cx));
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn painted(lines: &[&str], paints: Vec<Vec<LogPaint>>) -> Painted {
        let lines: Vec<String> = lines.iter().map(|line| line.to_string()).collect();
        Painted {
            above: 0,
            paints,
            levels: levels::levels(&lines),
            colors: Colors {
                danger: gpui::red(),
                error_wash: gpui::red().opacity(0.12),
                warning: gpui::yellow(),
                ..Default::default()
            },
        }
    }

    #[test]
    fn an_error_line_washes_only_its_text_and_bolds_the_word() {
        let line = "ERROR không kết nối được";
        let spans = painted(&[line], vec![Vec::new()]).style(0, line);
        assert_eq!(spans.first().map(|span| span.0.clone()), Some(0..5));
        assert_eq!(spans[0].1.font_weight, Some(FontWeight::BOLD));
        assert_eq!(spans[0].1.color, Some(gpui::red()));
        assert!(spans.iter().all(|span| span.1.background_color.is_some()));
        assert_eq!(spans.last().map(|span| span.0.end), Some(line.len()));
    }

    #[test]
    fn line_numbers_stay_on_their_line_after_older_lines_load() {
        let mut shown = painted(&["INFO one", "WARN two"], vec![Vec::new(); 2]);
        assert!(shown.style(0, "INFO one").is_empty());
        shown = painted(
            &["ERROR older", "INFO one", "WARN two"],
            vec![Vec::new(); 3],
        );
        shown.above = 1;
        assert!(shown.style(0, "INFO one").is_empty());
        assert_eq!(shown.style(-1, "ERROR older")[0].1.color, Some(gpui::red()));
        assert!(shown.style(-2, "nothing").is_empty());
    }
}
