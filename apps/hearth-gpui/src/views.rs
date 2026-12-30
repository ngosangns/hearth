//! Hearth's screens, built from GPUI Kit components. State and commands live in
//! `main.rs`; this file only lays them out.

use gpui::{
    AnyElement, App, AppContext as _, ClipboardItem, Context, Div, ElementId, Entity, IntoElement,
    ParentElement as _, Render, SharedString, Stateful, Styled as _, Window, canvas, div,
    prelude::*, px,
};
use gpui_kit::assets::IconName;
use gpui_kit::component::alert::Alert;
use gpui_kit::component::button::{Button, ButtonVariant, ButtonVariants as _};
use gpui_kit::component::clipboard::Clipboard;
use gpui_kit::component::command::{Command, CommandGroup, CommandItem, CommandState};
use gpui_kit::component::description_list::DescriptionList;
use gpui_kit::component::dialog::DialogButtonProps;
use gpui_kit::component::empty::{
    Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyMediaVariant, EmptyTitle,
};
use gpui_kit::component::group_box::{GroupBox, GroupBoxVariants as _};
use gpui_kit::component::input::{Input, InputState};
use gpui_kit::component::kbd::Kbd;
use gpui_kit::component::link::Link;
use gpui_kit::component::list::ListItem;
use gpui_kit::component::menu::{ContextMenuExt as _, PopupMenuItem};
use gpui_kit::component::resizable::{h_resizable, resizable_panel};
use gpui_kit::component::scroll::ScrollableElement as _;
use gpui_kit::component::setting::{
    SettingField, SettingGroup, SettingItem, SettingPage, Settings,
};
use gpui_kit::component::sidebar::{Sidebar, SidebarGroup, SidebarMenu, SidebarMenuItem};
use gpui_kit::component::skeleton::Skeleton;
use gpui_kit::component::spinner::Spinner;
use gpui_kit::component::status_bar::StatusBar;
use gpui_kit::component::tab::{Tab, TabBar};
use gpui_kit::component::tag::Tag;
use gpui_kit::component::tooltip::Tooltip;
use gpui_kit::component::{
    ActiveTheme as _, Disableable as _, Icon, Sizable as _, StyledExt as _, WindowExt as _, h_flex,
    v_flex,
};

use crate::{
    Attachment, DaemonDotTone, DialogRequest, HearthWindow, Pane, Pending, Tone, action_blocked,
    attach_date, busy_status, counted, daemon_dot_tone, daemon_tooltip, display_instance_state,
    env_is_secret, env_shown, failed_label, find_workspace, install_pending, instance_marked,
    parent_hint, pending_state_for, row_marked, row_state, same_board, service_shows_stop,
    shared_daemon_pending, shared_summary, state_label, state_tone,
};

/// Window width that holds the sidebar, the board and the log side by side.
/// Narrower, the log takes the board's place until Back.
const TWO_PANES_FROM: f32 = 1100.;
/// Narrowest the board and the log get beside each other.
const PANE_MIN: f32 = 360.;

fn sidebar_width(viewport: f32) -> f32 {
    if viewport < 800. { 200. } else { 240. }
}

/// A sidebar row is one line. A long version is left to the panel when the name
/// alone says which row it is.
fn sidebar_label(name: &str, full: &str, alone: bool) -> String {
    if alone && full.chars().count() > 18 {
        name.to_string()
    } else {
        full.to_string()
    }
}

/// Names a control for the dev socket's `where`. Release builds only wrap it.
fn mark(name: impl Into<String>, control: impl IntoElement) -> Div {
    let wrapper = div().relative().flex_none().child(control);
    #[cfg(feature = "devtools")]
    let wrapper = wrapper.child(crate::devinput::mark(name.into()));
    #[cfg(not(feature = "devtools"))]
    let _ = name.into();
    wrapper
}

fn tag(tone: Tone, cx: &App) -> Tag {
    let tone = match tone {
        Tone::Ok => ns_ui::Tone::Ok,
        Tone::Warn => ns_ui::Tone::Warn,
        Tone::Err => ns_ui::Tone::Err,
        Tone::Info => ns_ui::Tone::Accent,
        Tone::Neutral => ns_ui::Tone::Neutral,
    };
    ns_ui::soft_tag(tone, cx).small()
}

/// The sidebar's state mark. Each state has its own shape, not only a colour.
fn status_icon(tone: Tone, cx: &gpui::App) -> Icon {
    let theme = cx.theme();
    let (name, color) = match tone {
        Tone::Ok => (IconName::CircleCheck, theme.success),
        Tone::Warn => (IconName::TriangleAlert, theme.warning),
        Tone::Err => (IconName::CircleX, theme.danger),
        Tone::Info => (IconName::Info, theme.info),
        Tone::Neutral => (IconName::Circle, theme.muted_foreground),
    };
    Icon::new(name).xsmall().text_color(color)
}

/// A button for a command on a row or a toolbar.
fn action(id: impl Into<ElementId>, icon: IconName, label: impl Into<SharedString>) -> Button {
    Button::new(id).outline().small().icon(icon).label(label)
}

/// The same command as an icon, named by its tooltip.
fn icon_action(id: impl Into<ElementId>, icon: IconName, tip: impl Into<SharedString>) -> Button {
    let tip = tip.into();
    Button::new(id)
        .ghost()
        .small()
        .icon(icon)
        .accessibility_label(tip.clone())
        .tooltip(tip)
}

fn empty(
    icon: IconName,
    title: impl Into<SharedString>,
    description: impl Into<SharedString>,
    action: Option<AnyElement>,
) -> Empty {
    let title: SharedString = title.into();
    let description: SharedString = description.into();
    let empty = Empty::new().header(
        EmptyHeader::new()
            .media(
                EmptyMedia::new()
                    .with_variant(EmptyMediaVariant::Icon)
                    .child(Icon::new(icon)),
            )
            .title(EmptyTitle::new().child(title))
            .description(EmptyDescription::new().child(description)),
    );
    match action {
        Some(action) => empty.content(EmptyContent::new().child(action)),
        None => empty,
    }
}

fn loading(label: impl Into<SharedString>, rows: usize) -> Div {
    let label: SharedString = label.into();
    v_flex()
        .w_full()
        .p_4()
        .gap_3()
        .child(
            h_flex()
                .gap_2()
                .child(Spinner::new().small())
                .child(div().font_semibold().child(label)),
        )
        .children((0..rows).map(|_| Skeleton::new().w_full().h(px(16.))))
}

/// Asks before a command that stops, removes or trusts something.
pub(crate) fn open_confirm(
    request: &DialogRequest,
    window: &mut Window,
    cx: &mut Context<HearthWindow>,
) {
    let this = cx.entity();
    let title = SharedString::from(request.title.clone());
    let message = SharedString::from(request.message.clone());
    let confirm = SharedString::from(request.confirm.clone());
    let variant = if request.destructive {
        ButtonVariant::Danger
    } else {
        ButtonVariant::Primary
    };
    window.open_alert_dialog(cx, move |dialog, _, _| {
        let ok = this.clone();
        let cancel = this.clone();
        let close = this.clone();
        dialog
            .title(title.clone())
            .description(
                div()
                    .id("confirm-message")
                    .max_h(px(200.))
                    .overflow_y_scroll()
                    .child(message.clone()),
            )
            .button_props(
                DialogButtonProps::default()
                    .ok_text(confirm.clone())
                    .ok_variant(variant)
                    .show_cancel(true),
            )
            .on_ok(move |_, _, cx| {
                ok.update(cx, |this, cx| this.accept_dialog(cx));
                true
            })
            .on_cancel(move |_, _, cx| {
                cancel.update(cx, |this, cx| this.dismiss_dialog(cx));
                true
            })
            .on_close(move |_, _, cx| {
                close.update(cx, |this, cx| this.dismiss_dialog(cx));
            })
    });
}

