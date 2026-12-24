//! Dev builds only: input made inside this process, for checking what a
//! screenshot cannot. Nothing here moves the real pointer or sends an OS event.

use gpui::{
    AnyWindowHandle, App, IntoElement, KeyUpEvent, Keystroke, Modifiers, MouseButton,
    MouseDownEvent, MouseMoveEvent, MouseUpEvent, Pixels, PlatformInput, Point, ScrollDelta,
    ScrollEvent, Styled as _, TouchPhase, canvas, point, px,
};
use serde_json::Value;
use std::cell::RefCell;
use std::collections::HashMap;

thread_local! {
    /// Where the marked controls were last drawn, by name.
    static MARKS: RefCell<HashMap<String, Point<Pixels>>> = RefCell::default();
}

/// An invisible layer that records where its parent is drawn, so a check can
/// click a control without knowing the font's metrics. The parent is relative.
pub(crate) fn mark(name: String) -> impl IntoElement {
    canvas(
        |_, _, _| (),
        move |bounds, _, _, _| {
            MARKS.with(|marks| marks.borrow_mut().insert(name.clone(), bounds.center()));
        },
    )
    .absolute()
    .top_0()
    .left_0()
    .size_full()
}

/// The middle of the control marked `name`, in window points.
pub(crate) fn marked(name: &str) -> Option<(f32, f32)> {
    MARKS.with(|marks| {
        marks
            .borrow()
            .get(name)
            .map(|at| (f32::from(at.x), f32::from(at.y)))
    })
}

/// Steps a drag takes between its ends.
const DRAG_STEPS: u16 = 8;

/// The events for `{"kind":"click","x":10,"y":20}`; also `move`, `drag` (with
/// `to_x`, `to_y`) and `wheel` (with `dy`, and `cmd` for a modified wheel).
fn events(args: &Value) -> Result<Vec<PlatformInput>, String> {
    let number = |key: &str| args.get(key).and_then(Value::as_f64).map(|n| n as f32);
    let at = |x: &str, y: &str| -> Result<Point<Pixels>, String> {
        match (number(x), number(y)) {
            (Some(x), Some(y)) => Ok(point(px(x), px(y))),
            _ => Err(format!("{x} and {y} are required")),
        }
    };
    let from = at("x", "y")?;
    let modifiers = Modifiers {
        platform: args.get("cmd").and_then(Value::as_bool).unwrap_or(false),
        ..Default::default()
    };
    let moved = |position, pressed_button| {
        PlatformInput::MouseMove(MouseMoveEvent {
            position,
            pressed_button,
            modifiers,
        })
    };
    let down = PlatformInput::MouseDown(MouseDownEvent {
        button: MouseButton::Left,
        position: from,
        modifiers,
        click_count: 1,
        first_mouse: false,
    });
    let up = |position| {
        PlatformInput::MouseUp(MouseUpEvent {
            button: MouseButton::Left,
            position,
            modifiers,
            click_count: 1,
        })
    };
    Ok(match args.get("kind").and_then(Value::as_str) {
        Some("move") => vec![moved(from, None)],
        Some("click") => vec![moved(from, None), down, up(from)],
        Some("drag") => {
            let to = at("to_x", "to_y")?;
            let mut events = vec![moved(from, None), down];
            for step in 1..=DRAG_STEPS {
                let share = f32::from(step) / f32::from(DRAG_STEPS);
                let position = from + (to - from) * share;
                events.push(moved(position, Some(MouseButton::Left)));
            }
            events.push(up(to));
            events
        }
        Some("wheel") => vec![
            moved(from, None),
            PlatformInput::Scroll(ScrollEvent {
                position: from,
                delta: ScrollDelta::Pixels(point(
                    px(0.),
                    px(number("dy").ok_or("dy is required")?),
                )),
                modifiers,
                touch_phase: TouchPhase::Moved,
                source: Default::default(),
            }),
        ],
        _ => return Err("kind is move, click, drag, or wheel".into()),
    })
}

/// Sends the events to `handle`, drawing a frame before each so it lands on
/// what the one before changed.
pub(crate) fn mouse(handle: AnyWindowHandle, args: &Value, cx: &mut App) -> Result<(), String> {
    let events = events(args)?;
    // Deferred: the command runs inside the view the events will reach.
    cx.defer(move |cx| {
        let _ = handle.update(cx, |_, window, cx| {
            for event in events {
                window.draw(cx).clear(cx);
                window.dispatch_event(event, cx);
            }
        });
    });
    Ok(())
}

/// Presses a key such as `tab`, `down`, `enter`, `escape` or `cmd-k` in `handle`.
pub(crate) fn key(handle: AnyWindowHandle, key: &str, cx: &mut App) -> Result<(), String> {
    let stroke = Keystroke::parse(Box::leak(key.to_owned().into_boxed_str()))
        .map_err(|error| error.to_string())?;
    // Deferred: the command runs inside the view the key will reach.
    cx.defer(move |cx| {
        let _ = handle.update(cx, |_, window, cx| {
            window.draw(cx).clear(cx);
            window.dispatch_keystroke(stroke.clone(), cx);
            // A focused button clicks when the key comes back up.
            window.draw(cx).clear(cx);
            window.dispatch_event(PlatformInput::KeyUp(KeyUpEvent { keystroke: stroke }), cx);
        });
    });
    Ok(())
}