/// Asks for a folder on the other machine. There is no file dialog for it.
pub(crate) fn open_remote_folder(
    this: &mut HearthWindow,
    window: &mut Window,
    cx: &mut Context<HearthWindow>,
) {
    let input = cx.new(|cx| InputState::new(window, cx).placeholder("~/projects/app"));
    let title = SharedString::from(format!("Add Folder{}", this.there()));
    let focus = input.clone();
    let entity = cx.entity();
    window.open_alert_dialog(cx, move |dialog, _, _| {
        let (entity, typed) = (entity.clone(), input.clone());
        dialog
            .title(title.clone())
            .description(
                v_flex()
                    .gap_2()
                    .child("The folder that holds hearth.yaml on that machine.")
                    .child(Input::new(&input)),
            )
            .button_props(
                DialogButtonProps::default()
                    .ok_text("Add")
                    .ok_variant(ButtonVariant::Primary)
                    .show_cancel(true),
            )
            .on_ok(move |_, _, cx| {
                let text = typed.read(cx).value().to_string();
                entity.update(cx, |this, cx| this.add_remote(text, cx));
                true
            })
    });
    window.defer(cx, move |window, cx| {
        focus.update(cx, |input, cx| input.focus(window, cx));
    });
}

/// The command palette: the workspace commands, then each service's.
pub(crate) fn open_palette(
    this: &mut HearthWindow,
    window: &mut Window,
    cx: &mut Context<HearthWindow>,
) {
    let state = cx.new(|cx| CommandState::new(window, cx));
    this.palette = Some(state.clone());
    let mut actions = vec![
        ("act:refresh", "Refresh"),
        ("act:start-all", "Start all services"),
        ("act:stop-all", "Stop all services"),
        ("act:start-daemon", "Start daemon"),
        ("act:stop-daemon", "Stop daemon"),
        ("act:restart-daemon", "Restart daemon"),
        ("act:settings", "Toggle settings"),
        ("act:workspaces", "Show workspaces"),
        ("act:shared", "Show shared services"),
    ]
    .into_iter()
    .map(|(value, label)| (value.to_string(), label.to_string()))
    .collect::<Vec<_>>();
    actions.sort_by(|a, b| a.1.cmp(&b.1));
    let mut services = Vec::new();
    for service in &this.services {
        if this.is_disabled(&service.id) {
            continue;
        }
        let verb = if service_shows_stop(&service.state) {
            "Stop"
        } else {
            "Start"
        };
        for (verb, label) in [
            (verb.to_lowercase(), format!("{verb} {}", service.id)),
            ("restart".into(), format!("Restart {}", service.id)),
            ("log".into(), format!("Show log of {}", service.id)),
        ] {
            services.push((format!("svc:{verb}:{}", service.id), label));
        }
    }
    let groups = std::rc::Rc::new([("Actions", actions), ("Services", services)]);
    let entity = cx.entity();
    let focus = state.clone();
    window.open_dialog(cx, move |dialog, _, _| {
        let run = entity.clone();
        let cancel = entity.clone();
        let closed = entity.clone();
        let picked = groups.clone();
        let command = groups.iter().filter(|(_, rows)| !rows.is_empty()).fold(
            Command::new(&state),
            |command, (heading, rows)| {
                command.group(
                    CommandGroup::new().label(*heading).items(
                        rows.iter()
                            .map(|(_, label)| CommandItem::new().label(label.clone())),
                    ),
                )
            },
        );
        dialog
            .close_button(false)
            .child(
                command
                    .placeholder("Type a command or a service")
                    .aria_label("Commands")
                    .max_h(px(280.))
                    .on_confirm(move |path, window, cx| {
                        let value = picked
                            .get(path.section)
                            .and_then(|(_, rows)| rows.get(path.row))
                            .map(|(value, _)| value.clone());
                        window.close_dialog(cx);
                        run.update(cx, |this, cx| {
                            this.palette_open = false;
                            this.palette = None;
                            if let Some(value) = value {
                                this.run_command(&value, cx);
                            }
                            cx.notify();
                        });
                    })
                    .on_cancel(move |window, cx| {
                        window.close_dialog(cx);
                        cancel.update(cx, |this, _| {
                            this.palette_open = false;
                            this.palette = None;
                        });
                    }),
            )
            .on_close(move |_, _, cx| {
                closed.update(cx, |this, _| {
                    this.palette_open = false;
                    this.palette = None;
                });
            })
    });
    window.defer(cx, move |window, cx| {
        focus.update(cx, |state, cx| state.focus(window, cx));
    });
}

impl Render for HearthWindow {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        #[cfg(feature = "devtools")]
        let _clock = crate::perf::clock();
        self.refresh_caches();
        self.log.theme(cx.theme());
        let viewport = f32::from(window.viewport_size().width);
        let wide = viewport >= TWO_PANES_FROM;
        let side = sidebar_width(viewport);

        let main: AnyElement = if self.settings_open {
            self.settings_page(cx).into_any_element()
        } else if wide {
            h_resizable("board-and-log")
                .child(
                    resizable_panel()
                        .size(px(((viewport - side) * 0.5).max(PANE_MIN)))
                        .size_range(px(PANE_MIN)..px(2000.))
                        .child(self.page(wide, cx)),
                )
                .child(
                    resizable_panel()
                        .size_range(px(PANE_MIN)..px(4000.))
                        .child(self.dock(wide, cx)),
                )
                .into_any_element()
        } else if self.show_log {
            self.dock(wide, cx)
        } else {
            self.page(wide, cx)
        };

        v_flex()
            .size_full()
            .bg(cx.theme().background)
            .text_color(cx.theme().foreground)
            .font_family(cx.theme().font_family.clone())
            .text_sm()
            .children(self.update_banner(cx))
            .children(self.failure_list(cx))
            .child(
                h_flex()
                    .flex_1()
                    .min_h_0()
                    .items_stretch()
                    .child(self.sidebar(side, cx))
                    .child(div().flex_1().min_w_0().min_h_0().child(main)),
            )
            .child(self.status_bar(cx))
    }
}

impl HearthWindow {
    /// An offered release as a bar above the window. Install still asks first.
    fn update_banner(&self, cx: &mut Context<Self>) -> Option<Div> {
        let offer = self.update.as_ref().filter(|offer| offer.available)?;
        if self.update_dismissed {
            return None;
        }
        let installing = self.busy && self.note.contains("Installing update");
        Some(
            h_flex()
                .flex_shrink_0()
                .flex_wrap()
                .gap_2()
                .px_4()
                .py_2()
                .border_b_1()
                .border_color(cx.theme().border)
                .bg(cx.theme().muted)
                .child(Icon::new(IconName::Download).small())
                .child(
                    div()
                        .flex_1()
                        .child(format!("Update {} is available", offer.latest)),
                )
                .child(
                    Button::new("update-install")
                        .primary()
                        .small()
                        .label("Install")
                        .loading(installing)
                        .on_click(cx.listener(|this, _, _, cx| this.request_install_update(cx))),
                )
                .child(
                    Button::new("update-later")
                        .ghost()
                        .small()
                        .label("Later")
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.update_dismissed = true;
                            cx.notify();
                        })),
                ),
        )
    }

    /// Failures sit above the page and push it down, so they hide nothing.
    fn failure_list(&self, cx: &mut Context<Self>) -> Option<Stateful<Div>> {
        if self.failures.is_empty() {
            return None;
        }
        Some(
            div()
                .id("failures")
                .flex_shrink_0()
                .max_h(px(140.))
                .overflow_y_scroll()
                .children(self.failures.iter().enumerate().map(|(index, text)| {
                    Alert::error(("failure", index), text.clone())
                        .banner()
                        .on_close(cx.listener(move |this, _, _, cx| {
                            if index < this.failures.len() {
                                this.failures.remove(index);
                                cx.notify();
                            }
                        }))
                })),
        )
    }

    fn status_bar(&self, cx: &mut Context<Self>) -> StatusBar {
        let status = busy_status(&self.inflight, self.busy);
        let meta = if self.inflight.is_empty() && !self.note.is_empty() {
            self.note.clone()
        } else if self.pane == Pane::Workspaces {
            self.scope_summary()
        } else {
            shared_summary(self.recipes.len(), self.instances.len())
        };
        let working = self.busy || self.board_pending || !self.inflight.is_empty();
        let failed = (self.pane == Pane::Workspaces)
            .then(|| failed_label(&self.board_cache.failed))
            .flatten();
        StatusBar::new()
            .left(
                h_flex()
                    .gap_2()
                    .min_w_0()
                    .when(working, |row| row.child(Spinner::new().xsmall()))
                    .child(div().font_semibold().child(status))
                    .child(
                        div()
                            .min_w_0()
                            .truncate()
                            .text_color(cx.theme().muted_foreground)
                            .child(meta),
                    ),
            )
            .right(
                h_flex()
                    .gap_2()
                    .children(failed.map(|text| {
                        div()
                            .max_w(px(220.))
                            .truncate()
                            .text_color(cx.theme().danger)
                            .child(text)
                    }))
                    .child(Kbd::new(
                        gpui::Keystroke::parse("cmd-k").expect("a valid keystroke"),
                    )),
            )
    }

    fn sidebar(&self, width: f32, cx: &mut Context<Self>) -> impl IntoElement {
        let pane = self.pane;
        let tabs = TabBar::new("pane-tabs")
            .segmented()
            .small()
            .w_full()
            .selected_index(if pane == Pane::Workspaces { 0 } else { 1 })
            .on_click(cx.listener(|this, index: &usize, _, cx| {
                this.set_pane(
                    if *index == 0 {
                        Pane::Workspaces
                    } else {
                        Pane::Shared
                    },
                    cx,
                );
            }))
            .child(Tab::new().flex_1().label("Workspaces"))
            .child(Tab::new().flex_1().label("Shared"));
        let groups = if pane == Pane::Workspaces {
            vec![SidebarGroup::new("Workspaces").child(self.workspace_menu(cx))]
        } else {
            self.shared_menus(cx)
        };
        let settings = self.settings_open;
        let footer = h_flex()
            .w_full()
            .gap_1()
            .child(div().flex_1().when(pane == Pane::Workspaces, |slot| {
                slot.child(
                    Button::new("add-folder")
                        .outline()
                        .small()
                        .icon(IconName::FolderPlus)
                        .label("Add Folder…")
                        .tooltip("Add a workspace folder")
                        .on_click(cx.listener(|this, _, _, cx| this.choose_folder(cx))),
                )
            }))
            .child(
                icon_action("refresh", IconName::RefreshCw, "Refresh").on_click(cx.listener(
                    |this, _, _, cx| {
                        if !this.refresh_locked() {
                            this.reload(cx);
                        }
                    },
                )),
            )
            .child(
                icon_action(
                    "settings",
                    IconName::Settings,
                    if settings {
                        "Hide Settings"
                    } else {
                        "Show Settings"
                    },
                )
                .toggled(settings)
                .on_click(cx.listener(|this, _, _, cx| this.set_settings(!this.settings_open, cx))),
            );
        Sidebar::new("sidebar")
            .collapsible(false)
            .w(px(width))
            .header(
                v_flex()
                    .w_full()
                    .gap_2()
                    .child(self.machines.clone())
                    .child(tabs),
            )
            .children(groups)
            .footer(footer)
    }

    fn workspace_menu(&self, cx: &mut Context<Self>) -> SidebarMenu {
        let names: Vec<String> = self
            .workspaces
            .iter()
            .map(|row| ns_ui::path_name(&row.path))
            .collect();
        let rows = self
            .workspaces
            .iter()
            .enumerate()
            .map(|(index, workspace)| {
                let mut label = names[index].clone();
                // Two folders of one name show which folder each is in.
                if names.iter().filter(|name| **name == label).count() > 1
                    && let Some(parent) = parent_hint(&workspace.path)
                {
                    label = format!("{label} · {}", ns_ui::path_name(&parent));
                }
                let status = self.workspace_status(index);
                let selected = self.selected == Some(index) && !self.settings_open;
                let this = cx.entity();
                let menu = this.clone();
                SidebarMenuItem::new(label)
                    .id(("workspace", index))
                    .icon(IconName::Folder)
                    .active(selected)
                    .suffix(move |_, cx| {
                        let this = this.clone();
                        h_flex()
                            .gap_1()
                            .children(status.as_ref().map(|(tone, text)| {
                                let text = SharedString::from(text.clone());
                                div()
                                    .id(("workspace-status", index))
                                    .child(status_icon(*tone, cx))
                                    .tooltip(move |window, cx| {
                                        Tooltip::new(text.clone()).build(window, cx)
                                    })
                            }))
                            .when(selected, |row| {
                                row.child(mark(
                                    "forget",
                                    icon_action(
                                        ("forget", index),
                                        IconName::Trash,
                                        "Remove from this list. Its services keep running.",
                                    )
                                    .xsmall()
                                    .on_click(
                                        move |_, _, cx| {
                                            cx.stop_propagation();
                                            this.update(cx, |this, cx| this.forget_row(index, cx));
                                        },
                                    ),
                                ))
                            })
                    })
                    .context_menu(move |popup, _, _| {
                        let menu = menu.clone();
                        popup.item(PopupMenuItem::new("Remove from this list").on_click(
                            move |_, _, cx| {
                                menu.update(cx, |this, cx| this.forget_row(index, cx));
                            },
                        ))
                    })
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.settings_open = false;
                        this.select_workspace(index, cx);
                    }))
            });
        let menu = SidebarMenu::new().children(rows);
        if self.workspaces.is_empty() {
            menu.child(SidebarMenuItem::new("No workspaces yet").disable(true))
        } else {
            menu
        }
    }

    fn forget_row(&mut self, index: usize, cx: &mut Context<Self>) {
        self.selected = Some(index);
        self.request_forget(cx);
    }

    fn shared_menus(&self, cx: &mut Context<Self>) -> Vec<SidebarGroup<SidebarMenu>> {
        let none = |text: &'static str| SidebarMenuItem::new(text).disable(true);
        let instances = |rows: &[usize], cx: &mut Context<Self>| {
            rows.iter()
                .map(|&index| {
                    let instance = &self.instances[index];
                    let tone = state_tone(&instance.actual);
                    let label = instance.id.split_once('@').map_or_else(
                        || instance.id.clone(),
                        |(name, _)| {
                            let alone = self.instances.iter().filter(|other| {
                                other
                                    .id
                                    .split_once('@')
                                    .is_some_and(|(other, _)| other == name)
                            });
                            sidebar_label(name, &instance.id, alone.count() == 1)
                        },
                    );
                    SidebarMenuItem::new(label)
                        .id(("instance", index))
                        .icon(IconName::Server)
                        .active(self.shared_pick == Some(index) && !self.settings_open)
                        .suffix(move |_, cx| status_icon(tone, cx))
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.settings_open = false;
                            this.select_shared_instance(index, cx);
                        }))
                })
                .collect::<Vec<_>>()
        };
        let mut in_use = SidebarMenu::new().children(instances(&self.shared_cache.in_use, cx));
        if self.instances.is_empty() {
            in_use = in_use.child(none("No instances"));
        } else if self.shared_cache.in_use.is_empty() {
            in_use = in_use.child(none("None in use"));
        }
        let mut groups = vec![
            SidebarGroup::new(format!("In use ({})", self.shared_cache.in_use.len())).child(in_use),
        ];
        if !self.instances.is_empty() {
            let mut idle = SidebarMenu::new().children(instances(&self.shared_cache.idle, cx));
            if self.shared_cache.idle.is_empty() {
                idle = idle.child(none("All in use"));
            }
            groups.push(
                SidebarGroup::new(format!("Not in use ({})", self.shared_cache.idle.len()))
                    .child(idle),
            );
        }
        let mut catalog = SidebarMenu::new().children(self.recipes.iter().enumerate().map(
            |(index, (name, version))| {
                let alone = self
                    .recipes
                    .iter()
                    .filter(|(other, _)| other == name)
                    .count()
                    == 1;
                SidebarMenuItem::new(sidebar_label(name, &format!("{name} {version}"), alone))
                    .id(("recipe", index))
                    .icon(IconName::Package)
                    .active(self.recipe_pick == Some(index) && !self.settings_open)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.settings_open = false;
                        this.select_shared_recipe(index, cx);
                    }))
            },
        ));
        if self.recipes.is_empty() {
            catalog = catalog.child(none(if self.catalog_error.is_some() {
                "No catalog"
            } else {
                "Catalog is empty"
            }));
        }
        groups.push(SidebarGroup::new(format!("Catalog ({})", self.recipes.len())).child(catalog));
        groups
    }

    /// The column title. Shared is machine-wide, so it never shows a workspace path.
    pub(crate) fn page_title(&self) -> String {
        if self.pane == Pane::Shared {
            "Shared".into()
        } else {
            self.root()
                .map(|path| self.shown_path(&path))
                .unwrap_or_else(|| "Hearth".into())
        }
    }

    /// The board of the workspace, or the shared service selected.
    fn page(&mut self, wide: bool, cx: &mut Context<Self>) -> AnyElement {
        let title = self.page_title();
        let (toolbar, body) = if self.pane == Pane::Workspaces {
            let toolbar =
                (!self.board_pending && self.current().is_some()).then(|| self.board_toolbar(cx));
            (toolbar, self.board_body(cx))
        } else {
            (Some(self.shared_toolbar(cx)), self.shared_body(wide, cx))
        };
        let log_button = (!wide && self.pane == Pane::Workspaces && self.service_id().is_some())
            .then(|| {
                icon_action("show-log", IconName::PanelRight, "Show log").on_click(cx.listener(
                    |this, _, _, cx| {
                        this.show_log = true;
                        cx.notify();
                    },
                ))
            });
        v_flex()
            .size_full()
            .relative()
            .child(ns_ui::width_probe("board"))
            .child(
                v_flex()
                    .flex_shrink_0()
                    .gap_2()
                    .px_4()
                    .py_3()
                    .border_b_1()
                    .border_color(cx.theme().border)
                    .child(
                        h_flex()
                            .items_start()
                            .gap_2()
                            .child(
                                div()
                                    .flex_1()
                                    .min_w_0()
                                    .text_base()
                                    .font_semibold()
                                    .child(title),
                            )
                            .children(log_button),
                    )
                    .children(toolbar),
            )
            .child(
                div().flex_1().min_h_0().child(
                    v_flex()
                        .size_full()
                        .overflow_y_scrollbar()
                        .child(div().w_full().p_2().child(body)),
                ),
            )
            .into_any_element()
    }

    fn daemon_status(&self, up: bool, working: bool, tip: String, cx: &App) -> Stateful<Div> {
        let (tone, word) = match daemon_dot_tone(up, working) {
            DaemonDotTone::Running => (Tone::Ok, "Running"),
            DaemonDotTone::Stopped => (Tone::Err, "Stopped"),
            DaemonDotTone::Working => (Tone::Warn, "Working"),
        };
        let tip = SharedString::from(tip);
        div()
            .id("daemon-status")
            .child(tag(tone, cx).child(word))
            .tooltip(move |window, cx| Tooltip::new(tip.clone()).build(window, cx))
    }

    fn board_toolbar(&mut self, cx: &mut Context<Self>) -> Div {
        let root = self.root();
        // The newest daemon command, when one is in flight. Its label is the
        // status tooltip. An empty label still counts as working.
        let working = self
            .inflight
            .iter()
            .rev()
            .find(|job| same_board(job, false, root.as_deref()) && job.daemon)
            .map(|job| job.label.clone());
        let bulk_locked = self.workspace_bulk_locked();
        let tip = daemon_tooltip(
            self.daemon_up,
            working.as_deref(),
            self.port,
            &self.daemon_note,
        );
        let daemon = h_flex()
            .flex_wrap()
            .gap_2()
            .child(self.daemon_status(self.daemon_up, working.is_some(), tip, cx))
            .child(if self.daemon_up {
                action("stop-daemon", IconName::Square, "Stop")
                    .tooltip("Stop the daemon and its services")
                    .disabled(bulk_locked)
                    .on_click(cx.listener(|this, _, _, cx| this.request_stop_daemon(cx)))
            } else {
                action("start-daemon", IconName::Play, "Start")
                    .tooltip("Start the daemon")
                    .disabled(bulk_locked)
                    .on_click(cx.listener(|this, _, _, cx| this.request_trust(cx)))
            })
            .child(mark(
                "restart-daemon",
                action("restart-daemon", IconName::RotateCw, "Restart")
                    .tooltip("Restart the daemon. Services keep running.")
                    .disabled(bulk_locked)
                    .on_click(cx.listener(|this, _, _, cx| this.request_restart_daemon(cx))),
            ));
        let services = h_flex()
            .flex_wrap()
            .gap_2()
            .child(
                action("start-all", IconName::Play, "Start all")
                    .disabled(bulk_locked)
                    .on_click(cx.listener(|this, _, _, cx| this.request_all("start", cx))),
            )
            .child(
                action("stop-all", IconName::Square, "Stop all")
                    .disabled(bulk_locked)
                    .on_click(cx.listener(|this, _, _, cx| this.request_all("stop", cx))),
            );
        let group = |caption: &'static str, controls: Div, cx: &Context<Self>| {
            v_flex()
                .gap_1()
                .child(
                    div()
                        .text_xs()
                        .text_color(cx.theme().muted_foreground)
                        .child(caption),
                )
                .child(controls)
        };
        h_flex()
            .flex_wrap()
            .items_start()
            .gap_x_6()
            .gap_y_2()
            .child(group("Daemon", daemon, cx))
            .child(group("Services", services, cx))
    }

    fn board_body(&mut self, cx: &mut Context<Self>) -> Div {
        if self.board_pending {
            let name = self
                .root()
                .map(|path| ns_ui::path_name(&path))
                .unwrap_or_else(|| "workspace".into());
            return loading(format!("Loading workspace {name}…"), 5);
        }
        if self.current().is_none() {
            return div().child(empty(
                IconName::FolderPlus,
                "No workspace open",
                "Add a folder with a hearth.yaml to see its services.",
                Some(
                    action("empty-add-folder", IconName::FolderPlus, "Add Folder…")
                        .on_click(cx.listener(|this, _, _, cx| this.choose_folder(cx)))
                        .into_any_element(),
                ),
            ));
        }
        let root = self.root();
        let mut body = v_flex().w_full().gap_1();
        for (section_index, section) in self.board_cache.sections.iter().enumerate() {
            let folded = self.collapsed.contains(section.title.as_str());
            body = body.child(self.group_header(section_index, section, folded, cx));
            if folded {
                continue;
            }
            for &index in &section.indexes {
                body = body.child(self.service_row(index, root.as_deref(), cx));
            }
        }
        let working = self
            .inflight
            .iter()
            .any(|job| same_board(job, false, root.as_deref()) && job.daemon);
        if self.services.is_empty() && !self.busy {
            // Catalog rows still list while the daemon is down. This hint is
            // only for a list that has nothing to show.
            let detail = if !self.daemon_up && !working {
                "Start the daemon to run services."
            } else {
                "Define services in hearth.yaml, then refresh."
            };
            body = body.child(empty(
                IconName::Server,
                "No services in this workspace",
                detail,
                None,
            ));
        } else if self.hide_disabled
            && !self.services.is_empty()
            && self.board_cache.counts.ready
                + self.board_cache.counts.stopped
                + self.board_cache.counts.failed
                == 0
        {
            body = body.child(empty(
                IconName::EyeOff,
                "Every service is disabled",
                "Turn off Hide disabled in Settings to list them.",
                None,
            ));
        }
        body
    }

    fn group_header(
        &self,
        section_index: usize,
        section: &crate::ServiceGroup,
        folded: bool,
        cx: &mut Context<Self>,
    ) -> Div {
        let root = self.root();
        let title = section.title.clone();
        let mut targets = vec![title.as_str()];
        targets.extend(
            section
                .indexes
                .iter()
                .filter_map(|index| self.services.get(*index))
                .map(|service| service.id.as_str()),
        );
        let locked = action_blocked(&self.inflight, &targets, false, root.as_deref());
        let pending = self
            .inflight
            .iter()
            .rev()
            .find(|job| {
                same_board(job, false, root.as_deref()) && !job.daemon && job.target == title
            })
            .map(|job| pending_state_for(job.verb));
        let chevron = if folded {
            IconName::ChevronRight
        } else {
            IconName::ChevronDown
        };
        let toggle = || {
            let fold = title.clone();
            move |this: &mut Self, _: &gpui::ClickEvent, _: &mut Window, cx: &mut Context<Self>| {
                if !this.collapsed.remove(&fold) {
                    this.collapsed.insert(fold.clone());
                }
                cx.notify();
            }
        };
        let count = section.indexes.len();
        // Only the title wraps: the count stays beside it on the first line.
        let name = h_flex()
            .flex_1()
            .min_w_0()
            .items_center()
            .gap_1()
            .child(
                Button::new(("fold", section_index))
                    .ghost()
                    .xsmall()
                    .icon(chevron)
                    .accessibility_label(format!("{title}, {}", counted(count, "service")))
                    .aria_expanded(!folded)
                    .on_click(cx.listener(toggle())),
            )
            .child(
                div()
                    .id(("group-title", section_index))
                    .min_w_0()
                    .font_medium()
                    .child(title.clone())
                    .on_click(cx.listener(toggle())),
            )
            .child(Tag::secondary().small().child(count.to_string()))
            .children(pending.map(|state| tag(Tone::Warn, cx).child(state)));
        // The group's commands keep one place, however long its name is.
        let mut actions = h_flex().flex_none().gap_1();
        if section.actions {
            for (verb, icon, label) in [
                ("start", IconName::Play, "Start all in"),
                ("stop", IconName::Square, "Stop all in"),
                ("restart", IconName::RotateCw, "Restart all in"),
            ] {
                let name = title.clone();
                actions = actions.child(
                    icon_action(
                        SharedString::from(format!("group-{verb}-{section_index}")),
                        icon,
                        format!("{label} {title}"),
                    )
                    .disabled(locked)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.request_group(verb, name.clone(), cx);
                    })),
                );
            }
        }
        h_flex().w_full().gap_2().mt_2().child(name).child(actions)
    }

    fn service_row(&self, index: usize, root: Option<&str>, cx: &mut Context<Self>) -> Div {
        let service = &self.services[index];
        let id = service.id.clone();
        let disabled = self.board_cache.disabled.contains(&id);
        let shown = row_state(&service.state, &id, &self.inflight, root);
        let marked = row_marked(&id, &self.inflight, root);
        let locked = action_blocked(&self.inflight, &[&id], false, root);
        let selected = self.selected_service == Some(index);
        let stops = service_shows_stop(&service.state);
        let external = service.state == "externally-owned";

        // Disabled rows have no lifecycle buttons. The others show Start or
        // Stop, then Restart. Externally owned ports use Start as Reclaim.
        let mut actions = h_flex().flex_none().gap_1().w(px(64.)).justify_end();
        if !disabled {
            let (verb, icon, name) = if stops {
                ("stop", IconName::Square, "Stop")
            } else if external {
                ("start", IconName::Play, "Reclaim")
            } else {
                ("start", IconName::Play, "Start")
            };
            for (verb, icon, name) in [
                (verb, icon, name),
                ("restart", IconName::RotateCw, "Restart"),
            ] {
                let target = id.clone();
                let slot = if verb == "restart" { "restart" } else { "run" };
                actions = actions.child(mark(
                    format!("service-{slot}:{id}"),
                    icon_action(
                        SharedString::from(format!("service-{verb}-{index}")),
                        icon,
                        format!("{name} {id}"),
                    )
                    .disabled(locked)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        cx.stop_propagation();
                        this.selected_service = Some(index);
                        this.request_service(verb, target.clone(), cx);
                    })),
                ));
            }
        }
        let state = if disabled {
            Tag::secondary().small().child("disabled")
        } else {
            tag(state_tone(shown), cx).child(state_label(shown).to_string())
        };
        let line = h_flex()
            .w_full()
            .flex_wrap()
            .gap_2()
            .child(
                div()
                    .flex_1()
                    .min_w(px(150.))
                    .text_sm()
                    .when(disabled, |name| {
                        name.text_color(cx.theme().muted_foreground)
                    })
                    .child(mark(format!("row:{id}"), div().child(id.clone()))),
            )
            .child(
                h_flex()
                    .flex_none()
                    .gap_2()
                    .child(
                        div()
                            .w(px(16.))
                            .flex_none()
                            .when(marked, |slot| slot.child(Spinner::new().xsmall())),
                    )
                    .child(h_flex().w(px(84.)).child(state))
                    .child(actions),
            );
        let item = ListItem::new(("service", index))
            .selected(selected)
            .child(line)
            .on_click(cx.listener(move |this, _, _, cx| {
                this.selected_service = Some(index);
                this.open_log(cx);
                this.show_log = true;
                cx.notify();
            }));

        let mut row = v_flex().w_full().child(item);
        if let Some(urls) = self.board_cache.urls_by_service.get(&id) {
            for &url_index in urls {
                let url = &self.urls[url_index];
                let target = url.url.clone();
                let remote = self.machine.is_some();
                let tip = SharedString::from(if remote {
                    format!("Copy this address. It works{}.", self.there())
                } else {
                    format!("Open {}", url.url)
                });
                row = row.child(
                    h_flex()
                        .w_full()
                        .flex_wrap()
                        .gap_2()
                        .pl_6()
                        .pr_3()
                        .text_xs()
                        .when(!url.label.is_empty(), |line| {
                            line.child(
                                div()
                                    .text_color(cx.theme().muted_foreground)
                                    .child(url.label.clone()),
                            )
                        })
                        .child(
                            div()
                                .id(("url-tip", url_index))
                                .max_w_full()
                                .tooltip(move |window, cx| {
                                    Tooltip::new(tip.clone()).build(window, cx)
                                })
                                .child(
                                    Link::new(("url", url_index))
                                        .when(!url.visible, |link| {
                                            link.text_color(cx.theme().muted_foreground)
                                        })
                                        .child(url.url.clone())
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.selected_service = Some(index);
                                            this.open_log(cx);
                                            // `localhost` there is not this Mac.
                                            if remote {
                                                cx.write_to_clipboard(ClipboardItem::new_string(
                                                    target.clone(),
                                                ));
                                                this.message("Copied the address.", cx);
                                            } else {
                                                ns_ui::open_url(&target);
                                            }
                                        })),
                                ),
                        ),
                );
            }
        }
        let this = cx.entity();
        let name = id.clone();
        div()
            .w_full()
            .child(row.context_menu(move |mut menu, _, _| {
                let entry = |label: &'static str, verb: &'static str| {
                    let this = this.clone();
                    let target = name.clone();
                    PopupMenuItem::new(label).on_click(move |_, _, cx| {
                        this.update(cx, |this, cx| this.act_on_service(verb, &target, cx));
                    })
                };
                if !disabled {
                    menu = menu
                        .item(if stops {
                            entry("Stop", "stop")
                        } else if external {
                            entry("Reclaim and start", "start")
                        } else {
                            entry("Start", "start")
                        })
                        .item(entry("Restart", "restart"))
                        .separator();
                }
                let copy = name.clone();
                menu.item(entry("Show log", "log"))
                    .item(PopupMenuItem::new("Copy name").on_click(move |_, _, cx| {
                        cx.write_to_clipboard(ClipboardItem::new_string(copy.clone()));
                    }))
            }))
    }

    /// The log of the selected service or instance, or why there is none.
    fn dock(&mut self, wide: bool, cx: &mut Context<Self>) -> AnyElement {
        let root = self.root();
        let flight = self.inflight.iter().rev().find(|job| {
            if self.pane == Pane::Workspaces {
                same_board(job, false, root.as_deref())
            } else {
                job.shared
            }
        });
        let has_log = if self.pane == Pane::Workspaces {
            !self.board_pending && self.selected_service.is_some()
        } else {
            self.log_shared && !self.log_service.is_empty()
        };
        let content: AnyElement = if self.pane == Pane::Workspaces && self.board_pending {
            loading("Loading workspace…", 5).into_any_element()
        } else if has_log {
            return self.log_pane(wide, cx).into_any_element();
        } else if let Some(flight) = flight {
            loading(flight.label.clone(), 0).into_any_element()
        } else {
            let message = if self.pane == Pane::Workspaces {
                "Select a service to show its log."
            } else if self.recipe_pick.is_some() {
                "A recipe has no log. Select an instance."
            } else {
                "Select an instance to show its log."
            };
            empty(IconName::ScrollText, "Log", message, None).into_any_element()
        };
        v_flex()
            .size_full()
            .when(!wide, |dock| dock.child(self.back_bar(cx)))
            .child(content)
            .into_any_element()
    }

    fn back_bar(&self, cx: &mut Context<Self>) -> Div {
        h_flex()
            .px_2()
            .py_1()
            .child(
                action("log-back", IconName::ArrowLeft, "Back").on_click(cx.listener(
                    |this, _, _, cx| {
                        this.show_log = false;
                        cx.notify();
                    },
                )),
            )
    }

    fn log_pane(&self, wide: bool, cx: &mut Context<Self>) -> Div {
        let name = if self.log_shared {
            self.log_service.clone()
        } else {
            self.service_id()
                .unwrap_or_else(|| "Select a service".into())
        };
        let following = self.log.view.read(cx).is_following() || self.log.is_empty();
        let border = cx.theme().border;
        let header = h_flex()
            .flex_shrink_0()
            .gap_2()
            .px_3()
            .py_2()
            .border_b_1()
            .border_color(border)
            .when(!wide, |header| {
                header.child(
                    icon_action("log-back", IconName::ArrowLeft, "Back").on_click(cx.listener(
                        |this, _, _, cx| {
                            this.show_log = false;
                            cx.notify();
                        },
                    )),
                )
            })
            .child(div().font_semibold().child("Log"))
            .child(
                div()
                    .flex_1()
                    .min_w_0()
                    .text_color(cx.theme().link)
                    .child(name),
            )
            .when(self.log_loading && !self.log.is_empty(), |header| {
                header
                    .child(Spinner::new().xsmall())
                    .child(div().text_xs().child("Loading earlier…"))
            })
            .child(
                action("log-copy", IconName::Copy, "Copy")
                    .tooltip("Copy the selection, or the whole log")
                    .on_click(cx.listener(|this, _, _, cx| this.copy_log(cx))),
            );
        let body: AnyElement = if !self.log.is_empty() {
            div()
                .size_full()
                .px_1()
                .child(self.log.view.clone())
                .into_any_element()
        } else if self.log_loading {
            loading("Reading the log…", 8).into_any_element()
        } else {
            empty(
                IconName::ScrollText,
                "No log yet",
                "It fills once the service writes a line.",
                None,
            )
            .into_any_element()
        };
        let bottom = self.log_bottom.clone();
        let mut pane = v_flex()
            .size_full()
            .child(header)
            // An absent log is what the empty state below already says.
            .children(
                self.log_error
                    .as_ref()
                    .filter(|error| !(self.log.is_empty() && *error == "No log yet."))
                    .map(|error| {
                        Alert::error("log-error", format!("Could not read the log: {error}"))
                            .banner()
                    }),
            )
            .child(
                div()
                    .flex_1()
                    .min_h_0()
                    .relative()
                    .child(
                        canvas(
                            |_, _, _| (),
                            move |bounds, _, _, _| bottom.set(f32::from(bounds.bottom())),
                        )
                        .absolute()
                        .size_full(),
                    )
                    .child(body),
            );
        // The jump control has its own band, so it never covers a line.
        if !following {
            pane = pane.child(
                h_flex()
                    .flex_shrink_0()
                    .flex_wrap()
                    .justify_between()
                    .gap_2()
                    .px_3()
                    .py_1()
                    .border_t_1()
                    .border_color(border)
                    .child(
                        div()
                            .text_xs()
                            .text_color(cx.theme().muted_foreground)
                            .child("Scrolled back in the log"),
                    )
                    .child(mark(
                        "log-latest",
                        action("log-latest", IconName::ArrowDownToLine, "Jump to latest").on_click(
                            cx.listener(|this, _, _, cx| {
                                this.log.view.update(cx, |view, cx| view.follow(cx));
                                cx.notify();
                            }),
                        ),
                    )),
            );
        }
        pane
    }

    /// Status of smp, plus Refresh. Start is only there while the daemon is down.
    fn shared_toolbar(&mut self, cx: &mut Context<Self>) -> Div {
        let pending = shared_daemon_pending(&self.inflight);
        let tip = if pending {
            "Shared daemon working…"
        } else if self.smp_up {
            "Shared daemon running"
        } else {
            "Shared daemon not running"
        };
        let mut row = h_flex()
            .flex_wrap()
            .gap_2()
            .child(div().text_xs().child("Shared daemon"))
            .child(self.daemon_status(self.smp_up, pending, tip.to_string(), cx));
        if !self.smp_up {
            row = row.child(
                action("shared-ensure", IconName::Play, "Start")
                    .tooltip(
                        "Run hearth shared ensure. Instances start when a workspace needs them.",
                    )
                    .disabled(self.shared_board_locked())
                    .on_click(cx.listener(|this, _, _, cx| this.ensure_shared(cx))),
            );
        }
        row.child(
            action("shared-refresh", IconName::RefreshCw, "Refresh")
                .tooltip("Read the shared registry and the local catalog again.")
                .disabled(self.dialog_open() || self.busy)
                .on_click(cx.listener(|this, _, _, cx| {
                    if this.dialog_open() || this.busy {
                        return;
                    }
                    this.load_shared(cx);
                })),
        )
    }

    /// The sidebar selection. The lists stay in the sidebar, and pending work
    /// stays on the instance or recipe it belongs to.
    fn shared_body(&mut self, wide: bool, cx: &mut Context<Self>) -> Div {
        if let Some(index) = self
            .shared_pick
            .filter(|index| *index < self.instances.len())
        {
            return self.instance_panel(index, wide, cx);
        }
        if let Some(index) = self.recipe_pick.filter(|index| *index < self.recipes.len()) {
            return self.recipe_panel(index, cx);
        }
        if let Some(error) = self.catalog_error.clone() {
            return div().child(empty(
                IconName::TriangleAlert,
                "Catalog unavailable",
                format!("{error}. `hearth shared catalog init` creates an empty one."),
                None,
            ));
        }
        let (title, detail) = if self.instances.is_empty() && self.recipes.is_empty() {
            (
                "No shared services yet",
                "Recipes live in the local catalog. A workspace uses one by adding a shared: entry to its hearth.yaml.",
            )
        } else {
            (
                "Select an instance or a recipe",
                "Instances are installed copies. Recipes are versions in the local catalog.",
            )
        };
        div().child(empty(IconName::Server, title, detail, None))
    }

    /// The selected instance: name, state, actions, then who uses it.
    fn instance_panel(&mut self, index: usize, wide: bool, cx: &mut Context<Self>) -> Div {
        let instance = &self.instances[index];
        let text = &self.shared_cache.rows[index];
        let id = instance.id.clone();
        let locked = action_blocked(&self.inflight, &[&id], true, None);
        let marked = instance_marked(&id, &self.inflight);
        let state = display_instance_state(&instance.actual, &id, &self.inflight, self.smp_up);
        let up = matches!(
            instance.actual.as_str(),
            "ready" | "running" | "running-unready"
        );
        let force = !instance.attachments.is_empty();
        let facts = text.facts.clone();
        let error = text.error.clone();

        type Ask = (IconName, &'static str, String, String, bool, Pending);
        let run: Ask = if up {
            (
                IconName::Square,
                "Stop",
                text.stop_tip.clone(),
                text.stop_message.clone(),
                true,
                Pending::StopShared(id.clone()),
            )
        } else {
            (
                IconName::Play,
                "Start",
                text.start_tip.clone(),
                "This can start the shared daemon, then start the instance.".into(),
                false,
                Pending::StartShared(id.clone()),
            )
        };
        let asks = [
            run,
            (
                IconName::RotateCw,
                "Restart",
                text.restart_tip.clone(),
                text.restart_message.clone(),
                false,
                Pending::RestartShared(id.clone()),
            ),
            (
                IconName::Trash,
                "Remove",
                text.remove_tip.clone(),
                text.remove_message.clone(),
                true,
                Pending::RemoveShared {
                    id: id.clone(),
                    force,
                },
            ),
        ];
        let mut actions = h_flex().flex_wrap().gap_2();
        for (number, (icon, verb, tip, message, destructive, pending)) in
            asks.into_iter().enumerate()
        {
            let id = id.clone();
            let ask = std::rc::Rc::new((message, pending));
            let button = action(("instance-action", number), icon, verb)
                .tooltip(tip)
                .disabled(locked)
                .on_click(cx.listener(move |this, _, _, cx| {
                    this.shared_pick = Some(index);
                    if this.shared_target_locked(&id) {
                        return;
                    }
                    this.ask_for(
                        &format!("{verb} {id}?"),
                        &ask.0,
                        verb,
                        destructive,
                        ask.1.clone(),
                        cx,
                    );
                }));
            actions = actions.child(button);
        }
        if !wide && self.log_shared {
            actions = actions.child(
                action("instance-log", IconName::PanelRight, "Show log").on_click(cx.listener(
                    |this, _, _, cx| {
                        this.show_log = true;
                        cx.notify();
                    },
                )),
            );
        }

        let attachments = self.instances[index].attachments.clone();
        let mut used_by = v_flex()
            .w_full()
            .gap_2()
            .child(div().font_semibold().child("Used by"));
        if attachments.is_empty() {
            used_by = used_by.child(
                div()
                    .text_color(cx.theme().muted_foreground)
                    .child("No workspace uses this instance."),
            );
        }
        for (number, attachment) in attachments.iter().enumerate() {
            used_by = used_by.child(self.attachment(number, attachment, cx));
        }
        v_flex()
            .w_full()
            .gap_3()
            .p_2()
            .child(
                h_flex()
                    .flex_wrap()
                    .gap_2()
                    .child(div().text_base().font_semibold().child(id))
                    .child(tag(state_tone(&state), cx).child(state.clone()))
                    .when(marked, |row| row.child(Spinner::new().xsmall())),
            )
            .child(DescriptionList::new().columns(1).item("Details", facts, 1))
            .children(error.map(|error| Alert::error("instance-error", error)))
            .child(actions)
            .child(used_by)
    }

    fn attachment(
        &self,
        number: usize,
        attachment: &Attachment,
        cx: &mut Context<Self>,
    ) -> GroupBox {
        let from_path = ns_ui::path_name(&attachment.root);
        let name = if from_path.is_empty() {
            attachment.project_id.clone()
        } else {
            from_path
        };
        let muted = cx.theme().muted_foreground;
        let mono = cx.theme().mono_font_family.clone();
        let date = attach_date(&attachment.attached_at).to_string();
        let root = attachment.root.clone();
        let known = find_workspace(&self.workspaces, &attachment.root).is_some();
        let copy = |id: ElementId, value: String, label: String, cx: &mut Context<Self>| {
            let this = cx.entity();
            Clipboard::new(id)
                .value(value)
                .tooltip(label.clone())
                .accessibility_label(label)
                .on_copied(move |_, _, cx| {
                    this.update(cx, |this, cx| this.message("Copied", cx));
                })
        };
        let mut block = v_flex()
            .w_full()
            .gap_1()
            .child(
                div()
                    .w_full()
                    .text_xs()
                    .text_color(muted)
                    .child(self.shown_path(&attachment.root)),
            )
            .child(
                h_flex()
                    .flex_wrap()
                    .justify_between()
                    .gap_2()
                    .child(div().text_xs().text_color(muted).child(if date.is_empty() {
                        String::new()
                    } else {
                        format!("attached {date}")
                    }))
                    .when(known, |row| {
                        row.child(
                            action(
                                ("show-workspace", number),
                                IconName::Folder,
                                "Show workspace",
                            )
                            .tooltip("Show this workspace in Hearth")
                            .on_click(cx.listener(
                                move |this, _, _, cx| {
                                    this.show_attached_workspace(&root, cx);
                                },
                            )),
                        )
                    }),
            );
        let line = |shown: String, button: Clipboard| {
            h_flex()
                .w_full()
                .items_start()
                .gap_2()
                .child(
                    div()
                        .flex_1()
                        .min_w_0()
                        .text_xs()
                        .font_family(mono.clone())
                        .child(shown),
                )
                .child(button)
        };
        if let Some(url) = attachment.url.clone() {
            let button = copy(
                SharedString::from(format!("copy-url-{number}")).into(),
                url.clone(),
                "Copy connection URL".into(),
                cx,
            );
            block = block.child(line(url, button));
        }
        for (position, (key, value)) in attachment.env.iter().enumerate() {
            let shown = env_shown(key, value);
            let label = if env_is_secret(key) {
                format!("Copy {key}. It is hidden here; this copies the real value.")
            } else {
                format!("Copy {key}")
            };
            let button = copy(
                SharedString::from(format!("copy-env-{number}-{position}")).into(),
                value.clone(),
                label,
                cx,
            );
            block = block.child(line(shown, button));
        }
        if let Some(error) = attachment.error.clone() {
            block = block.child(Alert::error(("attachment-error", number), error));
        }
        GroupBox::new().fill().title(name).child(block)
    }

    /// The selected catalog version: install it, or copy the hearth.yaml lines.
    fn recipe_panel(&mut self, index: usize, cx: &mut Context<Self>) -> Div {
        let Some((name, entry)) = self.shared_cache.recipe_groups.iter().find_map(|group| {
            group
                .versions
                .iter()
                .find(|row| row.index == index)
                .map(|row| (group.name.clone(), row))
        }) else {
            return div().child(empty(
                IconName::Package,
                "Recipe is not in the catalog",
                "Refresh the shared list.",
                None,
            ));
        };
        let id = entry.id.clone();
        let version = entry.version.clone();
        let installed = entry.installed;
        let pending = install_pending(&id, &self.inflight);
        let locked = action_blocked(&self.inflight, &[&id], true, None);
        let install_id = id.clone();
        let copy_entry = entry.copy_entry.clone();
        let copy_tip = entry.copy_tip.clone();
        let install_tip = entry.install_tip.clone();
        let label = if installed { "Reinstall" } else { "Install" };
        let actions = h_flex()
            .flex_wrap()
            .gap_2()
            .child(
                action("recipe-install", IconName::Download, label)
                    .tooltip(install_tip)
                    .disabled(locked)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        if this.shared_target_locked(&install_id) {
                            return;
                        }
                        let id = install_id.clone();
                        this.ask_for(
                            &format!("Install {id}?"),
                            "This can start the shared daemon, then install the recipe.",
                            "Install",
                            false,
                            Pending::InstallShared(id),
                            cx,
                        );
                    })),
            )
            .child(
                action("recipe-copy", IconName::Copy, "Copy entry")
                    .tooltip(copy_tip)
                    .disabled(locked)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        cx.write_to_clipboard(ClipboardItem::new_string(copy_entry.clone()));
                        this.message("Copied", cx);
                    })),
            );
        v_flex()
            .w_full()
            .gap_3()
            .p_2()
            .child(
                h_flex()
                    .flex_wrap()
                    .gap_2()
                    .child(div().text_base().font_semibold().child(name))
                    .child(Tag::secondary().small().child(version))
                    .child(
                        tag(if installed { Tone::Ok } else { Tone::Neutral }, cx).child(
                            if installed {
                                "Installed"
                            } else {
                                "Not installed"
                            },
                        ),
                    )
                    .when(pending, |row| row.child(Spinner::new().xsmall())),
            )
            .child(actions)
            .child(div().text_color(cx.theme().muted_foreground).child(
                "A workspace uses this version when its hearth.yaml has the copied shared: entry.",
            ))
    }

    fn settings_page(&self, cx: &mut Context<Self>) -> Div {
        let entity: Entity<Self> = cx.entity();
        let switch = |on: bool, set: fn(&mut Self, bool, &mut Context<Self>)| {
            let entity = entity.clone();
            SettingField::switch(
                move |_| on,
                move |value, cx| entity.update(cx, |this, cx| set(this, value, cx)),
            )
        };
        let description: SharedString = if self.busy && self.inflight.is_empty() {
            if self.note.contains("Installing update") {
                "Installing update…".into()
            } else {
                "Checking for updates…".into()
            }
        } else if let Some(offer) = &self.update {
            offer.text.clone().into()
        } else {
            "Check whether hearth is already up to date.".into()
        };
        let available = self.update.as_ref().is_some_and(|offer| offer.available);
        let busy = self.busy;
        let update = entity.clone();
        let updates = SettingGroup::new().title("Updates").item(
            SettingItem::new(
                "hearth",
                SettingField::render(move |_, _, _| {
                    let update = update.clone();
                    let (label, primary) = if available {
                        ("Install update", true)
                    } else {
                        ("Check for updates", false)
                    };
                    Button::new("update")
                        .outline()
                        .small()
                        .icon(IconName::Download)
                        .label(label)
                        .loading(busy)
                        .when(primary, |button| button.primary())
                        .on_click(move |_, _, cx| {
                            update.update(cx, |this, cx| {
                                if available {
                                    this.request_install_update(cx);
                                } else {
                                    this.check_update(cx);
                                }
                            });
                        })
                }),
            )
            .description(description),
        );
        let view = SettingGroup::new()
            .title("View")
            .item(
                SettingItem::new(
                    "Hide disabled",
                    switch(self.hide_disabled, Self::set_hide_disabled),
                )
                .description("Leave out services the catalog disables."),
            )
            .item(
                SettingItem::new("Light appearance", switch(self.light, Self::set_light))
                    .description("Use the light theme instead of the dark one."),
            );
        v_flex()
            .size_full()
            .child(
                h_flex()
                    .flex_shrink_0()
                    .gap_2()
                    .px_4()
                    .py_2()
                    .border_b_1()
                    .border_color(cx.theme().border)
                    .child(
                        icon_action("settings-back", IconName::ArrowLeft, "Close settings")
                            .on_click(cx.listener(|this, _, _, cx| this.set_settings(false, cx))),
                    )
                    .child(div().font_semibold().child("Settings")),
            )
            .child(
                div().flex_1().min_h_0().child(
                    Settings::new("settings")
                        .searchable(false)
                        .sidebar_width(px(130.))
                        .page(SettingPage::new("General").group(updates).group(view)),
                ),
            )
    }

    /// The Dev socket's sample update offer.
    #[cfg(feature = "devtools")]
    pub(crate) fn sample_update(&mut self) {
        self.update = Some(crate::parse_update(
            r#"{"current":"0.0.1","latest":"0.0.2","updateAvailable":true}"#,
        ));
        self.update_dismissed = false;
    }
}
