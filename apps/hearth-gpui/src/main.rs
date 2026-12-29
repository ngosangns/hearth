//! Hearth's window. The Go CLI stays the engine: this entity reads status, urls,
//! logs, the workspace file, and the shared registry, and sends lifecycle
//! commands only after the matching confirmation.

#[cfg(test)]
mod bench;
mod catalog;
#[cfg(feature = "devtools")]
mod devinput;
mod levels;
mod logbuf;
mod logpane;
#[cfg(feature = "devtools")]
mod perf;
#[cfg(test)]
mod screen_tests;
mod store;
mod views;

use std::collections::{HashMap, HashSet, VecDeque};
use std::io::{BufRead, BufReader, Read as _};
use std::path::{Path, PathBuf};
use std::process::{Child, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc;
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::Duration;

use catalog::{
    Catalog, CatalogStamps, ServiceGroup, expand, offline_ids, service_groups_hiding,
    should_reload_catalog, touches_shared, visible_groups,
};
use gpui::{
    AnyWindowHandle, ClipboardItem, Context, Entity, SharedString, Subscription, Window, prelude::*,
};
use gpui_kit::component::WindowExt as _;
use gpui_kit::component::command::CommandState;
use gpui_kit::component::notification::Notification;
use logbuf::{LogFetch, LogPage};
use logpane::LogPane;
use ns_ui::{Machine, on_machine};
use serde::Deserialize;
use serde_json::Value;
use store::Workspace;

#[derive(Clone, Copy, PartialEq, Eq)]
enum Pane {
    Workspaces,
    Shared,
}

#[derive(Clone)]
enum Pending {
    Trust,
    StopDaemon,
    RestartDaemon,
    Forget,
    Reclaim(String),
    StopServices(Vec<String>),
    RestartServices(Vec<String>),
    InstallShared(String),
    StartShared(String),
    StopShared(String),
    RestartShared(String),
    RemoveShared {
        id: String,
        force: bool,
    },
    InstallUpdate,
    /// The Dev socket's sample confirmation. It does nothing.
    #[cfg(feature = "devtools")]
    Sample,
}

impl Pending {
    /// Whether the action is for the workspace that was open when it was asked.
    fn is_for_workspace(&self) -> bool {
        matches!(
            self,
            Pending::Trust
                | Pending::StopDaemon
                | Pending::RestartDaemon
                | Pending::Forget
                | Pending::Reclaim(_)
                | Pending::StopServices(_)
                | Pending::RestartServices(_)
        )
    }
}

/// The row to show after the list was read again: the same workspace wherever
/// it is now, or the first one when another window removed it.
fn reselect(selected: Option<usize>, chosen: Option<&str>, rows: &[Workspace]) -> Option<usize> {
    let index = match chosen {
        Some(id) => rows.iter().position(|row| row.id == id).unwrap_or(0),
        None => selected?,
    };
    (!rows.is_empty()).then_some(if index < rows.len() { index } else { 0 })
}

/// One confirmation. It carries the action that runs when the confirm button is chosen.
struct DialogRequest {
    destructive: bool,
    title: String,
    message: String,
    confirm: String,
    pending: Pending,
    /// The workspace that was open when this was asked.
    root: Option<String>,
}

struct Report {
    ok: bool,
    text: String,
}

/// One lifecycle command still waiting for the status read that follows it.
struct InFlight {
    id: u64,
    label: String,
    verb: &'static str,
    /// Service id, group name, "all services", or "daemon".
    target: String,
    /// Rows that show the pending state. Empty when the command does not change those rows yet.
    ids: Vec<String>,
    daemon: bool,
    /// Folder the command was sent to. Shared commands record it too.
    root: Option<String>,
    /// Reload generation that drops this mark. Empty while the command is still running.
    clear_after: Option<u64>,
    /// Shared registry, not the workspace board.
    shared: bool,
}

#[derive(Clone)]
struct Service {
    id: String,
    state: String,
}

#[derive(Clone)]
struct UrlRow {
    service: String,
    label: String,
    url: String,
    visible: bool,
}

/// One workspace attached to an instance, with the connection it was given.
#[derive(Clone, Debug, PartialEq, Eq)]
struct Attachment {
    project_id: String,
    root: String,
    attached_at: String,
    url: Option<String>,
    env: Vec<(String, String)>,
    error: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
struct Instance {
    id: String,
    port: Option<u64>,
    extra_ports: Vec<u64>,
    /// Labels for `extra_ports`, from the recipe snapshot or the catalog.
    extra_labels: Vec<String>,
    install: String,
    install_error: Option<String>,
    actual: String,
    /// Attached workspaces, sorted by root.
    attachments: Vec<Attachment>,
}

/// `hearth shared list` grouped into one row per service name.
#[derive(Clone, Debug, PartialEq, Eq)]
struct RecipeGroup {
    name: String,
    versions: Vec<String>,
}

#[derive(Clone)]
struct Board {
    services: Vec<Service>,
    urls: Vec<UrlRow>,
    catalog: Catalog,
    daemon_up: bool,
    port: Option<u64>,
    daemon_note: String,
    note: String,
    stamp: Option<u64>,
    /// Where this workspace's daemon keeps its logs.
    runtime: PathBuf,
}

/// Derived board data the workspace render path reads every frame: service
/// sections, per-service URL indexes, and the status aggregates. Rebuilt only
/// when the board inputs (services, urls, catalog, hide disabled) move.
#[derive(Default)]
struct BoardCache {
    sections: Vec<ServiceGroup>,
    /// Indexes into `urls` per service id, in board order.
    urls_by_service: HashMap<String, Vec<usize>>,
    /// Catalog-disabled ids, for O(1) row checks.
    disabled: HashSet<String>,
    counts: Counts,
    /// Ids of the failed services the board lists, `hide_disabled` applied.
    failed: Vec<String>,
}

impl BoardCache {
    fn refresh(
        services: &[Service],
        urls: &[UrlRow],
        catalog: &Catalog,
        hide_disabled: bool,
    ) -> Self {
        let ids: Vec<String> = services.iter().map(|service| service.id.clone()).collect();
        let groups = if hide_disabled {
            visible_groups(&catalog.groups, &catalog.disabled)
        } else {
            catalog.groups.clone()
        };
        let sections = service_groups_hiding(
            &ids,
            &groups,
            if hide_disabled {
                &catalog.disabled
            } else {
                &[]
            },
        );
        let mut urls_by_service: HashMap<String, Vec<usize>> = HashMap::new();
        for (index, url) in urls.iter().enumerate() {
            urls_by_service
                .entry(url.service.clone())
                .or_default()
                .push(index);
        }
        let disabled: HashSet<String> = catalog.disabled.iter().cloned().collect();
        let counts = count_services(services, &catalog.disabled, hide_disabled);
        let failed = services
            .iter()
            .filter(|service| matches!(service.state.as_str(), "failed" | "crashed"))
            .filter(|service| !(hide_disabled && disabled.contains(&service.id)))
            .map(|service| service.id.clone())
            .collect();
        BoardCache {
            sections,
            urls_by_service,
            disabled,
            counts,
            failed,
        }
    }
}

/// Instance strings that depend only on the registry row, preformatted once
/// per shared load instead of per frame.
#[derive(Default)]
struct InstanceRowText {
    stop_tip: String,
    start_tip: String,
    restart_tip: String,
    remove_tip: String,
    stop_message: String,
    remove_message: String,
    restart_message: String,
    facts: String,
    error: Option<String>,
}

/// One installable recipe version with everything its row shows.
#[derive(Default)]
struct RecipeVersionRow {
    version: String,
    /// Index into `recipes`.
    index: usize,
    /// `name@version`.
    id: String,
    installed: bool,
    copy_entry: String,
    copy_tip: String,
    install_tip: String,
}

/// One service name in the shared catalog and its version rows.
struct RecipeGroupCache {
    name: String,
    versions: Vec<RecipeVersionRow>,
}

/// Derived shared-pane data, rebuilt only when the shared registry moves.
#[derive(Default)]
struct SharedCache {
    in_use: Vec<usize>,
    idle: Vec<usize>,
    recipe_groups: Vec<RecipeGroupCache>,
    rows: Vec<InstanceRowText>,
}

impl SharedCache {
    fn refresh(recipes: &[(String, String)], instances: &[Instance]) -> Self {
        let mut in_use = Vec::new();
        let mut idle = Vec::new();
        for (index, instance) in instances.iter().enumerate() {
            if instance.attachments.is_empty() {
                idle.push(index);
            } else {
                in_use.push(index);
            }
        }
        let installed: HashSet<String> = instances.iter().map(|item| item.id.clone()).collect();
        let mut groups: Vec<RecipeGroupCache> = Vec::new();
        for group in group_recipes(recipes) {
            let mut rows = Vec::with_capacity(group.versions.len());
            for version in &group.versions {
                let Some(index) = recipe_index(recipes, &group.name, version) else {
                    continue;
                };
                let id = format!("{}@{version}", group.name);
                let installed_row = installed.contains(&id);
                rows.push(RecipeVersionRow {
                    version: version.clone(),
                    index,
                    installed: installed_row,
                    copy_entry: hearth_yaml_entry(&group.name, version),
                    copy_tip: format!("Copy a hearth.yaml entry for {id}."),
                    install_tip: if installed_row {
                        format!(
                            "Reinstall {id}. This replaces the installed copy. This can start the shared daemon."
                        )
                    } else {
                        format!("Install {id}. This can start the shared daemon, then install the recipe.")
                    },
                    id,
                });
            }
            groups.push(RecipeGroupCache {
                name: group.name,
                versions: rows,
            });
        }
        let rows = instances
            .iter()
            .map(|instance| {
                let count = instance.attachments.len();
                let ports = port_line(instance.port, &instance.extra_ports, &instance.extra_labels);
                let mut facts = workspace_count(count);
                if !ports.is_empty() {
                    facts = format!("{ports} · {facts}");
                }
                if show_install(&instance.install) {
                    facts = format!("{facts} · {}", instance.install);
                }
                InstanceRowText {
                    stop_tip: stop_tip(&instance.id, count),
                    start_tip: start_tip(&instance.id),
                    restart_tip: restart_tip(&instance.id, count),
                    remove_tip: remove_tip(&instance.id, count),
                    stop_message: stop_confirm(instance),
                    remove_message: remove_confirm(instance),
                    restart_message: format!(
                        "The instance stops, then starts. {}",
                        loss_sentence(count, " until it is back.")
                    ),
                    facts,
                    error: instance.install_error.clone(),
                }
            })
            .collect();
        SharedCache {
            in_use,
            idle,
            recipe_groups: groups,
            rows,
        }
    }
}

enum LogKind {
    Tail,
    Earlier { origin: u64, end: u64 },
    Refresh { origin: u64, end: u64 },
}

struct HearthWindow {
    file: std::path::PathBuf,
    workspaces: Vec<Workspace>,
    selected: Option<usize>,
    services: Vec<Service>,
    selected_service: Option<usize>,
    urls: Vec<UrlRow>,
    catalog: Catalog,
    daemon_up: bool,
    port: Option<u64>,
    daemon_note: String,
    /// The machine this window works on, for its whole life. None is this Mac.
    machine: Option<Machine>,
    machines: Entity<ns_ui::MachinePicker>,
    /// Where the open workspace's daemon keeps its logs, as its board said.
    runtime: PathBuf,
    pane: Pane,
    recipes: Vec<(String, String)>,
    instances: Vec<Instance>,
    /// `hearth shared status` succeeded, so the shared daemon is running.
    smp_up: bool,
    /// Why the local catalog could not be read, shown in place of its recipes.
    catalog_error: Option<String>,
    shared_pick: Option<usize>,
    recipe_pick: Option<usize>,
    draft: String,
    /// The loaded log, shared with the list closure instead of cloned per frame.
    log: LogPane,
    /// Lower edge of the log as drawn, for the dev socket.
    log_bottom: std::rc::Rc<std::cell::Cell<f32>>,
    /// The last failed log read, shown in the pane until a read works.
    log_error: Option<String>,
    log_origin: u64,
    log_end: u64,
    log_has_more: bool,
    log_loading: bool,
    log_service: String,
    /// The runtime directory the open log came from. A workspace service and a
    /// shared instance keep their logs under different roots.
    log_dir: PathBuf,
    /// The open log belongs to a shared instance, not a workspace service.
    log_shared: bool,
    log_epoch: u64,
    log_watch: u64,
    log_refreshing: bool,
    status_dirty: bool,
    /// One `hearth events --follow` child per listed workspace root, so every
    /// row stays live without being selected.
    watchers: HashMap<String, DaemonWatch>,
    /// Watch generation per root. A dispatcher task exits once its root's id
    /// moved, so a removed-and-re-added folder never runs two dispatchers.
    watch_ids: HashMap<String, u64>,
    next_watch: u64,
    /// Last-read board per root. Sidebar dots read it; selecting a workspace
    /// paints it before the authoritative read returns.
    boards: HashMap<String, Board>,
    /// Roots with a background `load_board` in flight.
    board_loading: HashSet<String>,
    /// Invalidation that arrived while a root's read was in flight.
    board_dirty: HashSet<String>,
    catalog_stamps: CatalogStamps,
    pending: Option<Pending>,
    pending_root: Option<String>,
    /// Confirmations waiting behind the one on screen.
    dialogs: VecDeque<DialogRequest>,
    /// The confirmation on screen.
    dialog: Option<DialogRequest>,
    /// Failures. Each stays above the page until it is closed.
    failures: Vec<String>,
    window: AnyWindowHandle,
    palette_open: bool,
    /// The command palette's state while its dialog is open.
    palette: Option<Entity<CommandState>>,
    update_dismissed: bool,
    _keys: Subscription,
    _log: [Subscription; 2],
    note: String,
    update: Option<ns_ui::UpdateReport>,
    busy: bool,
    /// The selected workspace changed and its board has not arrived. The old
    /// services, daemon badge, and actions stay off screen until then.
    board_pending: bool,
    /// Start, stop, and restart commands that have not yet been replaced by a
    /// fresh status read. Several can run at once, on different targets.
    inflight: Vec<InFlight>,
    next_job: u64,
    generation: u64,
    /// `load_shared` generation. A workspace refresh must not drop a shared read.
    shared_generation: u64,
    /// Hide catalog-disabled service rows, and a group whose services are all disabled.
    hide_disabled: bool,
    settings_open: bool,
    light: bool,
    /// A window too narrow for two panes shows the log instead of the page.
    show_log: bool,
    /// Service groups the user folded away. Held for the session only.
    collapsed: HashSet<String>,
    /// Derived board data for the workspace render path. Rebuilt only when the
    /// board inputs (services, urls, catalog, hide disabled) move.
    board_cache: BoardCache,
    board_cache_dirty: bool,
    /// Derived shared-pane data. Rebuilt only when the shared registry moves.
    shared_cache: SharedCache,
    shared_cache_dirty: bool,
}

impl HearthWindow {
    fn new(window: &mut Window, cx: &mut Context<Self>) -> Self {
        Self::new_on(None, window, cx)
    }

    fn new_on(machine: Option<Machine>, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let this = cx.weak_entity();
        let picker = ns_ui::MachinePicker::new(REMOTE, machine.clone(), window, {
            move |machine, window, cx| {
                if this.update(cx, Self::may_leave).unwrap_or(false) {
                    open_machine(machine, window, cx);
                }
            }
        });
        let light = read_flag(LIGHT_KEY);
        if light {
            ns_ui::set_light(true);
            ns_ui::apply_kit_theme(true, cx);
        }
        let log = LogPane::new(window, cx);
        let log_events = [
            cx.observe(&log.view, |_, _, cx| cx.notify()),
            cx.subscribe(
                &log.view,
                |this: &mut Self, _, _: &ns_ui::NeedsEarlier, cx| this.load_earlier(cx),
            ),
        ];
        let file = store::file_for(machine.as_ref());
        let (workspaces, load_error) = match store::load(&file) {
            Ok(rows) => (rows, None),
            Err(error) => (Vec::new(), Some(error)),
        };
        let selected = if workspaces.is_empty() { None } else { Some(0) };
        let mut view = Self {
            file,
            workspaces,
            selected,
            services: Vec::new(),
            selected_service: None,
            urls: Vec::new(),
            catalog: Catalog::default(),
            daemon_up: false,
            port: None,
            daemon_note: String::new(),
            machine,
            machines: cx.new(|_| picker),
            runtime: PathBuf::new(),
            pane: Pane::Workspaces,
            recipes: Vec::new(),
            instances: Vec::new(),
            smp_up: false,
            catalog_error: None,
            shared_pick: None,
            recipe_pick: None,
            draft: String::new(),
            log,
            log_bottom: Default::default(),
            log_error: None,
            log_origin: 0,
            log_end: 0,
            log_has_more: false,
            log_loading: false,
            log_service: String::new(),
            log_dir: PathBuf::new(),
            log_shared: false,
            log_epoch: 0,
            log_watch: 0,
            log_refreshing: false,
            status_dirty: false,
            watchers: HashMap::new(),
            watch_ids: HashMap::new(),
            next_watch: 1,
            boards: HashMap::new(),
            board_loading: HashSet::new(),
            board_dirty: HashSet::new(),
            catalog_stamps: CatalogStamps::default(),
            pending: None,
            pending_root: None,
            dialogs: VecDeque::new(),
            dialog: None,
            failures: Vec::new(),
            window: window.window_handle(),
            palette_open: false,
            palette: None,
            update_dismissed: false,
            _keys: cx.observe_keystrokes(|this, event, _, cx| {
                let keys = &event.keystroke;
                if keys.modifiers == gpui::Modifiers::command() && keys.key == "k" {
                    this.toggle_palette(cx);
                }
            }),
            _log: log_events,
            note: "Select a workspace.".into(),
            update: None,
            busy: false,
            board_pending: selected.is_some(),
            inflight: Vec::new(),
            next_job: 1,
            generation: 0,
            shared_generation: 0,
            hide_disabled: read_flag(HIDE_DISABLED_KEY),
            settings_open: false,
            light,
            show_log: false,
            collapsed: HashSet::new(),
            board_cache: BoardCache::default(),
            board_cache_dirty: true,
            shared_cache: SharedCache::default(),
            shared_cache_dirty: true,
        };
        if let Some(error) = load_error {
            // An empty list with no word would look like everything was forgotten.
            view.warning(error, cx);
        }
        // Reload after this constructor returns. A board that finishes while
        // the window is still being inserted cannot apply, and `busy` stays set.
        if view.selected.is_some() {
            let this = cx.entity().downgrade();
            cx.defer(move |cx| {
                this.update(cx, |this, cx| this.reload(cx)).ok();
            });
        }
        // The event stream is the daemon's invalidation signal. Service rows
        // remain authoritative through `status --json`; logs still use their
        // own file cursor watcher. Every listed workspace gets a watcher, not
        // just the selected one.
        view.sync_watches(cx);
        view.import_workspaces(cx);
        view
    }

    /// Another machine may open unless a command is still running: its result
    /// would have nowhere to go.
    fn may_leave(&mut self, cx: &mut Context<Self>) -> bool {
        if self.inflight.is_empty() {
            return true;
        }
        let running = summarise_jobs(&self.inflight);
        self.warning(format!("Wait for this first: {running}"), cx);
        false
    }

    /// Lists the folders Hearth already knows on the other machine.
    fn import_workspaces(&mut self, cx: &mut Context<Self>) {
        let Some(machine) = self.machine.clone() else {
            return;
        };
        let file = self.file.clone();
        self.busy = true;
        self.note = format!("Reading the workspaces on {machine}");
        cx.spawn(async move |this, cx| {
            let read = cx
                .background_spawn(async move {
                    let args = ["workspaces", "list", "--json"];
                    let listed = hearth(Some(&machine), None, &args);
                    if !listed.ok {
                        return Err(failure_message(&listed.stdout, &listed.text()));
                    }
                    store::import(&file, &parse_workspaces(&listed.stdout))
                })
                .await;
            this.update(cx, |this, cx| {
                this.busy = false;
                this.note.clear();
                match read {
                    Ok(rows) => {
                        this.workspaces = rows;
                        if this.selected.is_none() && !this.workspaces.is_empty() {
                            this.selected = Some(0);
                            this.board_pending = true;
                        }
                        this.reload(cx);
                    }
                    Err(error) => this.warning(error, cx),
                }
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    /// The path as shown. `~` is this Mac's home, so another machine's stays whole.
    fn shown_path(&self, path: &str) -> String {
        if self.machine.is_some() {
            path.to_string()
        } else {
            ns_ui::display_path(path)
        }
    }

    /// `" on box"` in a confirmation, or nothing for this Mac.
    fn there(&self) -> String {
        on_machine(self.machine.as_ref())
    }

    fn root(&self) -> Option<String> {
        self.selected
            .and_then(|index| self.workspaces.get(index))
            .map(|row| row.path.clone())
    }

    fn current(&self) -> Option<&Workspace> {
        self.selected.and_then(|index| self.workspaces.get(index))
    }

    /// Rebuild the derived caches whose inputs moved. A plain repaint finds
    /// both flags clear and does no work here.
    fn refresh_caches(&mut self) {
        if self.board_cache_dirty {
            self.board_cache = BoardCache::refresh(
                &self.services,
                &self.urls,
                &self.catalog,
                self.hide_disabled,
            );
            self.board_cache_dirty = false;
        }
        if self.shared_cache_dirty {
            self.shared_cache = SharedCache::refresh(&self.recipes, &self.instances);
            self.shared_cache_dirty = false;
        }
    }

    /// Status-bar text for the workspace on screen: its name and the counts of
    /// the rows listed, so the numbers match what the board shows.
    fn scope_summary(&self) -> String {
        let name = self
            .root()
            .map(|path| ns_ui::path_name(&path))
            .unwrap_or_default();
        scope_text(&name, &self.board_cache.counts)
    }

    /// Runs `f` with the window, after the current update. Most callers reach
    /// here from a background read, which has no window of its own.
    fn in_window(
        &self,
        cx: &mut Context<Self>,
        f: impl FnOnce(&mut Self, &mut Window, &mut Context<Self>) + 'static,
    ) {
        let handle = self.window;
        let this = cx.weak_entity();
        cx.defer(move |cx| {
            let _ = handle.update(cx, |_, window, cx| {
                let _ = this.update(cx, |this, cx| f(this, window, cx));
            });
        });
    }

    /// A passing result: a toast that leaves by itself.
    fn message(&mut self, text: impl Into<SharedString>, cx: &mut Context<Self>) {
        let note = Notification::success(text.into());
        self.in_window(cx, move |_, window, cx| window.push_notification(note, cx));
    }

    /// A failure stays above the page until the user closes it.
    fn warning(&mut self, text: impl Into<String>, cx: &mut Context<Self>) {
        let text = text.into();
        let text = text.trim();
        if !text.is_empty() && !self.failures.iter().any(|item| item == text) {
            self.failures.push(text.to_string());
        }
        cx.notify();
    }

    /// Opens the next waiting confirmation. One at a time.
    fn open_next_dialog(&mut self, cx: &mut Context<Self>) {
        self.in_window(cx, |this, window, cx| {
            if this.dialog.is_some() {
                return;
            }
            this.dialog = this.dialogs.pop_front();
            if let Some(request) = &this.dialog {
                views::open_confirm(request, window, cx);
            }
            cx.notify();
        });
    }

    fn dismiss_dialog(&mut self, cx: &mut Context<Self>) {
        if self.dialog.take().is_some() {
            self.open_next_dialog(cx);
            cx.notify();
        }
    }

    fn accept_dialog(&mut self, cx: &mut Context<Self>) {
        if let Some(request) = self.dialog.take() {
            self.pending = Some(request.pending);
            self.pending_root = request.root;
            self.open_next_dialog(cx);
        }
        self.confirm(cx);
        cx.notify();
    }

    fn reload(&mut self, cx: &mut Context<Self>) {
        self.reload_after(None, cx);
    }

    /// `finished` is the lifecycle command this read follows. That mark stays up
    /// until this read, or a newer one, paints. A read started for another reason
    /// passes `None` and leaves commands that are still running marked.
    fn reload_after(&mut self, finished: Option<u64>, cx: &mut Context<Self>) {
        let chosen = self.current().map(|row| row.id.clone());
        self.workspaces = store::load(&self.file).unwrap_or_else(|error| {
            self.warning(error, cx);
            self.workspaces.clone()
        });
        self.selected = reselect(self.selected, chosen.as_deref(), &self.workspaces);
        if chosen.is_some() && chosen.as_ref() != self.current().map(|row| &row.id) {
            self.clear_board();
            self.selected_service = None;
            self.clear_log(cx);
            self.board_pending = self.root().is_some();
        }
        self.sync_watches(cx);
        if self.pane == Pane::Shared {
            self.load_shared(cx);
        }
        let Some(path) = self.root() else {
            self.clear_board();
            self.board_pending = false;
            self.inflight.retain(|job| job.shared);
            self.busy = false;
            self.note = "Select a workspace.".into();
            cx.notify();
            return;
        };
        self.generation += 1;
        let generation = self.generation;
        if let Some(id) = finished
            && let Some(job) = self
                .inflight
                .iter_mut()
                .find(|job| job.id == id && !job.shared)
        {
            job.clear_after = Some(generation);
        }
        let previous_stamp = self.catalog_stamps.previous(&path);
        let root_key = path.clone();
        let machine = self.machine.clone();
        self.busy = true;
        // Keep "Starting shop…" on screen until this read replaces those rows.
        // Another group's mark stays put.
        if !board_has_job(&self.inflight, false, Some(path.as_str())) {
            self.note = format!("Reading {path}");
        }
        cx.notify();
        cx.spawn(async move |this, cx| {
            let board = cx
                .background_spawn(async move {
                    let machine = machine.as_ref();
                    let mut board = load_board(machine, &path);
                    if board.daemon_up && should_reload_catalog(previous_stamp, board.stamp) {
                        let reloaded = hearth(machine, Some(&path), &["manager", "reload"]);
                        board = load_board(machine, &path);
                        if !reloaded.ok && board.note.is_empty() {
                            board.note = reloaded.text();
                        }
                    }
                    board
                })
                .await;
            this.update(cx, |this, cx| {
                // A newer switch owns the pending flag. This result is stale.
                if this.generation != generation {
                    return;
                }
                this.catalog_stamps.record(&root_key, board.stamp);
                let note = board.note.clone();
                this.boards.insert(root_key.clone(), board.clone());
                this.apply_board(board);
                // Drop marks whose command already finished. A command that is
                // still running keeps its row.
                clear_applied(&mut this.inflight, generation, false);
                if this
                    .selected_service
                    .is_some_and(|index| index >= this.services.len())
                {
                    this.selected_service = None;
                    this.clear_log(cx);
                } else if this.selected_service.is_some() {
                    this.refresh_log(cx);
                }
                if this.status_dirty && this.pane == Pane::Workspaces {
                    this.status_dirty = false;
                    this.reload(cx);
                }
                if !note.trim().is_empty() {
                    this.warning(note.clone(), cx);
                }
                self_note(this, note);
                this.busy = false;
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    fn load_shared(&mut self, cx: &mut Context<Self>) {
        self.load_shared_after(None, cx);
    }

    fn load_shared_after(&mut self, finished: Option<u64>, cx: &mut Context<Self>) {
        self.shared_generation = self.shared_generation.wrapping_add(1);
        let generation = self.shared_generation;
        if let Some(id) = finished
            && let Some(job) = self
                .inflight
                .iter_mut()
                .find(|job| job.id == id && job.shared)
        {
            job.clear_after = Some(generation);
        }
        self.busy = true;
        cx.notify();
        let machine = self.machine.clone();
        cx.spawn(async move |this, cx| {
            let loaded = cx
                .background_spawn(async move { load_shared_board(machine.as_ref()) })
                .await;
            this.update(cx, |this, cx| {
                // A newer shared read owns the board. This result is stale.
                if this.shared_generation != generation {
                    return;
                }
                // The registry order can change. Keep the selection on the same
                // instance and recipe, not on a shifting index.
                let picked_instance = this
                    .shared_pick
                    .and_then(|index| this.instances.get(index))
                    .map(|item| item.id.clone());
                let picked_recipe = this
                    .recipe_pick
                    .and_then(|index| this.recipes.get(index))
                    .cloned();
                this.recipes = loaded.recipes;
                this.instances = loaded.instances;
                this.shared_cache_dirty = true;
                this.smp_up = loaded.smp_up;
                this.catalog_error = loaded.catalog_error;
                this.shared_pick = picked_instance
                    .and_then(|id| this.instances.iter().position(|item| item.id == id));
                this.recipe_pick = picked_recipe.and_then(|(name, version)| {
                    this.recipes
                        .iter()
                        .position(|item| item.0 == name && item.1 == version)
                });
                clear_applied(&mut this.inflight, generation, true);
                this.busy = false;
                this.note = shared_summary(this.recipes.len(), this.instances.len());
                if this.log_shared {
                    let still_there = this
                        .shared_pick
                        .and_then(|index| this.instances.get(index))
                        .is_some_and(|instance| instance.id == this.log_service);
                    if still_there {
                        this.refresh_log(cx);
                    } else {
                        this.clear_log(cx);
                    }
                }
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    /// Switching panes swaps the dock: the workspace pane shows the selected
    /// service's log, the shared pane the selected instance's. The two logs come
    /// from different runtime directories, so the open one is dropped.
    fn set_pane(&mut self, pane: Pane, cx: &mut Context<Self>) {
        if self.pane == pane {
            return;
        }
        self.pane = pane;
        // The status bar describes the pane on screen, not a stale message.
        self.note.clear();
        self.clear_log(cx);
        self.show_log = false;
        match pane {
            Pane::Workspaces => {
                self.sync_watches(cx);
                // Events that arrived while the shared pane was open were
                // recorded, not applied. Catch up once.
                if self.status_dirty {
                    self.status_dirty = false;
                    self.reload(cx);
                }
                if self.selected_service.is_some() {
                    self.open_log(cx);
                }
            }
            Pane::Shared => {
                self.load_shared(cx);
                if self.shared_pick.is_some() {
                    self.open_shared_log(cx);
                }
            }
        }
        cx.notify();
    }

    fn select_workspace(&mut self, index: usize, cx: &mut Context<Self>) {
        if self.dialog_open() {
            return;
        }
        let previous = self.root();
        self.pane = Pane::Workspaces;
        self.selected = Some(index);
        self.selected_service = None;
        self.clear_log(cx);
        self.show_log = false;
        // The same row is a refresh. A different folder must not keep the old
        // board, but its cached one paints immediately; the reload below
        // replaces it with authoritative state.
        if workspace_root_changed(previous.as_deref(), self.root().as_deref()) {
            self.status_dirty = false;
            match self.root().and_then(|root| self.boards.get(&root)).cloned() {
                Some(board) => self.apply_board(board),
                None => {
                    self.clear_board();
                    self.board_pending = true;
                }
            }
        }
        self.reload(cx);
    }

    /// Hide the previous workspace. `catalog_stamps` keeps one stamp per root,
    /// so switching folders never compares one folder's `hearth.yaml` mtime
    /// with another's and only a real edit to this folder reloads its daemon.
    fn clear_board(&mut self) {
        self.services.clear();
        self.urls.clear();
        self.catalog = Catalog::default();
        self.board_cache_dirty = true;
        self.daemon_up = false;
        self.port = None;
        self.daemon_note.clear();
    }

    /// Paint one read board onto the live fields. Used by the reload
    /// completion and by selecting a workspace whose board is cached.
    fn apply_board(&mut self, board: Board) {
        self.services = board.services;
        self.urls = board.urls;
        self.catalog = board.catalog;
        self.board_cache_dirty = true;
        self.daemon_up = board.daemon_up;
        self.port = board.port;
        self.daemon_note = board.daemon_note;
        self.runtime = board.runtime;
        self.board_pending = false;
    }

    fn service_id(&self) -> Option<String> {
        self.selected_service
            .and_then(|index| self.services.get(index))
            .map(|service| service.id.clone())
    }

    fn check_update(&mut self, cx: &mut Context<Self>) {
        self.busy = true;
        self.note = "Checking for updates…".into();
        cx.notify();
        cx.spawn(async move |this, cx| {
            let report = cx
                .background_spawn(async { hearth(None, None, &["update", "--check", "--json"]) })
                .await;
            this.update(cx, |this, cx| {
                this.busy = false;
                let offer = parse_update(&report.text());
                this.note = offer.text.clone();
                this.update = Some(offer);
                this.update_dismissed = false;
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    fn install_update(&mut self, cx: &mut Context<Self>) {
        self.busy = true;
        self.note = "Installing update…".into();
        cx.notify();
        cx.spawn(async move |this, cx| {
            let report = cx
                .background_spawn(async { hearth(None, None, &["update", "--json"]) })
                .await;
            this.update(cx, |this, cx| {
                this.busy = false;
                let offer = parse_update(&report.text());
                this.note = offer.text.clone();
                this.update = Some(offer);
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    fn ask_for(
        &mut self,
        title: &str,
        message: &str,
        confirm: &str,
        destructive: bool,
        pending: Pending,
        cx: &mut Context<Self>,
    ) {
        // Every question names the machine it is about. Only the update of
        // this app is always about this Mac.
        let title = match title.strip_suffix('?') {
            Some(question) if !matches!(pending, Pending::InstallUpdate) => {
                format!("{question}{}?", self.there())
            }
            _ => title.to_string(),
        };
        self.dialogs.push_back(DialogRequest {
            destructive,
            title,
            message: message.trim().to_string(),
            confirm: confirm.into(),
            pending,
            root: self.root(),
        });
        self.open_next_dialog(cx);
        cx.notify();
    }

    fn confirm(&mut self, cx: &mut Context<Self>) {
        let Some(pending) = self.pending.take() else {
            return;
        };
        // Another window can remove the open workspace while the question is on
        // screen. The answer is for the folder it named, not for the next one.
        if pending.is_for_workspace() && self.pending_root != self.root() {
            self.warning("The folder list changed. Nothing was done.", cx);
            return;
        }
        match pending {
            #[cfg(feature = "devtools")]
            Pending::Sample => {}
            Pending::Trust => self.trust_and_start(cx),
            Pending::StopDaemon => self.run_daemon("stop", cx),
            Pending::RestartDaemon => self.run_daemon("restart", cx),
            Pending::Forget => self.forget(cx),
            Pending::Reclaim(id) => self.run_services("start", vec![id], true, cx),
            Pending::StopServices(ids) => self.run_services("stop", ids, false, cx),
            Pending::RestartServices(ids) => self.run_services("restart", ids, false, cx),
            Pending::InstallShared(id) => {
                let mut flight = inflight("start", &id, Vec::new(), false);
                flight.shared = true;
                flight.label = format!("Installing {id}…");
                self.run_shared_owned(
                    flight,
                    vec!["shared".into(), "install".into(), id, "--json".into()],
                    cx,
                );
            }
            Pending::StartShared(id) => {
                let mut flight = inflight("start", &id, Vec::new(), false);
                flight.shared = true;
                self.run_shared_owned(
                    flight,
                    vec!["shared".into(), "start".into(), id, "--json".into()],
                    cx,
                );
            }
            Pending::StopShared(id) => {
                let mut flight = inflight("stop", &id, Vec::new(), false);
                flight.shared = true;
                self.run_shared_owned(
                    flight,
                    vec!["shared".into(), "stop".into(), id, "--json".into()],
                    cx,
                );
            }
            Pending::InstallUpdate => self.install_update(cx),
            Pending::RestartShared(id) => {
                let id2 = id.clone();
                let mut flight = inflight("restart", &id, Vec::new(), false);
                flight.shared = true;
                let machine = self.machine.clone();
                self.run_job(
                    Some(flight),
                    move || {
                        let machine = machine.as_ref();
                        let stop = hearth(machine, None, &["shared", "stop", &id, "--json"]);
                        if !stop.ok {
                            return Report {
                                ok: false,
                                text: stop.text(),
                            };
                        }
                        let start = hearth(machine, None, &["shared", "start", &id2, "--json"]);
                        Report {
                            ok: start.ok,
                            text: if start.ok {
                                String::new()
                            } else {
                                start.text()
                            },
                        }
                    },
                    cx,
                );
            }
            Pending::RemoveShared { id, force } => {
                let mut flight = inflight("stop", &id, Vec::new(), false);
                flight.shared = true;
                flight.label = format!("Removing {id}…");
                let machine = self.machine.clone();
                self.run_job(
                    Some(flight),
                    move || {
                        let args = shared_remove_args(&id, force);
                        let result = ns_ui::run_tool_on(machine.as_ref(), "hearth", &args);
                        Report {
                            ok: result.ok,
                            text: if result.ok {
                                String::new()
                            } else {
                                result.text()
                            },
                        }
                    },
                    cx,
                );
            }
        }
    }

    fn dialog_open(&self) -> bool {
        self.dialog.is_some() || !self.dialogs.is_empty()
    }

    /// The board on screen is the previous workspace, or a confirmation is up.
    fn workspace_locked(&self) -> bool {
        self.dialog_open() || self.board_pending
    }

    /// Daemon, trust, and "all" touch every service. A per-row command does not.
    fn workspace_bulk_locked(&self) -> bool {
        if self.workspace_locked() || self.busy {
            return true;
        }
        let root = self.root();
        board_has_job(&self.inflight, false, root.as_deref())
    }

    fn service_locked(&self, id: &str) -> bool {
        if self.workspace_locked() {
            return true;
        }
        let root = self.root();
        action_blocked(&self.inflight, &[id], false, root.as_deref())
    }

    fn group_locked(&self, name: &str, members: &[String]) -> bool {
        if self.workspace_locked() {
            return true;
        }
        let root = self.root();
        let mut targets = Vec::with_capacity(1 + members.len());
        targets.push(name);
        for member in members {
            targets.push(member.as_str());
        }
        action_blocked(&self.inflight, &targets, false, root.as_deref())
    }

    fn refresh_locked(&self) -> bool {
        self.dialog_open() || self.board_pending || self.busy
    }

    fn shared_target_locked(&self, id: &str) -> bool {
        self.dialog_open() || action_blocked(&self.inflight, &[id], true, None)
    }

    fn shared_board_locked(&self) -> bool {
        self.dialog_open() || board_has_job(&self.inflight, true, None)
    }

    fn request_trust(&mut self, cx: &mut Context<Self>) {
        if self.workspace_bulk_locked() {
            return;
        }
        let Some(row) = self.current() else {
            return;
        };
        if self.machine.is_none() && !Path::new(&row.path).is_dir() {
            self.warning("Folder does not exist.", cx);
            return;
        }
        if row.trusted {
            self.run_daemon("ensure", cx);
            return;
        }
        let name = ns_ui::path_name(&row.path);
        let path = self.shown_path(&row.path);
        let there = self.there();
        self.ask_for(
            &format!("Trust {name}?"),
            &format!("{path}{there} will start a daemon that runs the commands in its hearth.yaml. Only trust a folder you wrote or reviewed."),
            "Trust and Start",
            false,
            Pending::Trust,
            cx,
        );
    }

    fn trust_and_start(&mut self, cx: &mut Context<Self>) {
        let Some(row) = self.current().cloned() else {
            return;
        };
        if let Err(error) = store::trust(&self.file, &mut self.workspaces, &row.id) {
            self.warning(error, cx);
            return;
        }
        // Another window may have changed the list; `ensure` must reach the
        // folder that was just trusted and no other.
        self.selected = self.workspaces.iter().position(|item| item.id == row.id);
        self.run_daemon("ensure", cx);
    }

    fn request_stop_daemon(&mut self, cx: &mut Context<Self>) {
        if self.workspace_bulk_locked() {
            return;
        }
        let Some(row) = self.current() else {
            return;
        };
        let name = ns_ui::path_name(&row.path);
        self.ask_for(
            &format!("Stop the daemon for {name}?"),
            "Its services stop. Start runs the daemon again.",
            "Stop Daemon",
            true,
            Pending::StopDaemon,
            cx,
        );
    }

    fn request_restart_daemon(&mut self, cx: &mut Context<Self>) {
        if self.workspace_bulk_locked() {
            return;
        }
        let Some(row) = self.current() else {
            return;
        };
        let name = ns_ui::path_name(&row.path);
        self.ask_for(
            &format!("Restart the daemon for {name}?"),
            "Its services keep running.",
            "Restart Daemon",
            false,
            Pending::RestartDaemon,
            cx,
        );
    }

    fn request_forget(&mut self, cx: &mut Context<Self>) {
        let Some(row) = self.current() else {
            return;
        };
        let name = ns_ui::path_name(&row.path);
        self.ask_for(
            &format!("Forget {name}?"),
            "The folder leaves this list. Its services keep running.",
            "Forget",
            true,
            Pending::Forget,
            cx,
        );
    }

    fn forget(&mut self, cx: &mut Context<Self>) {
        let Some(row) = self.current().cloned() else {
            return;
        };
        if let Err(error) = store::remove(&self.file, &mut self.workspaces, &row.id) {
            self.warning(error, cx);
            return;
        }
        let name = ns_ui::path_name(&row.path);
        // `row` is the folder that was on screen. After remove, the same index
        // can already point at the next folder, so compare against `row.path`.
        let previous = row.path.clone();
        self.selected = if self.workspaces.is_empty() {
            None
        } else {
            Some(0)
        };
        if workspace_root_changed(Some(previous.as_str()), self.root().as_deref()) {
            self.clear_board();
            self.selected_service = None;
            self.clear_log(cx);
            self.board_pending = self.root().is_some();
        }
        self.message(format!("Forgot {name}. Its services keep running."), cx);
        self.reload(cx);
    }

    fn run_daemon(&mut self, verb: &'static str, cx: &mut Context<Self>) {
        let Some(root) = self.root() else {
            return;
        };
        // Stop takes the services down with the daemon. Restart leaves them running.
        let ids = if verb == "stop" {
            stopping_service_ids(&self.services, &self.catalog.disabled)
        } else {
            Vec::new()
        };
        let flight = inflight(verb, "daemon", ids, true);
        let machine = self.machine.clone();
        self.run_job(
            Some(flight),
            move || {
                let args = manager_args(verb);
                let result = hearth(machine.as_ref(), Some(&root), &args);
                Report {
                    ok: result.ok,
                    text: if result.ok {
                        String::new()
                    } else {
                        result.text()
                    },
                }
            },
            cx,
        );
    }

    fn request_service(&mut self, verb: &'static str, id: String, cx: &mut Context<Self>) {
        if self.service_locked(&id) {
            return;
        }
        if verb == "start" {
            if self
                .services
                .iter()
                .any(|service| service.id == id && service.state == "externally-owned")
            {
                self.ask_for(
                    &format!("Reclaim the port for {id}?"),
                    "Another process holds this service's port. Reclaiming signals that process (SIGTERM, then SIGKILL) and starts it.",
                    "Kill and Start",
                    true,
                    Pending::Reclaim(id),
                    cx,
                );
            } else {
                self.run_services("start", vec![id], false, cx);
            }
            return;
        }
        self.confirm_services(verb, vec![id.clone()], id, cx);
    }

    fn request_all(&mut self, verb: &'static str, cx: &mut Context<Self>) {
        if self.workspace_bulk_locked() {
            return;
        }
        let ids: Vec<String> = if verb == "start" {
            self.services
                .iter()
                .filter(|service| !self.is_disabled(&service.id))
                .map(|service| service.id.clone())
                .collect()
        } else {
            self.services
                .iter()
                .filter(|service| {
                    !self.is_disabled(&service.id)
                        && service.state != "stopped"
                        && service.state != "succeeded"
                })
                .map(|service| service.id.clone())
                .collect()
        };
        if ids.is_empty() {
            self.message(
                if verb == "stop" {
                    "Nothing to stop."
                } else {
                    "Nothing to start."
                },
                cx,
            );
            return;
        }
        if verb == "start" {
            self.run_services("start", ids, false, cx);
        } else {
            self.confirm_services(verb, ids, "all services".into(), cx);
        }
    }

    fn request_group(&mut self, verb: &'static str, name: String, cx: &mut Context<Self>) {
        let members = expand(&name, &self.catalog.groups);
        if self.group_locked(&name, &members) {
            return;
        }
        let ids = vec![name.clone()];
        if verb == "start" {
            self.run_services("start", ids, false, cx);
        } else {
            self.confirm_services(verb, ids, name, cx);
        }
    }

    fn confirm_services(
        &mut self,
        verb: &'static str,
        ids: Vec<String>,
        label: String,
        cx: &mut Context<Self>,
    ) {
        let expanded: Vec<String> = ids
            .iter()
            .flat_map(|id| {
                if self.catalog.groups.iter().any(|(name, _)| name == id) {
                    expand(id, &self.catalog.groups)
                } else {
                    vec![id.clone()]
                }
            })
            .collect();
        let shared = touches_shared(&expanded, &self.catalog.shared);
        // On another machine every stop asks: someone else may be using it.
        if shared || self.machine.is_some() {
            let title = format!(
                "{} {label}?",
                if verb == "stop" { "Stop" } else { "Restart" }
            );
            let message = if shared {
                "This reaches a shared service. Other workspaces attached to it are affected."
            } else {
                "Anyone using it on that machine is cut off."
            };
            let pending = if verb == "stop" {
                Pending::StopServices(ids)
            } else {
                Pending::RestartServices(ids)
            };
            self.ask_for(
                &title,
                message,
                if verb == "stop" { "Stop" } else { "Restart" },
                verb == "stop",
                pending,
                cx,
            );
        } else if verb == "stop" {
            self.run_services("stop", ids, false, cx);
        } else {
            self.run_services("restart", ids, false, cx);
        }
    }

    fn is_disabled(&self, id: &str) -> bool {
        self.catalog.disabled.iter().any(|item| item == id)
    }

    fn run_services(
        &mut self,
        verb: &'static str,
        ids: Vec<String>,
        kill_unowned: bool,
        cx: &mut Context<Self>,
    ) {
        let Some(root) = self.root() else {
            return;
        };
        let target = action_target(&ids);
        let marked = affected_ids(
            &ids,
            &self.catalog.groups,
            &self.catalog.disabled,
            &self.services,
        );
        let flight = inflight(verb, &target, marked, false);
        let machine = self.machine.clone();
        self.run_job(
            Some(flight),
            move || run_targets(machine.as_ref(), &root, verb, &ids, kill_unowned),
            cx,
        );
    }

    fn run_shared_owned(&mut self, flight: InFlight, args: Vec<String>, cx: &mut Context<Self>) {
        let machine = self.machine.clone();
        self.run_job(
            Some(flight),
            move || {
                let result = ns_ui::run_tool_on(machine.as_ref(), "hearth", &args);
                Report {
                    ok: result.ok,
                    text: result.text(),
                }
            },
            cx,
        );
    }

    /// Explicit start of smp. Instances themselves still start when a workspace needs them.
    fn ensure_shared(&mut self, cx: &mut Context<Self>) {
        if self.shared_board_locked() {
            return;
        }
        let mut flight = inflight("start", "shared daemon", Vec::new(), true);
        flight.shared = true;
        flight.label = "Starting shared daemon…".into();
        self.run_shared_owned(
            flight,
            vec!["shared".into(), "ensure".into(), "--json".into()],
            cx,
        );
    }

    /// Jump from an attachment to that workspace's board.
    fn show_attached_workspace(&mut self, root: &str, cx: &mut Context<Self>) {
        if self.dialog_open() {
            return;
        }
        let Some(index) = find_workspace(&self.workspaces, root) else {
            return;
        };
        if self.pane != Pane::Workspaces {
            self.set_pane(Pane::Workspaces, cx);
        }
        self.select_workspace(index, cx);
    }

    fn run_job(
        &mut self,
        flight: Option<InFlight>,
        job: impl FnOnce() -> Report + Send + 'static,
        cx: &mut Context<Self>,
    ) {
        let shared;
        let root;
        let job_id;
        if let Some(mut item) = flight {
            item.root = self.root();
            if flight_conflicts(&self.inflight, &item) {
                return;
            }
            item.id = self.next_job;
            self.next_job += 1;
            job_id = Some(item.id);
            shared = item.shared;
            root = item.root.clone();
            self.note = item.label.clone();
            self.inflight.push(item);
        } else {
            job_id = None;
            shared = false;
            root = self.root();
            self.note = "Working".into();
        }
        // A per-target command does not take the global busy flag. Install,
        // update, and the board read still do. The row stays marked until the
        // reload started below paints, and only that mark is cleared.
        cx.notify();
        cx.spawn(async move |this, cx| {
            let report = cx.background_spawn(async move { job() }).await;
            this.update(cx, |this, cx| {
                // A workspace switch bumped the board out from under this
                // command. Drop its mark and do not paint or reload the new one.
                // The reload below still checks `generation` before it applies.
                if !shared && this.root() != root {
                    if let Some(id) = job_id {
                        remove_job(&mut this.inflight, id);
                    }
                    cx.notify();
                    return;
                }
                if let Some(text) = failure_notice(&report) {
                    this.warning(text, cx);
                }
                if shared {
                    this.load_shared_after(job_id, cx);
                } else {
                    this.reload_after(job_id, cx);
                }
            })
            .ok();
        })
        .detach();
    }

    fn clear_log(&mut self, cx: &mut Context<Self>) {
        self.log_origin = 0;
        self.log_end = 0;
        self.log_has_more = false;
        self.log_loading = false;
        self.log_refreshing = false;
        self.log_error = None;
        self.log_service.clear();
        self.log_shared = false;
        self.show_log = false;
        self.log_epoch = self.log_epoch.wrapping_add(1);
        self.log_watch = self.log_watch.wrapping_add(1);
        self.in_window(cx, |this, window, cx| this.log.clear(window, cx));
    }

    fn bump_epoch(&mut self) -> u64 {
        self.log_epoch = self.log_epoch.wrapping_add(1);
        self.log_loading = true;
        self.log_epoch
    }

    fn bump_quiet(&mut self) -> u64 {
        self.log_epoch = self.log_epoch.wrapping_add(1);
        self.log_epoch
    }

    fn open_log(&mut self, cx: &mut Context<Self>) {
        let Some(root) = self.root() else {
            return;
        };
        let Some(id) = self.service_id() else {
            self.clear_log(cx);
            cx.notify();
            return;
        };
        self.log_service = id.clone();
        self.log_dir = if self.machine.is_some() {
            self.runtime.clone()
        } else {
            logbuf::runtime_directory(Path::new(&root))
        };
        self.log_shared = false;
        self.reset_log(cx);
        let epoch = self.bump_epoch();
        self.spawn_log(id, epoch, LogKind::Tail, cx);
        self.watch_log(cx);
    }

    /// The same pane for a shared instance. smp keeps its logs in its own
    /// runtime directory, so the file is resolved from there instead of from a
    /// workspace root.
    fn open_shared_log(&mut self, cx: &mut Context<Self>) {
        let Some(index) = self.shared_pick else {
            self.clear_log(cx);
            cx.notify();
            return;
        };
        let Some(instance) = self.instances.get(index) else {
            self.clear_log(cx);
            cx.notify();
            return;
        };
        let id = instance.id.clone();
        self.log_service = id.clone();
        self.log_dir = if self.machine.is_some() {
            PathBuf::from("~/.hearth/shared/runtime-v1")
        } else {
            logbuf::shared_runtime_directory()
        };
        self.log_shared = true;
        self.reset_log(cx);
        let epoch = self.bump_epoch();
        self.spawn_log(id, epoch, LogKind::Tail, cx);
        self.watch_log(cx);
    }

    /// Empties the pane before another log's first page arrives.
    fn reset_log(&mut self, cx: &mut Context<Self>) {
        self.log_end = 0;
        self.log_has_more = false;
        self.log_error = None;
        self.log_refreshing = false;
        self.in_window(cx, |this, window, cx| this.log.clear(window, cx));
    }

    fn refresh_log(&mut self, cx: &mut Context<Self>) {
        let id = if self.log_shared {
            self.log_service.clone()
        } else {
            match self.service_id() {
                Some(id) => id,
                None => return,
            }
        };
        if id.is_empty() {
            return;
        }
        if self.log_service != id || (self.log_end == 0 && self.log_error.is_none()) {
            if self.log_shared {
                self.open_shared_log(cx);
            } else {
                self.open_log(cx);
            }
            return;
        }
        if self.log_loading || self.log_refreshing {
            return;
        }
        let origin = self.log_origin;
        let end = self.log_end;
        let epoch = self.bump_quiet();
        self.log_refreshing = true;
        self.spawn_log(id, epoch, LogKind::Refresh { origin, end }, cx);
    }

    /// The view is near its top. Answer with the older page, or say there is none.
    fn load_earlier(&mut self, cx: &mut Context<Self>) {
        if self.log_end == 0 || self.log_loading {
            self.log.view.update(cx, |view, _| view.retry_earlier());
            return;
        }
        let id = self.log_service.clone();
        if id.is_empty() || !self.log_has_more || self.log_origin == 0 {
            self.no_older_lines(cx);
            return;
        }
        let origin = self.log_origin;
        let end = self.log_end;
        self.log_refreshing = false;
        let epoch = self.bump_epoch();
        self.spawn_log(id, epoch, LogKind::Earlier { origin, end }, cx);
    }

    fn no_older_lines(&mut self, cx: &mut Context<Self>) {
        self.log_has_more = false;
        self.in_window(cx, |this, window, cx| {
            this.log
                .view
                .update(cx, |view, cx| view.prepend(String::new(), window, cx));
        });
    }

    /// Keep one event watcher per listed workspace. Called after the store
    /// re-read and on pane changes; roots that left the list drop their watch
    /// and their cached board.
    fn sync_watches(&mut self, cx: &mut Context<Self>) {
        let listed: HashSet<String> = self.workspaces.iter().map(|row| row.path.clone()).collect();
        self.watchers.retain(|root, _| listed.contains(root));
        self.watch_ids.retain(|root, _| listed.contains(root));
        self.boards.retain(|root, _| listed.contains(root));
        self.board_loading.retain(|root| listed.contains(root));
        self.board_dirty.retain(|root| listed.contains(root));
        // Over SSH each watcher holds a session of the one connection, and the
        // server allows about ten. Only the open workspace is watched there.
        let open = self.machine.is_some().then(|| self.root());
        if let Some(open) = &open {
            self.watchers.retain(|root, _| Some(root) == open.as_ref());
            self.watch_ids.retain(|root, _| Some(root) == open.as_ref());
        }
        for root in listed {
            if open
                .as_ref()
                .is_some_and(|open| open.as_ref() != Some(&root))
            {
                if !self.boards.contains_key(&root) {
                    self.refresh_board(root, cx);
                }
            } else if !self.watchers.contains_key(&root) {
                self.watch_root(root, cx);
            }
        }
    }

    fn watch_root(&mut self, root: String, cx: &mut Context<Self>) {
        let watch = self.next_watch;
        self.next_watch += 1;
        self.watch_ids.insert(root.clone(), watch);
        let (sender, receiver) = mpsc::channel();
        self.watchers.insert(
            root.clone(),
            DaemonWatch::spawn(self.machine.clone(), root.clone(), sender),
        );
        cx.spawn(async move |this, cx| {
            loop {
                #[cfg(feature = "devtools")]
                if perf::driving() {
                    cx.background_executor()
                        .timer(Duration::from_millis(100))
                        .await;
                    continue;
                }
                match receiver.try_recv() {
                    Ok(()) => {
                        let keep = this.update(cx, |this, cx| {
                            if this.watch_ids.get(&root).copied() != Some(watch) {
                                return false;
                            }
                            this.invalidate_root(root.clone(), cx);
                            true
                        });
                        if !keep.unwrap_or(false) {
                            break;
                        }
                    }
                    Err(mpsc::TryRecvError::Empty) => {
                        cx.background_executor()
                            .timer(Duration::from_millis(100))
                            .await;
                    }
                    Err(mpsc::TryRecvError::Disconnected) => break,
                }
            }
        })
        .detach();
    }

    /// One watcher event. The selected workspace reloads its board through the
    /// usual path; every other root refreshes its sidebar cache in the
    /// background and never touches its daemon.
    fn invalidate_root(&mut self, root: String, cx: &mut Context<Self>) {
        let selected = self
            .root()
            .is_some_and(|current| root_key(&current) == root_key(&root));
        if selected {
            self.status_dirty = true;
            if !self.busy && !self.board_pending && self.pane == Pane::Workspaces {
                self.status_dirty = false;
                self.reload(cx);
            }
        } else {
            self.refresh_board(root, cx);
        }
    }

    /// Re-read one non-selected workspace into the sidebar cache. One read per
    /// root at a time; events that arrive during it queue exactly one more.
    fn refresh_board(&mut self, root: String, cx: &mut Context<Self>) {
        if self.board_loading.contains(&root) {
            self.board_dirty.insert(root);
            return;
        }
        self.board_loading.insert(root.clone());
        let machine = self.machine.clone();
        cx.spawn(async move |this, cx| {
            let read_root = root.clone();
            let board = cx
                .background_spawn(async move { load_board(machine.as_ref(), &read_root) })
                .await;
            this.update(cx, |this, cx| {
                this.board_loading.remove(&root);
                if !this.workspaces.iter().any(|row| row.path == root) {
                    return;
                }
                this.boards.insert(root.clone(), board);
                if this.board_dirty.remove(&root) {
                    this.refresh_board(root, cx);
                }
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    /// Re-read the log while it is open. A newer open or a cleared pane bumps
    /// `log_watch`, and this loop exits on the next tick.
    fn watch_log(&mut self, cx: &mut Context<Self>) {
        self.log_watch = self.log_watch.wrapping_add(1);
        let watch = self.log_watch;
        // Each look at a remote log is an SSH command.
        let every = Duration::from_millis(if self.machine.is_some() { 2000 } else { 500 });
        cx.spawn(async move |this, cx| {
            loop {
                // A timer, not a sleeping pool thread.
                cx.background_executor().timer(every).await;
                let keep = this.update(cx, |this, cx| {
                    #[cfg(feature = "devtools")]
                    if perf::driving() {
                        return true;
                    }
                    if this.log_watch != watch || this.log_service.is_empty() {
                        return false;
                    }
                    if !this.log_loading && !this.log_refreshing {
                        this.refresh_log(cx);
                    }
                    true
                });
                if !keep.unwrap_or(false) {
                    break;
                }
            }
        })
        .detach();
    }

    fn spawn_log(&mut self, id: String, epoch: u64, kind: LogKind, cx: &mut Context<Self>) {
        let dir = self.log_dir.clone();
        let machine = self.machine.clone();
        cx.spawn(async move |this, cx| {
            let fetched = cx
                .background_spawn(async move {
                    let Some(path) = logbuf::service_log_path(&dir, &id) else {
                        return LogFetch::Failed("No log yet.".into());
                    };
                    if let Some(machine) = &machine {
                        let path = path.to_string_lossy();
                        return logbuf::fetch_remote(machine, &path, &kind);
                    }
                    match kind {
                        LogKind::Tail => logbuf::fetch_tail(&path, logbuf::LOG_PAGE),
                        LogKind::Earlier { origin, end } => {
                            logbuf::fetch_earlier(&path, logbuf::LOG_PAGE, origin, end)
                        }
                        LogKind::Refresh { origin, end } => {
                            logbuf::fetch_refresh(&path, logbuf::LOG_PAGE, origin, end)
                        }
                    }
                })
                .await;
            this.update(cx, |this, cx| this.finish_log(epoch, fetched, cx))
                .ok();
        })
        .detach();
    }

    fn finish_log(&mut self, epoch: u64, fetched: LogFetch, cx: &mut Context<Self>) {
        if self.log_epoch != epoch {
            return;
        }
        self.log_refreshing = false;
        self.log_loading = false;
        match fetched {
            // The periodic read found no new bytes: the frame is already current.
            LogFetch::Same => {
                if self.log_error.take().is_some() {
                    cx.notify();
                }
                return;
            }
            LogFetch::Exhausted => self.no_older_lines(cx),
            LogFetch::Failed(message) => {
                let changed = self.log_error.as_deref() != Some(message.as_str());
                self.log_error = Some(message);
                self.log.view.update(cx, |view, _| view.retry_earlier());
                if !changed {
                    return;
                }
            }
            LogFetch::Page(page) => {
                self.log_error = None;
                self.apply_page(page, cx);
                return;
            }
        }
        cx.notify();
    }

    fn apply_page(&mut self, page: LogPage, cx: &mut Context<Self>) {
        // Past its size cap the window drops old lines. Someone reading them
        // keeps them; the newest page arrives once they are back at the end.
        if page.dropped > 0 && !self.log.view.read(cx).is_following() {
            return;
        }
        self.log_origin = page.origin;
        self.log_end = page.end;
        self.log_has_more = page.has_more;
        let epoch = self.log_epoch;
        self.in_window(cx, move |this, window, cx| {
            // A later open or clear owns the view now.
            if this.log_epoch == epoch {
                this.log.show(&page, window, cx);
                cx.notify();
            }
        });
    }

    fn copy_log(&mut self, cx: &mut Context<Self>) {
        let (text, all) = {
            let view = self.log.view.read(cx);
            let text = view.text(cx);
            let all = self.log.is_shown(&text);
            (text, all)
        };
        if text.is_empty() {
            self.message("The log is empty.", cx);
        } else {
            cx.write_to_clipboard(ClipboardItem::new_string(text));
            self.message(
                if all {
                    "Copied the log."
                } else {
                    "Copied the selection."
                },
                cx,
            );
        }
    }

    fn commit_add(&mut self, cx: &mut Context<Self>) {
        match store::add(&self.file, &mut self.workspaces, &self.draft) {
            Ok((row, created)) => {
                self.draft.clear();
                self.pane = Pane::Workspaces;
                let previous = self.root();
                self.selected = self.workspaces.iter().position(|item| item.id == row.id);
                if workspace_root_changed(previous.as_deref(), self.root().as_deref()) {
                    self.clear_board();
                    self.selected_service = None;
                    self.clear_log(cx);
                    self.board_pending = true;
                }
                if created {
                    self.message(
                        format!(
                            "Added {}. Trust it to start its daemon.",
                            ns_ui::path_name(&row.path)
                        ),
                        cx,
                    );
                }
                self.reload(cx);
            }
            Err(error) => self.warning(error, cx),
        }
    }

    /// Adds a typed folder once the other machine says it holds a catalog.
    fn add_remote(&mut self, typed: String, cx: &mut Context<Self>) {
        let Some(machine) = self.machine.clone() else {
            return;
        };
        let file = self.file.clone();
        cx.spawn(async move |this, cx| {
            let added = cx
                .background_spawn(async move {
                    let folder = remote_folder(&machine, &typed)?;
                    let rows = store::import(&file, &[(folder.clone(), false)])?;
                    Ok::<_, String>((rows, folder))
                })
                .await;
            this.update(cx, |this, cx| match added {
                Ok((rows, folder)) => {
                    this.workspaces = rows;
                    if let Some(index) = this.workspaces.iter().position(|row| row.path == folder) {
                        this.select_workspace(index, cx);
                    }
                }
                Err(error) => this.warning(error, cx),
            })
            .ok();
        })
        .detach();
    }

    fn choose_folder(&mut self, cx: &mut Context<Self>) {
        if self.machine.is_some() {
            self.in_window(cx, views::open_remote_folder);
            return;
        }
        let receiver = cx.prompt_for_paths(gpui::PathPromptOptions {
            files: false,
            directories: true,
            multiple: false,
            prompt: Some("Add Workspace".into()),
        });
        cx.spawn(async move |this, cx| {
            let Ok(Ok(Some(paths))) = receiver.await else {
                return;
            };
            let Some(path) = paths.into_iter().next() else {
                return;
            };
            this.update(cx, |this, cx| {
                this.draft = path.display().to_string();
                this.commit_add(cx);
            })
            .ok();
        })
        .detach();
    }

    /// Status of one workspace row. The selected row reads the live board;
    /// every other row reads its background cache, so all rows stay current
    /// without being opened.
    fn workspace_status(&self, index: usize) -> Option<(Tone, String)> {
        if self.selected == Some(index) {
            if self.board_pending {
                return None;
            }
            return Some(workspace_status_text(
                self.daemon_up,
                &self.board_cache.counts,
            ));
        }
        let path = self.workspaces.get(index)?.path.clone();
        let board = self.boards.get(root_key(&path))?;
        Some(board_status(board, self.hide_disabled))
    }

    fn select_shared_instance(&mut self, index: usize, cx: &mut Context<Self>) {
        self.shared_pick = Some(index);
        self.recipe_pick = None;
        self.open_shared_log(cx);
        cx.notify();
    }

    fn select_shared_recipe(&mut self, index: usize, cx: &mut Context<Self>) {
        self.shared_pick = None;
        self.recipe_pick = Some(index);
        if self.log_shared {
            self.clear_log(cx);
        }
        self.show_log = false;
        cx.notify();
    }

    /// Selects a row of the shared list: instances in use, then idle ones,
    /// then recipes.
    #[cfg(feature = "devtools")]
    fn set_shared_cursor(&mut self, index: usize, cx: &mut Context<Self>) {
        self.refresh_caches();
        let in_use = self.shared_cache.in_use.len();
        let slots = in_use + self.shared_cache.idle.len();
        if index < in_use {
            self.select_shared_instance(self.shared_cache.in_use[index], cx);
        } else if index < slots {
            self.select_shared_instance(self.shared_cache.idle[index - in_use], cx);
        } else {
            self.select_shared_recipe(index - slots, cx);
        }
    }
}

/// The folder above a workspace name, so two folders with the same name stay
/// distinct. The full path is the row tooltip.
fn parent_hint(path: &str) -> Option<String> {
    let shown = ns_ui::display_path(path);
    match shown.rsplit_once('/') {
        Some((parent, name)) if !parent.is_empty() && !name.is_empty() => Some(parent.to_string()),
        _ => None,
    }
}

/// Status-bar badge text for the failed services the board lists.
fn failed_label(failed: &[String]) -> Option<String> {
    match failed {
        [] => None,
        [one] => Some(format!("{one} failed")),
        many => Some(format!("{} failed: {}", many.len(), many.join(", "))),
    }
}

/// What a status mark says, drawn with the theme's status colours.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Tone {
    Neutral,
    Ok,
    Warn,
    Err,
    Info,
}

fn state_tone(state: &str) -> Tone {
    match state {
        "ready" | "running" => Tone::Ok,
        "failed" | "crashed" => Tone::Err,
        "starting" | "stopping" | "restarting" | "preparing" | "queued-start"
        | "running-unready" => Tone::Warn,
        "succeeded" => Tone::Info,
        _ => Tone::Neutral,
    }
}

/// The state word as a tag shows it.
fn state_label(state: &str) -> &str {
    match state {
        "running-unready" => "unready",
        "externally-owned" => "external",
        "queued-start" => "queued",
        "" => "unknown",
        other => other,
    }
}

/// An empty note lets the status bar describe the pane on screen.
fn self_note(window: &mut HearthWindow, fallback: String) {
    window.note = fallback;
}

impl HearthWindow {
    fn request_install_update(&mut self, cx: &mut Context<Self>) {
        let latest = self
            .update
            .as_ref()
            .map(|offer| offer.text.clone())
            .unwrap_or_default();
        self.ask_for(
            "Install the hearth update?",
            &format!("{latest}\n\nRunning daemons keep the previous binary until they restart."),
            "Install",
            false,
            Pending::InstallUpdate,
            cx,
        );
    }

    fn set_settings(&mut self, open: bool, cx: &mut Context<Self>) {
        self.settings_open = open;
        cx.notify();
    }

    fn set_hide_disabled(&mut self, on: bool, cx: &mut Context<Self>) {
        self.hide_disabled = on;
        write_flag(HIDE_DISABLED_KEY, on);
        self.board_cache_dirty = true;
        cx.notify();
    }

    fn set_light(&mut self, light: bool, cx: &mut Context<Self>) {
        self.light = light;
        ns_ui::set_light(light);
        ns_ui::apply_kit_theme(light, cx);
        cx.refresh_windows();
        cx.notify();
    }

    /// Cmd-K: every workspace command and every service, fuzzy-matched.
    fn toggle_palette(&mut self, cx: &mut Context<Self>) {
        self.palette_open = !self.palette_open;
        let open = self.palette_open;
        self.in_window(cx, move |this, window, cx| {
            if open {
                views::open_palette(this, window, cx);
            } else if this.palette.take().is_some() {
                window.close_dialog(cx);
            }
        });
        cx.notify();
    }

    fn run_command(&mut self, value: &str, cx: &mut Context<Self>) {
        match value {
            "act:refresh" => {
                if !self.refresh_locked() {
                    self.reload(cx);
                }
            }
            "act:start-all" => self.request_all("start", cx),
            "act:stop-all" => self.request_all("stop", cx),
            "act:start-daemon" => self.request_trust(cx),
            "act:stop-daemon" => self.request_stop_daemon(cx),
            "act:restart-daemon" => self.request_restart_daemon(cx),
            "act:settings" => self.set_settings(!self.settings_open, cx),
            "act:workspaces" => self.set_pane(Pane::Workspaces, cx),
            "act:shared" => self.set_pane(Pane::Shared, cx),
            _ => {
                if let Some((verb, id)) = parse_service_command(value) {
                    self.act_on_service(verb, id, cx);
                }
            }
        }
    }

    /// Select a service by id and run a verb on it. Shared by the palette and
    /// the row context menu, so both go through the same confirmations.
    fn act_on_service(&mut self, verb: &str, id: &str, cx: &mut Context<Self>) {
        let Some(index) = self.services.iter().position(|service| service.id == id) else {
            return;
        };
        self.selected_service = Some(index);
        match verb {
            "start" => self.request_service("start", id.to_string(), cx),
            "stop" => self.request_service("stop", id.to_string(), cx),
            "restart" => self.request_service("restart", id.to_string(), cx),
            "log" => {
                self.open_log(cx);
                self.show_log = true;
            }
            _ => {}
        }
        cx.notify();
    }
}

fn parse_update(text: &str) -> ns_ui::UpdateReport {
    ns_ui::parse_update("hearth", text)
}

/// Colour of the daemon status dot.
///
/// `working` means a daemon command is in flight. That wins over whether the
/// daemon is up. A blank in-flight label still counts: the caller passes
/// `label.is_some()`.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum DaemonDotTone {
    Running,
    Stopped,
    Working,
}

/// Sidebar dot for one workspace: daemon state first, then how its services
/// are doing. A daemon that is up but has failed services shows warn, so a
/// row the user never opened still signals trouble.
fn workspace_status_text(up: bool, counts: &Counts) -> (Tone, String) {
    if !up {
        return (Tone::Err, "Daemon stopped".to_string());
    }
    let mut text = format!("Daemon running · {} ready", counts.ready);
    if counts.failed > 0 {
        text.push_str(&format!(" · {} failed", counts.failed));
        return (Tone::Warn, text);
    }
    (Tone::Ok, text)
}

/// `workspace_status_text` for one read board.
fn board_status(board: &Board, hide_disabled: bool) -> (Tone, String) {
    let counts = count_services(&board.services, &board.catalog.disabled, hide_disabled);
    workspace_status_text(board.daemon_up, &counts)
}

fn daemon_dot_tone(up: bool, working: bool) -> DaemonDotTone {
    if working {
        DaemonDotTone::Working
    } else if up {
        DaemonDotTone::Running
    } else {
        DaemonDotTone::Stopped
    }
}

/// Tooltip for the daemon status badge.
///
/// `working` is the in-flight label (`Some("")` reads as "Daemon working…").
/// A running daemon names `port` when it has one. The note, when it has text,
/// is a second line: `"<msg>\nexit N"` becomes `"<msg> (exit N)"`, and any
/// other note joins its lines with ` · `. Blank lines are dropped. Every
/// other word from the note stays.
fn daemon_tooltip(up: bool, working: Option<&str>, port: Option<u64>, note: &str) -> String {
    let status = if let Some(label) = working {
        let label = label.trim();
        if label.is_empty() {
            "Daemon working…".to_string()
        } else {
            label.to_string()
        }
    } else if up {
        match port {
            Some(port) => format!("Daemon running · port {port}"),
            None => "Daemon running".to_string(),
        }
    } else {
        "Daemon stopped".to_string()
    };
    let note = format_daemon_note(note);
    if note.is_empty() {
        status
    } else {
        format!("{status}\n{note}")
    }
}

/// One line of daemon-note text. A trailing `exit N` after a single message
/// is wrapped as `(exit N)`. Everything else is joined with ` · `.
fn format_daemon_note(note: &str) -> String {
    let lines: Vec<&str> = note
        .lines()
        .map(str::trim)
        // The command's next step is for a terminal; here it is the Start button.
        .filter(|line| !line.is_empty() && !line.starts_with("hint: "))
        .collect();
    match lines.as_slice() {
        [] => String::new(),
        [line] => (*line).to_string(),
        [message, exit] if exit_status_line(exit) => format!("{message} ({exit})"),
        lines => lines.join(" · "),
    }
}

fn exit_status_line(line: &str) -> bool {
    let Some(code) = line.strip_prefix("exit ") else {
        return false;
    };
    !code.is_empty() && code.bytes().all(|byte| byte.is_ascii_digit())
}

const HIDE_DISABLED_KEY: &str = "hearth.hideDisabledServices";
const LIGHT_KEY: &str = "hearth.lightAppearance";

fn read_flag(key: &str) -> bool {
    let Ok(output) = std::process::Command::new("defaults")
        .args(["read", prefs_domain(), key])
        .output()
    else {
        return false;
    };
    let text = String::from_utf8_lossy(&output.stdout);
    matches!(text.trim(), "1" | "true" | "YES")
}

fn prefs_domain() -> &'static str {
    if ns_ui::is_dev_build() {
        "ns.hearth.dev"
    } else {
        "ns.hearth"
    }
}

fn write_flag(key: &str, value: bool) {
    let _ = std::process::Command::new("defaults")
        .args([
            "write",
            prefs_domain(),
            key,
            "-bool",
            if value { "true" } else { "false" },
        ])
        .status();
}

/// `shared installed` masks secrets unless `--reveal`. Copy pastes these values.
fn shared_installed_args() -> [&'static str; 4] {
    ["shared", "installed", "--json", "--reveal"]
}

/// `shared status` masks secrets unless `--reveal`. Copy pastes these values.
fn shared_status_args() -> [&'static str; 4] {
    ["shared", "status", "--json", "--reveal"]
}

/// This window is not a TTY, so `shared remove` exits 6 without `--yes`.
fn shared_remove_args(id: &str, force: bool) -> Vec<String> {
    let mut args = vec![
        "shared".into(),
        "remove".into(),
        id.into(),
        "--json".into(),
        "--yes".into(),
    ];
    if force {
        args.push("--force".into());
    }
    args
}

/// This window is not a TTY, so `manager stop` exits 6 without `--yes`.
fn manager_args(verb: &'static str) -> Vec<&'static str> {
    let mut args = vec!["manager", verb];
    if verb == "stop" {
        args.push("--yes");
    }
    args
}

/// This window is not a TTY, so `start --kill-unowned` exits 6 without `--yes`.
fn target_args(verb: &str, id: &str, kill_unowned: bool) -> Vec<String> {
    let mut args = vec![verb.to_string(), id.to_string()];
    if kill_unowned {
        args.push("--kill-unowned".into());
        args.push("--yes".into());
    }
    args
}

fn hearth(machine: Option<&Machine>, root: Option<&str>, args: &[&str]) -> ns_ui::ToolResult {
    let mut owned = Vec::new();
    if let Some(root) = root {
        owned.push("--root".into());
        owned.push(root.into());
    }
    owned.extend(args.iter().map(|arg| (*arg).to_string()));
    ns_ui::run_tool_on(machine, "hearth", &owned)
}

fn run_targets(
    machine: Option<&Machine>,
    root: &str,
    verb: &str,
    ids: &[String],
    kill_unowned: bool,
) -> Report {
    let mut failed = Vec::new();
    for id in ids {
        let args = target_args(verb, id, kill_unowned);
        let result = hearth(
            machine,
            Some(root),
            &args.iter().map(String::as_str).collect::<Vec<_>>(),
        );
        if !result.ok {
            failed.push(format!(
                "{id}: {}",
                result.text().lines().next().unwrap_or("failed")
            ));
        }
    }
    if failed.is_empty() {
        Report {
            ok: true,
            text: String::new(),
        }
    } else {
        Report {
            ok: false,
            text: failed.join("\n"),
        }
    }
}

#[derive(Deserialize)]
struct StatusFile {
    #[serde(default)]
    services: Vec<RawService>,
}

#[derive(Deserialize)]
struct RawService {
    #[serde(rename = "serviceId")]
    id: String,
    #[serde(rename = "actualState", default)]
    actual_state: String,
}

#[derive(Deserialize)]
struct UrlFile {
    #[serde(default)]
    urls: Vec<RawUrl>,
}

#[derive(Deserialize)]
struct RawUrl {
    #[serde(rename = "serviceId", default)]
    service: String,
    #[serde(default)]
    label: String,
    #[serde(default)]
    url: String,
    #[serde(rename = "requiresRunning", default = "default_true")]
    requires_running: bool,
    #[serde(default)]
    running: bool,
}

fn default_true() -> bool {
    true
}

#[derive(Deserialize)]
struct ManagerStatus {
    port: Option<u64>,
}

/// Handle to one `hearth events --follow` child. The reader thread blocks on
/// the child's stdout, so a quiet stream would never notice `stop`; dropping
/// or stopping the handle kills the child, which closes stdout and ends the
/// thread. The child sits in the shared slot until the thread reaps it, so a
/// kill never targets an already-waited process. An unexpected child exit is
/// respawned after a short pause; only `stop` or a dropped receiver ends it.
struct DaemonWatch {
    shared: Arc<WatchShared>,
}

#[derive(Default)]
struct WatchShared {
    stop: AtomicBool,
    child: Mutex<Option<Child>>,
}

impl WatchShared {
    fn stop(&self) {
        self.stop.store(true, Ordering::Relaxed);
        if let Ok(mut slot) = self.child.lock()
            && let Some(child) = slot.as_mut()
        {
            let _ = child.kill();
        }
    }
}

impl DaemonWatch {
    fn spawn(machine: Option<Machine>, root: String, sender: mpsc::Sender<()>) -> Self {
        let shared = Arc::new(WatchShared::default());
        let worker = shared.clone();
        thread::spawn(move || watch_daemon_events(machine, root, &worker, sender));
        Self { shared }
    }
}

impl Drop for DaemonWatch {
    fn drop(&mut self) {
        self.shared.stop();
    }
}

fn watch_daemon_events(
    machine: Option<Machine>,
    root: String,
    shared: &WatchShared,
    sender: mpsc::Sender<()>,
) {
    // A machine that sleeps should not be called twice a second.
    let pause = Duration::from_millis(if machine.is_some() { 5000 } else { 500 });
    // `hearth events` only exits when killed, but a crash must not leave the
    // workspace dark: respawn until stopped or the receiver is gone.
    loop {
        if shared.stop.load(Ordering::Relaxed) {
            return;
        }
        if !stream_daemon_events(machine.as_ref(), &root, shared, &sender) {
            return;
        }
        if shared.stop.load(Ordering::Relaxed) {
            return;
        }
        thread::sleep(pause);
    }
}

/// Runs one `hearth events --follow` child to completion. False ends the whole
/// watch (stop requested, poisoned lock, or the receiver is gone); true asks
/// for a respawn.
fn stream_daemon_events(
    machine: Option<&Machine>,
    root: &str,
    shared: &WatchShared,
    sender: &mpsc::Sender<()>,
) -> bool {
    let args = ["--root", root, "events", "--follow", "--json"].map(String::from);
    let Ok(mut command) = ns_ui::follow_command(machine, "hearth", &args) else {
        return false;
    };
    command.stdout(Stdio::piped()).stderr(Stdio::null());
    let Ok(mut child) = command.spawn() else {
        return true;
    };
    let Some(stdout) = child.stdout.take() else {
        let _ = child.kill();
        let _ = child.wait();
        return true;
    };
    {
        // `stop` is set before the stopper locks, so checking it under the
        // lock cannot miss a stop that raced the spawn.
        let Ok(mut slot) = shared.child.lock() else {
            let _ = child.kill();
            let _ = child.wait();
            return false;
        };
        if shared.stop.load(Ordering::Relaxed) {
            drop(slot);
            let _ = child.kill();
            let _ = child.wait();
            return false;
        }
        *slot = Some(child);
    }
    let mut gate = EventGate::default();
    let mut receiver_gone = false;
    let mut reader = BufReader::new(stdout);
    while let Some(line) = read_event(&mut reader) {
        if shared.stop.load(Ordering::Relaxed) {
            break;
        }
        if gate.accept(&line) && sender.send(()).is_err() {
            receiver_gone = true;
            break;
        }
    }
    let child = shared.child.lock().ok().and_then(|mut slot| slot.take());
    if let Some(mut child) = child {
        let _ = child.kill();
        let _ = child.wait();
    }
    !(receiver_gone || shared.stop.load(Ordering::Relaxed))
}

/// One line of the stream. None at its end, or past the limit: a line without
/// an end from another machine must not fill this one's memory.
fn read_event(reader: &mut impl BufRead) -> Option<String> {
    const LIMIT: u64 = 16 * 1024 * 1024;
    let mut line = Vec::new();
    let read = reader.by_ref().take(LIMIT).read_until(b'\n', &mut line);
    if read.ok()? == 0 || line.len() as u64 == LIMIT {
        return None;
    }
    Some(String::from_utf8_lossy(&line).trim_end().to_string())
}

/// Edge-triggers daemon-unavailable notifications: the follow stream repeats
/// `unavailable` (plus `connection`) while the manager is down, and each
/// invalidation reloads the board, so only the first outage line may pass.
#[derive(Default)]
struct EventGate {
    unavailable: bool,
}

impl EventGate {
    fn accept(&mut self, line: &str) -> bool {
        if !event_invalidates_board(line) {
            return false;
        }
        let unavailable = serde_json::from_str::<Value>(line)
            .ok()
            .and_then(|value| {
                value
                    .get("kind")
                    .and_then(Value::as_str)
                    .map(|kind| kind == "unavailable")
            })
            .unwrap_or(false);
        if unavailable {
            !std::mem::replace(&mut self.unavailable, true)
        } else {
            self.unavailable = false;
            true
        }
    }
}

fn event_invalidates_board(line: &str) -> bool {
    let Ok(value) = serde_json::from_str::<Value>(line) else {
        return false;
    };
    if matches!(
        value.get("kind").and_then(Value::as_str),
        Some("snapshot") | Some("unavailable")
    ) {
        return true;
    }
    matches!(
        value.get("type").and_then(Value::as_str),
        Some("service.lifecycle")
            | Some("manager.catalog-reloaded")
            | Some("manager.stopped")
            | Some("operation.accepted")
            | Some("operation.updated")
    )
}

/// The rows of a successful `status --json`. A failed one still prints a JSON
/// object (`{"error":…}`), which must not read as a workspace with no services.
fn live_services(ok: bool, stdout: &str) -> Option<Vec<Service>> {
    if !ok {
        return None;
    }
    let file = serde_json::from_str::<StatusFile>(stdout).ok()?;
    // The daemon lists services in document order; re-sorting by state would
    // move a row every time its status changes.
    let services = file
        .services
        .into_iter()
        .map(|service| Service {
            id: service.id,
            state: service.actual_state,
        })
        .collect();
    Some(services)
}

fn load_board(machine: Option<&Machine>, root: &str) -> Board {
    let status = hearth(machine, Some(root), &["status", "--json"]);
    let urls = hearth(machine, Some(root), &["urls", "--json"]);
    let manager = hearth(machine, Some(root), &["manager", "status"]);
    let catalog_text = ["hearth.yaml", "hearth.yml"]
        .iter()
        .find_map(|name| match machine {
            None => std::fs::read_to_string(Path::new(root).join(name)).ok(),
            Some(machine) => ns_ui::read_remote(machine, &format!("{root}/{name}"), 1 << 20)
                .ok()
                .map(|bytes| String::from_utf8_lossy(&bytes).into_owned()),
        })
        .unwrap_or_default();
    let catalog = catalog::parse_catalog(&catalog_text);
    let (services, note) = match live_services(status.ok, &status.stdout) {
        Some(services) => (services, String::new()),
        None => (stopped_services(&catalog), status.text()),
    };
    let url_rows = serde_json::from_str::<UrlFile>(&urls.stdout)
        .map(|file| file.urls)
        .unwrap_or_default();
    let urls = url_rows
        .into_iter()
        .map(|row| UrlRow {
            visible: !row.requires_running || row.running,
            service: row.service,
            label: row.label,
            url: row.url,
        })
        .collect();
    let (daemon_up, port, daemon_note) =
        match serde_json::from_str::<ManagerStatus>(&manager.stdout) {
            Ok(info) if manager.ok => (true, info.port, String::new()),
            _ => (false, None, manager.text()),
        };
    // A stopped daemon is a normal state: the rows already show every service
    // stopped and the daemon badge tooltip says why, so `status` failing
    // with "manager is unavailable" must not raise a warning.
    let note = if daemon_up { note } else { String::new() };
    Board {
        services,
        urls,
        catalog,
        daemon_up,
        port,
        daemon_note,
        note,
        stamp: match machine {
            None => catalog_stamp(root),
            Some(_) => text_stamp(&catalog_text),
        },
        runtime: logbuf::runtime_in(&catalog_text, Path::new(root)),
    }
}

/// The other machine's catalog changed when its text did.
fn text_stamp(text: &str) -> Option<u64> {
    use std::hash::{DefaultHasher, Hash as _, Hasher as _};
    let mut hasher = DefaultHasher::new();
    text.hash(&mut hasher);
    (!text.is_empty()).then(|| hasher.finish())
}

fn catalog_stamp(root: &str) -> Option<u64> {
    for name in ["hearth.yaml", "hearth.yml"] {
        let Ok(meta) = std::fs::metadata(Path::new(root).join(name)) else {
            continue;
        };
        let Ok(modified) = meta.modified() else {
            continue;
        };
        if let Ok(since) = modified.duration_since(std::time::UNIX_EPOCH) {
            return Some(since.as_secs());
        }
    }
    None
}

struct SharedBoard {
    recipes: Vec<(String, String)>,
    instances: Vec<Instance>,
    smp_up: bool,
    catalog_error: Option<String>,
}

fn load_shared_board(machine: Option<&Machine>) -> SharedBoard {
    // `shared list` masks catalog secrets unless `--reveal`. Another machine's
    // secrets stay there: without the flag they arrive masked.
    let read = |args: &[&str]| {
        let args: Vec<&str> = args
            .iter()
            .copied()
            .filter(|arg| machine.is_none() || *arg != "--reveal")
            .collect();
        hearth(machine, None, &args)
    };
    let list = read(&["shared", "list", "--json", "--reveal"]);
    let installed = read(&shared_installed_args());
    let status = read(&shared_status_args());
    let mut instances = parse_instances(&installed.stdout);
    // `installed` is the local registry and still answers when smp is down.
    // `status` is the live view. A non-zero exit ("smp is not running") leaves
    // states empty so the pane can say Unknown.
    let smp_up = status.ok;
    if smp_up {
        merge_live_instances(&mut instances, parse_instances(&status.stdout));
    }
    apply_catalog_labels(&mut instances, &catalog_port_labels(&list.stdout));
    sort_instances(&mut instances);
    SharedBoard {
        recipes: parse_recipes(&list.stdout),
        instances,
        smp_up,
        catalog_error: (!list.ok).then(|| failure_message(&list.stdout, &list.text())),
    }
}

/// The message of a failed `--json` command, or its raw output.
fn failure_message(stdout: &str, output: &str) -> String {
    serde_json::from_str::<Value>(stdout)
        .ok()
        .and_then(|value| value["error"]["message"].as_str().map(str::to_string))
        .unwrap_or_else(|| output.trim().to_string())
}

fn parse_recipes(text: &str) -> Vec<(String, String)> {
    let Ok(value) = serde_json::from_str::<Value>(text) else {
        return Vec::new();
    };
    let Some(services) = value.get("services").and_then(|item| item.as_object()) else {
        return Vec::new();
    };
    let mut recipes = Vec::new();
    for (name, body) in services {
        if let Some(versions) = body.get("versions").and_then(|item| item.as_object()) {
            for version in versions.keys() {
                recipes.push((name.clone(), version.clone()));
            }
        }
    }
    recipes.sort();
    recipes
}

fn parse_instances(text: &str) -> Vec<Instance> {
    let Ok(value) = serde_json::from_str::<Value>(text) else {
        return Vec::new();
    };
    let Some(list) = value.get("instances").and_then(Value::as_array) else {
        return Vec::new();
    };
    let mut instances: Vec<Instance> = list
        .iter()
        .filter_map(|item| {
            let name = item.get("name").and_then(Value::as_str).unwrap_or("");
            let version = item.get("version").and_then(Value::as_str).unwrap_or("");
            if name.is_empty() || version.is_empty() {
                return None;
            }
            let attachments = item
                .get("attachments")
                .map(parse_attachments)
                .unwrap_or_default();
            Some(Instance {
                id: format!("{name}@{version}"),
                port: item
                    .get("port")
                    .and_then(Value::as_u64)
                    .filter(|port| *port > 0),
                extra_ports: item
                    .get("extraPorts")
                    .map(json_u64_list)
                    .unwrap_or_default(),
                extra_labels: recipe_labels(item),
                install: item
                    .get("installState")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
                install_error: json_opt_string(item, "installError"),
                actual: item
                    .get("state")
                    .and_then(|state| state.get("actualState"))
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
                attachments,
            })
        })
        .collect();
    sort_instances(&mut instances);
    instances
}

/// Live rows carry `actualState`. They do not carry attach dates, so a known
/// instance keeps the attachment list that `installed` already parsed.
fn merge_live_instances(installed: &mut Vec<Instance>, live: Vec<Instance>) {
    for live_row in live {
        match installed.iter_mut().find(|row| row.id == live_row.id) {
            Some(row) => {
                row.actual = live_row.actual;
                if row.port.is_none() {
                    row.port = live_row.port;
                }
                if row.extra_ports.is_empty() {
                    row.extra_ports = live_row.extra_ports;
                }
                if row.extra_labels.is_empty() {
                    row.extra_labels = live_row.extra_labels;
                }
                if live_row.install_error.is_some() {
                    row.install_error = live_row.install_error;
                }
                if !live_row.install.is_empty() {
                    row.install = live_row.install;
                }
            }
            None => installed.push(live_row),
        }
    }
}

fn sort_instances(instances: &mut [Instance]) {
    instances.sort_by(|left, right| left.id.cmp(&right.id));
}

fn recipe_labels(item: &Value) -> Vec<String> {
    item.get("recipe")
        .and_then(|recipe| recipe.get("extraPortLabels"))
        .map(json_strings)
        .unwrap_or_default()
}

fn catalog_port_labels(text: &str) -> HashMap<(String, String), Vec<String>> {
    let mut out = HashMap::new();
    let Ok(value) = serde_json::from_str::<Value>(text) else {
        return out;
    };
    let Some(services) = value.get("services").and_then(Value::as_object) else {
        return out;
    };
    for (name, body) in services {
        let Some(versions) = body.get("versions").and_then(Value::as_object) else {
            continue;
        };
        for (version, recipe) in versions {
            let labels = recipe
                .get("extraPortLabels")
                .map(json_strings)
                .unwrap_or_default();
            if !labels.is_empty() {
                out.insert((name.clone(), version.clone()), labels);
            }
        }
    }
    out
}

fn apply_catalog_labels(
    instances: &mut [Instance],
    labels: &HashMap<(String, String), Vec<String>>,
) {
    for instance in instances {
        if !instance.extra_labels.is_empty() {
            continue;
        }
        let Some((name, version)) = instance.id.split_once('@') else {
            continue;
        };
        let key = (name.to_string(), version.to_string());
        if let Some(found) = labels.get(&key) {
            instance.extra_labels.clone_from(found);
        }
    }
}

fn parse_attachments(value: &Value) -> Vec<Attachment> {
    let mut out = Vec::new();
    if let Some(map) = value.as_object() {
        for (project_id, body) in map {
            if let Some(item) = parse_attachment(project_id, body) {
                out.push(item);
            }
        }
    } else if let Some(list) = value.as_array() {
        for body in list {
            let project_id = body.get("projectId").and_then(Value::as_str).unwrap_or("");
            if let Some(item) = parse_attachment(project_id, body) {
                out.push(item);
            }
        }
    }
    out.sort_by(|left, right| {
        left.root
            .cmp(&right.root)
            .then_with(|| left.project_id.cmp(&right.project_id))
    });
    out
}

fn parse_attachment(project_id: &str, body: &Value) -> Option<Attachment> {
    if !body.is_object() {
        return None;
    }
    let root = json_opt_string(body, "projectRoot").unwrap_or_default();
    let id = if project_id.is_empty() {
        json_opt_string(body, "projectId").unwrap_or_default()
    } else {
        project_id.to_string()
    };
    if root.is_empty() && id.is_empty() {
        return None;
    }
    let connection = body.get("connection");
    Some(Attachment {
        project_id: id,
        root,
        attached_at: json_opt_string(body, "attachedAt").unwrap_or_default(),
        url: connection.and_then(|item| json_opt_string(item, "url")),
        env: connection.map(parse_env).unwrap_or_default(),
        error: json_opt_string(body, "error"),
    })
}

fn parse_env(connection: &Value) -> Vec<(String, String)> {
    let Some(env) = connection.get("env").and_then(Value::as_object) else {
        return Vec::new();
    };
    let mut pairs = Vec::new();
    for (key, value) in env {
        let Some(text) = json_scalar(value) else {
            continue;
        };
        pairs.push((key.clone(), text));
    }
    pairs.sort_by(|left, right| left.0.cmp(&right.0));
    pairs
}

fn json_opt_string(value: &Value, key: &str) -> Option<String> {
    value
        .get(key)
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|text| !text.is_empty())
        .map(str::to_string)
}

fn json_scalar(value: &Value) -> Option<String> {
    match value {
        Value::String(text) => Some(text.clone()),
        Value::Number(number) => Some(number.to_string()),
        Value::Bool(flag) => Some(flag.to_string()),
        _ => None,
    }
}

fn json_strings(value: &Value) -> Vec<String> {
    value
        .as_array()
        .map(|items| {
            items
                .iter()
                .filter_map(Value::as_str)
                .filter(|text| !text.is_empty())
                .map(str::to_string)
                .collect()
        })
        .unwrap_or_default()
}

fn json_u64_list(value: &Value) -> Vec<u64> {
    value
        .as_array()
        .map(|items| {
            items
                .iter()
                .filter_map(Value::as_u64)
                .filter(|port| *port > 0)
                .collect()
        })
        .unwrap_or_default()
}

fn group_recipes(recipes: &[(String, String)]) -> Vec<RecipeGroup> {
    let mut groups: Vec<RecipeGroup> = Vec::new();
    for (name, version) in recipes {
        if let Some(group) = groups.iter_mut().find(|group| group.name == *name) {
            if !group.versions.iter().any(|item| item == version) {
                group.versions.push(version.clone());
            }
        } else {
            groups.push(RecipeGroup {
                name: name.clone(),
                versions: vec![version.clone()],
            });
        }
    }
    for group in &mut groups {
        group.versions.sort();
    }
    groups.sort_by(|left, right| left.name.cmp(&right.name));
    groups
}

fn recipe_index(recipes: &[(String, String)], name: &str, version: &str) -> Option<usize> {
    recipes
        .iter()
        .position(|(item_name, item_version)| item_name == name && item_version == version)
}

/// Reference split used by tests; the render path reads the shared cache.
#[cfg(test)]
fn split_instances(instances: &[Instance]) -> (Vec<usize>, Vec<usize>) {
    let mut in_use = Vec::new();
    let mut idle = Vec::new();
    for (index, instance) in instances.iter().enumerate() {
        if instance.attachments.is_empty() {
            idle.push(index);
        } else {
            in_use.push(index);
        }
    }
    (in_use, idle)
}

/// `port 43721 · console 43722`. A missing label reads `port 2`, `port 3`, …
fn port_line(port: Option<u64>, extras: &[u64], labels: &[String]) -> String {
    let mut parts = Vec::new();
    if let Some(port) = port {
        parts.push(format!("port {port}"));
    }
    for (index, extra) in extras.iter().enumerate() {
        let label = labels
            .get(index)
            .map(String::as_str)
            .filter(|label| !label.is_empty())
            .map(str::to_string)
            .unwrap_or_else(|| format!("port {}", index + 2));
        parts.push(format!("{label} {extra}"));
    }
    parts.join(" · ")
}

fn display_instance_state(actual: &str, id: &str, jobs: &[InFlight], smp_up: bool) -> String {
    let shown = instance_state(actual, id, jobs);
    if !shown.is_empty() {
        shown.to_string()
    } else if smp_up {
        "—".into()
    } else {
        "Unknown".into()
    }
}

fn install_pending(id: &str, jobs: &[InFlight]) -> bool {
    jobs.iter()
        .any(|job| job.shared && job.target == id && job.label.starts_with("Installing"))
}

fn shared_daemon_pending(jobs: &[InFlight]) -> bool {
    jobs.iter()
        .any(|job| job.shared && job.daemon && job.target == "shared daemon")
}

fn env_is_secret(key: &str) -> bool {
    let key = key.to_ascii_uppercase();
    key.contains("SECRET") || key.contains("PASSWORD") || key.contains("TOKEN")
}

/// Masked text for the pane. Copy buttons pass `value` through unchanged.
fn env_shown(key: &str, value: &str) -> String {
    if env_is_secret(key) {
        format!("{key}=••••••")
    } else {
        format!("{key}={value}")
    }
}

fn hearth_yaml_entry(name: &str, version: &str) -> String {
    format!("shared:\n  {name}: \"{version}\"")
}

fn attach_date(value: &str) -> &str {
    value
        .split(['T', ' '])
        .next()
        .filter(|part| !part.is_empty())
        .unwrap_or(value)
}

fn counted(count: usize, noun: &str) -> String {
    let plural = if count == 1 { "" } else { "s" };
    format!("{count} {noun}{plural}")
}

fn workspace_count(count: usize) -> String {
    counted(count, "workspace")
}

fn shared_summary(recipes: usize, instances: usize) -> String {
    format!(
        "{} · {}",
        counted(recipes, "recipe"),
        counted(instances, "instance")
    )
}

fn show_install(install: &str) -> bool {
    !install.is_empty() && install != "installed"
}

fn loss_sentence(count: usize, tail: &str) -> String {
    match count {
        0 => "No workspace uses it.".into(),
        1 => format!("1 workspace loses it{tail}"),
        n => format!("{n} workspaces lose it{tail}"),
    }
}

fn stop_tip(id: &str, count: usize) -> String {
    format!(
        "Stop {id}. {}",
        loss_sentence(count, " until it starts again.")
    )
}

fn start_tip(id: &str) -> String {
    format!("Start {id}. This can start the shared daemon, then start the instance.")
}

fn restart_tip(id: &str, count: usize) -> String {
    format!(
        "Restart {id}. It stops, then starts. {}",
        loss_sentence(count, " until it is back.")
    )
}

fn remove_tip(id: &str, count: usize) -> String {
    format!(
        "Remove {id}. The instance leaves this machine. {}",
        loss_sentence(count, ".")
    )
}

fn path_block(instance: &Instance) -> String {
    instance
        .attachments
        .iter()
        .map(|item| ns_ui::display_path(&item.root))
        .collect::<Vec<_>>()
        .join("\n")
}

fn stop_confirm(instance: &Instance) -> String {
    if instance.attachments.is_empty() {
        "No workspace uses this instance.".into()
    } else {
        format!(
            "{}\n{}",
            loss_sentence(instance.attachments.len(), " until it starts again."),
            path_block(instance)
        )
    }
}

fn remove_confirm(instance: &Instance) -> String {
    if instance.attachments.is_empty() {
        "The instance leaves this machine. No workspace uses this instance.".into()
    } else {
        format!(
            "The instance leaves this machine.\n{}",
            path_block(instance)
        )
    }
}

fn root_key(path: &str) -> &str {
    let trimmed = path.trim_end_matches('/');
    if trimmed.is_empty() { path } else { trimmed }
}

fn find_workspace(workspaces: &[store::Workspace], root: &str) -> Option<usize> {
    let want = root_key(root);
    workspaces
        .iter()
        .position(|row| root_key(&row.path) == want)
}

/// Catalog rows for a daemon that did not return status JSON. `stopped` is the
/// same stand-in the previous window used when a catalog id had no live row.
fn stopped_services(catalog: &Catalog) -> Vec<Service> {
    offline_ids(catalog)
        .into_iter()
        .map(|id| Service {
            id,
            state: "stopped".into(),
        })
        .collect()
}

/// Live rows show Stop. Everything else, including a failed or externally owned
/// row, shows Start in that same slot.
fn service_shows_stop(state: &str) -> bool {
    matches!(
        state,
        "queued-start"
            | "preparing"
            | "starting"
            | "running"
            | "running-unready"
            | "ready"
            | "stopping"
    )
}

fn inflight(verb: &'static str, target: &str, ids: Vec<String>, daemon: bool) -> InFlight {
    InFlight {
        id: 0,
        label: action_label(verb, target),
        verb,
        target: target.to_string(),
        ids,
        daemon,
        root: None,
        clear_after: None,
        shared: false,
    }
}

fn action_label(verb: &str, target: &str) -> String {
    let verb = match verb {
        "stop" => "Stopping",
        "restart" => "Restarting",
        _ => "Starting",
    };
    format!("{verb} {target}…")
}

fn pending_state_for(verb: &str) -> &'static str {
    match verb {
        "stop" => "stopping",
        "restart" => "restarting",
        _ => "starting",
    }
}

/// One id stays itself, including a group name. `all` and a bulk list read as every service.
fn action_target(ids: &[String]) -> String {
    if ids.len() == 1 && ids[0] != "all" {
        ids[0].clone()
    } else {
        "all services".into()
    }
}

/// Group names expand to their leaves. Disabled rows and unknown ids stay out.
fn affected_ids(
    targets: &[String],
    groups: &[(String, Vec<String>)],
    disabled: &[String],
    services: &[Service],
) -> Vec<String> {
    let mut out = Vec::new();
    for target in targets {
        let members = if groups.iter().any(|(name, _)| name == target) {
            expand(target, groups)
        } else {
            vec![target.clone()]
        };
        for member in members {
            if disabled.iter().any(|item| item == &member) {
                continue;
            }
            if services.iter().any(|service| service.id == member)
                && !out.iter().any(|item| item == &member)
            {
                out.push(member);
            }
        }
    }
    out
}

fn stopping_service_ids(services: &[Service], disabled: &[String]) -> Vec<String> {
    services
        .iter()
        .filter(|service| {
            service_shows_stop(&service.state) && !disabled.iter().any(|item| item == &service.id)
        })
        .map(|service| service.id.clone())
        .collect()
}

/// A workspace job with no recorded root still counts. Callers pass `None`
/// when the board is the shared registry or a test flight has no folder yet.
fn same_board(job: &InFlight, shared: bool, root: Option<&str>) -> bool {
    if job.shared != shared {
        return false;
    }
    if shared {
        return true;
    }
    match root {
        None => true,
        Some(root) => job.root.as_deref().is_none_or(|job_root| job_root == root),
    }
}

fn job_is_all(job: &InFlight) -> bool {
    job.target == "all services" || job.target == "all" || job.ids.iter().any(|id| id == "all")
}

fn board_has_job(jobs: &[InFlight], shared: bool, root: Option<&str>) -> bool {
    jobs.iter().any(|job| same_board(job, shared, root))
}

/// A daemon command or an "all" command blocks every target on its board.
/// Anything else blocks only the ids it marks, plus its own target name.
fn action_blocked(jobs: &[InFlight], targets: &[&str], shared: bool, root: Option<&str>) -> bool {
    jobs.iter().any(|job| {
        if !same_board(job, shared, root) {
            return false;
        }
        if job.daemon || job_is_all(job) {
            return true;
        }
        targets
            .iter()
            .any(|target| job.target == *target || job.ids.iter().any(|id| id == *target))
    })
}

fn flight_conflicts(jobs: &[InFlight], next: &InFlight) -> bool {
    let root = next.root.as_deref();
    if next.daemon || job_is_all(next) {
        return board_has_job(jobs, next.shared, root);
    }
    let mut targets = Vec::with_capacity(1 + next.ids.len());
    targets.push(next.target.as_str());
    for id in &next.ids {
        targets.push(id.as_str());
    }
    action_blocked(jobs, &targets, next.shared, root)
}

fn remove_job(jobs: &mut Vec<InFlight>, id: u64) {
    jobs.retain(|job| job.id != id);
}

/// Drop marks whose command finished at or before `generation` on one board.
/// The other board, and commands still running, stay.
fn clear_applied(jobs: &mut Vec<InFlight>, generation: u64, shared: bool) {
    jobs.retain(|job| {
        if job.shared != shared {
            return true;
        }
        !matches!(job.clear_after, Some(mark) if mark <= generation)
    });
}

fn row_state<'a>(actual: &'a str, id: &str, jobs: &[InFlight], root: Option<&str>) -> &'a str {
    match jobs
        .iter()
        .rev()
        .find(|job| same_board(job, false, root) && job.ids.iter().any(|item| item == id))
    {
        Some(job) => pending_state_for(job.verb),
        None => actual,
    }
}

fn row_marked(id: &str, jobs: &[InFlight], root: Option<&str>) -> bool {
    jobs.iter()
        .any(|job| same_board(job, false, root) && job.ids.iter().any(|item| item == id))
}

/// A shared flight names the instance in `target` and leaves `ids` empty.
/// Daemon flights and workspace flights stay out of the instance row.
fn instance_marked(id: &str, jobs: &[InFlight]) -> bool {
    jobs.iter()
        .any(|job| job.shared && !job.daemon && job.target == id)
}

fn instance_state<'a>(actual: &'a str, id: &str, jobs: &[InFlight]) -> &'a str {
    match jobs
        .iter()
        .rev()
        .find(|job| job.shared && !job.daemon && job.target == id)
    {
        Some(job) => pending_state_for(job.verb),
        None => actual,
    }
}

/// A finished command refreshes the board. Only a failure is worth a dialog.
fn failure_notice(report: &Report) -> Option<String> {
    let text = report.text.trim();
    if report.ok || text.is_empty() {
        None
    } else {
        Some(text.to_string())
    }
}

/// Accent status text. One command names itself. Several that share a verb
/// read as "Restarting api, web…". A plain reload says Working.
fn busy_status(jobs: &[InFlight], busy: bool) -> String {
    match jobs {
        [] if busy => "Working".into(),
        [] => "Ready".into(),
        [job] => job.label.clone(),
        many => summarise_jobs(many),
    }
}

fn summarise_jobs(jobs: &[InFlight]) -> String {
    let newest = &jobs[jobs.len() - 1];
    let uniform = jobs
        .iter()
        .all(|job| job.verb == newest.verb && job.label == action_label(job.verb, &job.target));
    if !uniform {
        return newest.label.clone();
    }
    let verb = match newest.verb {
        "stop" => "Stopping",
        "restart" => "Restarting",
        _ => "Starting",
    };
    let mut names: Vec<&str> = Vec::new();
    for job in jobs {
        if !names.contains(&job.target.as_str()) {
            names.push(job.target.as_str());
        }
    }
    let shown = if names.len() > 3 { &names[..3] } else { &names };
    format!("{verb} {}…", shown.join(", "))
}

/// First line is the dialog title. Further lines are the detail. Blank text is skipped.
/// `svc:<verb>:<id>` from a palette row. The id may itself contain colons
/// (`postgres@16.4` does not, but a group name could), so only the first two
/// separators split. Anything else, or an unknown verb, is not a command.
fn parse_service_command(value: &str) -> Option<(&str, &str)> {
    let rest = value.strip_prefix("svc:")?;
    let (verb, id) = rest.split_once(':')?;
    if id.is_empty() || !matches!(verb, "start" | "stop" | "restart" | "log") {
        return None;
    }
    Some((verb, id))
}

/// True when the folder on screen is no longer the folder being opened.
fn workspace_root_changed(previous: Option<&str>, next: Option<&str>) -> bool {
    previous != next
}

/// Service counts for the rows on screen. Disabled services the list hides are
/// counted apart, so the totals match what the user can see.
#[derive(Debug, Default, PartialEq, Eq)]
struct Counts {
    ready: usize,
    stopped: usize,
    failed: usize,
    hidden: usize,
}

fn count_services(services: &[Service], disabled: &[String], hide_disabled: bool) -> Counts {
    let mut counts = Counts::default();
    for service in services {
        if hide_disabled && disabled.iter().any(|item| item == &service.id) {
            counts.hidden += 1;
            continue;
        }
        match service.state.as_str() {
            "ready" | "running" | "running-unready" => counts.ready += 1,
            "failed" | "crashed" => counts.failed += 1,
            _ => counts.stopped += 1,
        }
    }
    counts
}

/// `viclass · 10 ready · 1 stopped`. Failures get their own badge in the status
/// bar, so they are left out of the text.
fn scope_text(workspace: &str, counts: &Counts) -> String {
    let mut text = format!(
        "{workspace} · {} ready · {} stopped",
        counts.ready, counts.stopped
    );
    if counts.hidden > 0 {
        text.push_str(&format!(" · {} disabled hidden", counts.hidden));
    }
    text
}

/// `hearth workspaces list --json` on another machine: folders and their trust.
fn parse_workspaces(text: &str) -> Vec<(String, bool)> {
    let value: Value = serde_json::from_str(text).unwrap_or_default();
    let rows = value["workspaces"].as_array().cloned().unwrap_or_default();
    rows.iter()
        .filter_map(|row| Some((row["path"].as_str()?.to_string(), row["trusted"] == true)))
        .filter(|(path, _)| path.starts_with('/'))
        .collect()
}

/// The real path of a folder on `machine` that holds a `hearth.yaml`.
fn remote_folder(machine: &Machine, typed: &str) -> Result<String, String> {
    const FIND: &str = r#"case "$1" in
"~") d=$HOME ;;
"~/"*) d="$HOME/${1#??}" ;;
/*) d=$1 ;;
*) echo "Path must be an absolute folder." >&2; exit 1 ;;
esac
cd "$d" 2>/dev/null || { echo "Folder does not exist: $1" >&2; exit 1; }
for f in hearth.yaml hearth.yml hearth.json; do [ -f "$f" ] && { pwd -P; exit 0; }; done
echo "No hearth.yaml in $1" >&2; exit 1"#;
    let out = ns_ui::remote_script(machine, FIND, &[typed.trim()])
        .map_err(|error| format!("{error} ({machine})"))?;
    let path = String::from_utf8_lossy(&out)
        .trim_end_matches('\n')
        .to_string();
    if path.starts_with('/') && !path.contains(char::is_control) {
        Ok(path)
    } else {
        Err(format!(
            "{machine} answered with a path that cannot be used."
        ))
    }
}

/// What the picker asks of another machine. 0.32.0 is the oldest `hearth`
/// this window was tested with over SSH.
const REMOTE: ns_ui::RemoteTool = ns_ui::RemoteTool {
    tool: "hearth",
    least: "0.32.0",
    text: |text| text,
};

/// Shows `machine` in the main window: a new view, so nothing of the old one
/// can reach it.
fn open_machine(machine: Option<Machine>, window: &mut Window, cx: &mut gpui::App) {
    let title = ns_ui::window_title("Hearth");
    window.set_window_title(&match &machine {
        Some(machine) => format!("{title} — {machine}"),
        None => title.to_string(),
    });
    ns_ui::replace_view(window, cx, |window, cx| {
        HearthWindow::new_on(machine, window, cx)
    });
}

fn main() {
    ns_ui::use_tint(ns_ui::Tint::Hearth);
    #[cfg(feature = "devtools")]
    ns_ui::open_dev("Hearth", HearthWindow::new);
    #[cfg(not(feature = "devtools"))]
    ns_ui::open("Hearth", HearthWindow::new);
}

/// Names `dev` handles. `spec()` lists these, and the match fallthrough checks them.
#[cfg(feature = "devtools")]
const DEV_COMMANDS: &[&str] = &[
    "workspace",
    "service",
    "fold",
    "mock",
    "pane",
    "nav",
    "shared",
    "panel",
    "overlay",
    "input",
    "where",
    "key",
    "theme",
    "state",
    "perf",
];

#[cfg(feature = "devtools")]
struct HearthSelection<'a> {
    index: usize,
    path: Option<&'a str>,
}

#[cfg(feature = "devtools")]
struct HearthDevState<'a> {
    workspace: Option<&'a str>,
    pane: &'a str,
    services: usize,
    log_lines: usize,
    log_following: bool,
    body_width: f32,
    log_bottom: f32,
    /// Messages of the failures on screen.
    failures: &'a [String],
    dialog: Option<&'a str>,
    palette: bool,
    settings: bool,
    show_log: bool,
    screen: &'a str,
    selection: Option<HearthSelection<'a>>,
    busy: bool,
}

#[cfg(feature = "devtools")]
fn hearth_state_value(state: &HearthDevState<'_>) -> serde_json::Value {
    let selection = state.selection.as_ref().map(|item| {
        serde_json::json!({
            "index": item.index,
            "path": item.path,
        })
    });
    serde_json::json!({
        "workspace": state.workspace,
        "pane": state.pane,
        "services": state.services,
        "logLines": state.log_lines,
        "logFollowing": state.log_following,
        "bodyWidth": state.body_width,
        "logBottom": state.log_bottom,
        "failures": state.failures,
        "dialog": state.dialog,
        "palette": state.palette,
        "settings": state.settings,
        "showLog": state.show_log,
        "screen": state.screen,
        "selection": selection,
        "busy": state.busy,
    })
}

#[cfg(feature = "devtools")]
fn hearth_state_schema() -> serde_json::Value {
    ns_ui::state_schema(
        serde_json::json!({
            "workspace": {"type": ["string", "null"]},
            "pane": {"type": "string", "enum": ["workspaces", "shared"]},
            "services": {"type": "integer", "minimum": 0},
            "logLines": {"type": "integer", "minimum": 0},
            "logFollowing": {"type": "boolean", "description": "The log stays at its newest line."},
            "bodyWidth": {"type": "number", "description": "Width of the board column, as drawn."},
            "logBottom": {"type": "number", "description": "Lower edge of the log in window points."},
            "failures": {"type": "array", "items": {"type": "string"}},
            "dialog": {"type": ["string", "null"], "description": "Title of the open confirmation."},
            "palette": {"type": "boolean"},
            "settings": {"type": "boolean"},
            "showLog": {"type": "boolean", "description": "A narrow window shows the log instead of the board."}
        }),
        &[
            "workspace",
            "pane",
            "services",
            "logLines",
            "logFollowing",
            "bodyWidth",
            "logBottom",
        ],
    )
}

#[cfg(feature = "devtools")]
fn dev_commands() -> Vec<ns_ui::DevCommand> {
    vec![
        ns_ui::DevCommand::new("workspace", "Open the workspace at an index.", true).arg(
            "index",
            "integer",
            true,
            "Index into the workspace list.",
        ),
        ns_ui::DevCommand::new("service", "Select a service and open its log.", true).arg(
            "id",
            "string",
            true,
            "Service id.",
        ),
        ns_ui::DevCommand::new("fold", "Fold or unfold a service group.", true).arg(
            "group",
            "string",
            true,
            "Group name.",
        ),
        ns_ui::DevCommand::new(
            "mock",
            "Repaint one service row in memory. Runs no CLI command.",
            true,
        )
        .arg("id", "string", true, "Service id.")
        .arg(
            "state",
            "string",
            false,
            "Row state to paint. Default \"failed\".",
        ),
        ns_ui::DevCommand::new(
            "pane",
            "Switch the sidebar between workspaces and shared.",
            true,
        )
        .arg("name", "string", true, "\"workspaces\" or \"shared\"."),
        ns_ui::DevCommand::new("nav", "Close settings and the narrow window's log.", true),
        ns_ui::DevCommand::new("shared", "Select a row of the shared list.", true).arg(
            "index",
            "integer",
            true,
            "Instances in list order, then recipes.",
        ),
        ns_ui::DevCommand::new("panel", "Open or close the settings page.", true).arg(
            "name",
            "string",
            true,
            "\"settings\" or \"none\".",
        ),
        ns_ui::DevCommand::new(
            "overlay",
            "Show an overlay with sample text, to check its layout.",
            true,
        )
        .arg(
            "name",
            "string",
            true,
            "\"confirm\", \"palette\", \"toast\", \"update\", \"loading\" or \"none\".",
        ),
        ns_ui::DevCommand::new("input", "Move, click, drag, or wheel inside the window.", true)
            .arg("kind", "string", true, "\"move\", \"click\", \"drag\" or \"wheel\".")
            .arg("x", "number", true, "Window points from the left.")
            .arg("y", "number", true, "Window points from the top.")
            .arg("to_x", "number", false, "End of a drag.")
            .arg("to_y", "number", false, "End of a drag.")
            .arg("dy", "number", false, "Wheel distance; positive scrolls back.")
            .arg("cmd", "boolean", false, "Hold Command."),
        ns_ui::DevCommand::new("where", "Where a marked control was last drawn.", false).arg(
            "name",
            "string",
            true,
            "Such as row:web, service-run:web, restart-daemon, log-latest, forget.",
        ),
        ns_ui::DevCommand::new("key", "Press a key inside the app, not through the OS.", true).arg(
            "key",
            "string",
            true,
            "Such as tab, shift-tab, down, enter, escape, cmd-k.",
        ),
        ns_ui::DevCommand::new(
            "theme",
            "Switch light or dark for this run without saving it.",
            true,
        )
        .arg("light", "boolean", true, "true for light."),
        ns_ui::DevCommand::new("state", "Read the window.", false),
        ns_ui::DevCommand::new(
            "perf",
            "Time in-memory forced draws; writes hearth-perf-<label>.json in the temp dir. Reuses the loaded board and log.",
            true,
        )
        .arg("label", "string", false, "Report name (letters, digits, - or _). Default run.")
        .arg("frames", "integer", false, "Frames per scenario, 1–1000. Default 60."),
    ]
}

/// A listed command with no match arm is a bug. Anything else is unknown.
#[cfg(feature = "devtools")]
fn reject_unknown(command: &str) -> String {
    if DEV_COMMANDS.contains(&command) {
        format!("command \"{command}\" is listed but has no handler")
    } else {
        ns_ui::unknown_command(command)
    }
}

#[cfg(feature = "devtools")]
impl ns_ui::DevControl for HearthWindow {
    fn spec() -> ns_ui::DevSpec {
        ns_ui::DevSpec {
            commands: dev_commands(),
            state_schema: hearth_state_schema(),
        }
    }

    fn dev(
        &mut self,
        command: &str,
        args: &serde_json::Value,
        cx: &mut gpui::Context<Self>,
    ) -> Result<serde_json::Value, String> {
        match command {
            // `workspace index=1`, `service id=fe`, `fold group=core`, `state`.
            "workspace" => {
                let index = args
                    .get("index")
                    .and_then(serde_json::Value::as_u64)
                    .ok_or("workspace needs index=")? as usize;
                if index >= self.workspaces.len() {
                    return Err(format!("no workspace {index}"));
                }
                self.settings_open = false;
                self.select_workspace(index, cx);
                Ok(serde_json::json!({ "selected": index }))
            }
            "service" => {
                let id = args
                    .get("id")
                    .and_then(serde_json::Value::as_str)
                    .ok_or("service needs id=")?;
                let index = self
                    .services
                    .iter()
                    .position(|service| service.id == id)
                    .ok_or_else(|| format!("no service {id}"))?;
                self.selected_service = Some(index);
                self.open_log(cx);
                self.settings_open = false;
                self.show_log = true;
                cx.notify();
                Ok(serde_json::json!({ "selected": id }))
            }
            "fold" => {
                let group = args
                    .get("group")
                    .and_then(serde_json::Value::as_str)
                    .ok_or("fold needs group=")?
                    .to_string();
                if !self.collapsed.remove(&group) {
                    self.collapsed.insert(group);
                }
                cx.notify();
                Ok(serde_json::json!({ "collapsed": self.collapsed.len() }))
            }
            // Dev only: repaint one row in memory as another state, to check the
            // failed styling. Runs no CLI command; the next status read replaces it.
            "mock" => {
                let id = args
                    .get("id")
                    .and_then(serde_json::Value::as_str)
                    .ok_or("mock needs id=")?;
                let state = args
                    .get("state")
                    .and_then(serde_json::Value::as_str)
                    .unwrap_or("failed");
                let service = self
                    .services
                    .iter_mut()
                    .find(|service| service.id == id)
                    .ok_or_else(|| format!("no service {id}"))?;
                service.state = state.to_string();
                self.board_cache_dirty = true;
                cx.notify();
                Ok(serde_json::json!({ "id": id, "state": state }))
            }
            // `pane name=workspaces|shared`: the sidebar tab. Reads only.
            "pane" => {
                let pane = match args.get("name").and_then(serde_json::Value::as_str) {
                    Some("shared") => Pane::Shared,
                    Some("workspaces") => Pane::Workspaces,
                    _ => return Err("pane needs name=workspaces|shared".into()),
                };
                self.set_pane(pane, cx);
                Ok(serde_json::json!({ "pane": args.get("name") }))
            }
            "shared" => {
                let index = args
                    .get("index")
                    .and_then(serde_json::Value::as_u64)
                    .ok_or("shared needs index=")? as usize;
                if self.pane != Pane::Shared || index >= self.instances.len() + self.recipes.len() {
                    return Err(format!("no shared row {index}"));
                }
                self.set_shared_cursor(index, cx);
                Ok(serde_json::json!({ "row": index }))
            }
            "nav" => {
                self.settings_open = false;
                self.show_log = false;
                cx.notify();
                Ok(serde_json::json!({ "pane": "nav" }))
            }
            "panel" => {
                self.settings_open = match args.get("name").and_then(serde_json::Value::as_str) {
                    Some("settings") => true,
                    Some("none") => false,
                    _ => return Err("panel needs name=settings|none".into()),
                };
                cx.notify();
                Ok(serde_json::json!({ "panel": args.get("name") }))
            }
            // Layout checks only: the confirmation carries no action.
            "overlay" => {
                match args.get("name").and_then(serde_json::Value::as_str) {
                    Some("confirm") => self.ask_for(
                        "Restart the shared daemon?",
                        "Instances keep running. Other workspaces are attached to it: \
                         acme-learning-platform-monorepo, acme-docs.",
                        "Restart",
                        true,
                        Pending::Sample,
                        cx,
                    ),
                    Some("palette") => self.toggle_palette(cx),
                    Some("toast") => self.warning(
                        "Could not start realtime-notification-dispatcher: port 8080 is held.",
                        cx,
                    ),
                    Some("update") => self.sample_update(),
                    Some("loading") => self.board_pending = true,
                    Some("none") => {
                        self.dialog = None;
                        self.dialogs.clear();
                        self.palette_open = false;
                        self.palette = None;
                        self.failures.clear();
                        self.update = None;
                        self.board_pending = false;
                        self.in_window(cx, |_, window, cx| window.close_all_dialogs(cx));
                    }
                    _ => {
                        return Err(
                            "overlay needs name=confirm|palette|toast|update|loading|none".into(),
                        );
                    }
                }
                cx.notify();
                Ok(serde_json::json!({ "overlay": args.get("name") }))
            }
            "input" => {
                devinput::mouse(self.window, args, cx)?;
                Ok(serde_json::json!({ "sent": true }))
            }
            "where" => {
                let name = args
                    .get("name")
                    .and_then(serde_json::Value::as_str)
                    .ok_or("where needs name=")?;
                let (x, y) =
                    devinput::marked(name).ok_or_else(|| format!("nothing drawn as {name}"))?;
                Ok(serde_json::json!({ "x": x, "y": y }))
            }
            "key" => {
                let key = args
                    .get("key")
                    .and_then(serde_json::Value::as_str)
                    .ok_or("key needs key=")?;
                devinput::key(self.window, key, cx)?;
                Ok(serde_json::json!({ "key": key }))
            }
            // The saved preference stays: a check must not change the user's.
            "theme" => {
                let light = args
                    .get("light")
                    .and_then(serde_json::Value::as_bool)
                    .ok_or("theme needs light=")?;
                self.light = light;
                ns_ui::set_light(light);
                ns_ui::apply_kit_theme(light, cx);
                cx.notify();
                Ok(serde_json::json!({ "light": light }))
            }
            "state" => {
                let workspace = self.root();
                let screen = if self.pane == Pane::Workspaces {
                    "workspaces"
                } else {
                    "shared"
                };
                let selection = self.selected.map(|index| HearthSelection {
                    index,
                    path: self.workspaces.get(index).map(|row| row.path.as_str()),
                });
                let busy = self.busy
                    || self.board_pending
                    || !self.inflight.is_empty()
                    || self.pending.is_some()
                    || self.log_loading
                    || self.log_refreshing;
                Ok(hearth_state_value(&HearthDevState {
                    workspace: workspace.as_deref(),
                    pane: screen,
                    services: self.services.len(),
                    log_lines: self.log.lines(),
                    log_following: self.log.view.read(cx).is_following(),
                    body_width: ns_ui::probed_width("board").unwrap_or(0.),
                    log_bottom: self.log_bottom.get(),
                    failures: &self.failures,
                    dialog: self.dialog.as_ref().map(|dialog| dialog.title.as_str()),
                    palette: self.palette_open,
                    settings: self.settings_open,
                    show_log: self.show_log,
                    screen,
                    selection,
                    busy,
                }))
            }
            "perf" => {
                let (label, frames) = perf::args(args)?;
                perf::start(self, &label, frames, cx)
            }
            other => Err(reject_unknown(other)),
        }
    }
}

#[cfg(all(test, feature = "devtools"))]
mod dev_contract_tests {
    use super::{
        DEV_COMMANDS, HearthDevState, HearthSelection, HearthWindow, hearth_state_value,
        reject_unknown,
    };
    use ns_ui::DevControl;

    #[test]
    fn spec_names_match_the_command_list() {
        let spec = HearthWindow::spec();
        let names: Vec<&str> = spec
            .commands
            .iter()
            .map(|command| command.name.as_str())
            .collect();
        assert_eq!(names, DEV_COMMANDS);
    }

    #[test]
    fn an_unlisted_command_points_at_help() {
        assert_eq!(reject_unknown("nope"), ns_ui::unknown_command("nope"));
        assert!(reject_unknown("state").contains("listed"));
    }

    #[test]
    fn argument_kinds_are_protocol_kinds() {
        for command in HearthWindow::spec().commands {
            for arg in command.args {
                assert!(
                    ns_ui::ARG_KINDS.contains(&arg.kind.as_str()),
                    "{} {}",
                    command.name,
                    arg.kind
                );
            }
        }
    }

    #[test]
    fn state_schema_requires_the_contract_keys() {
        let schema = HearthWindow::spec().state_schema;
        assert_eq!(
            schema["$schema"],
            "https://json-schema.org/draft/2020-12/schema"
        );
        assert_eq!(schema["type"], "object");
        let required = schema["required"].as_array().expect("required");
        for key in ["protocol", "app", "screen", "selection", "busy"] {
            assert!(required.iter().any(|item| item == key), "{key}");
        }
    }

    #[test]
    fn a_fixture_state_keeps_old_keys_and_the_contract() {
        let stamped = ns_ui::stamp_state(
            hearth_state_value(&HearthDevState {
                workspace: Some("/work"),
                pane: "workspaces",
                services: 3,
                log_lines: 4,
                log_following: true,
                body_width: 640.,
                log_bottom: 600.,
                failures: &[],
                dialog: None,
                palette: false,
                settings: false,
                show_log: false,
                screen: "workspaces",
                selection: Some(HearthSelection {
                    index: 1,
                    path: Some("/work"),
                }),
                busy: true,
            }),
            "hearth",
        );
        assert_eq!(stamped["workspace"], "/work");
        assert_eq!(stamped["pane"], "workspaces");
        assert_eq!(stamped["services"], 3);
        assert_eq!(stamped["logLines"], 4);
        assert_eq!(stamped["logFollowing"], true);
        assert_eq!(stamped["screen"], "workspaces");
        assert_eq!(stamped["selection"]["index"], 1);
        assert_eq!(stamped["selection"]["path"], "/work");
        assert_eq!(stamped["busy"], true);
        assert_eq!(stamped["protocol"], 1);
        assert_eq!(stamped["app"], "hearth");

        let empty = ns_ui::stamp_state(
            hearth_state_value(&HearthDevState {
                workspace: None,
                pane: "shared",
                services: 0,
                log_lines: 0,
                log_following: true,
                body_width: 640.,
                log_bottom: 600.,
                failures: &[],
                dialog: None,
                palette: false,
                settings: false,
                show_log: false,
                screen: "shared",
                selection: None,
                busy: false,
            }),
            "hearth",
        );
        assert!(empty["workspace"].is_null());
        assert!(empty["selection"].is_null());
        assert_eq!(empty["screen"], "shared");
        assert_eq!(empty["busy"], false);
    }
}

#[cfg(test)]
mod service_action_tests {
    use super::{
        Board, Catalog, Counts, DaemonDotTone, EventGate, InFlight, Report, Service, Tone,
        action_blocked, action_label, action_target, affected_ids, board_status, busy_status,
        clear_applied, count_services, daemon_dot_tone, daemon_tooltip, event_invalidates_board,
        failure_notice, inflight, instance_marked, instance_state, parse_service_command,
        read_event, remove_job, row_marked, row_state, scope_text, service_shows_stop, state_label,
        state_tone, stopping_service_ids, workspace_root_changed, workspace_status_text,
    };

    #[test]
    fn a_palette_service_command_splits_verb_from_id() {
        assert_eq!(
            parse_service_command("svc:restart:api"),
            Some(("restart", "api"))
        );
        assert_eq!(
            parse_service_command("svc:log:web:blue"),
            Some(("log", "web:blue")),
            "only the first two separators split"
        );
        assert_eq!(parse_service_command("svc:delete:api"), None);
        assert_eq!(parse_service_command("svc:stop:"), None);
        assert_eq!(parse_service_command("act:refresh"), None);
    }

    #[test]
    fn daemon_events_only_invalidate_authoritative_board_changes() {
        assert!(event_invalidates_board(
            r#"{"type":"service.lifecycle","data":{"serviceId":"api"}}"#
        ));
        assert!(event_invalidates_board(r#"{"kind":"snapshot"}"#));
        assert!(event_invalidates_board(r#"{"kind":"unavailable"}"#));
        assert!(!event_invalidates_board(
            r#"{"type":"service.log","data":{"serviceId":"api"}}"#
        ));
        assert!(!event_invalidates_board("not json"));
    }

    fn gated(lines: &[&str]) -> usize {
        let mut gate = EventGate::default();
        lines.iter().filter(|line| gate.accept(line)).count()
    }

    #[test]
    fn an_event_line_without_an_end_stops_the_reader() {
        let mut endless = std::io::BufReader::new(std::io::repeat(b'x'));
        assert_eq!(read_event(&mut endless), None);
        let mut two = std::io::BufReader::new(&b"one\ntwo"[..]);
        assert_eq!(read_event(&mut two).as_deref(), Some("one"));
        assert_eq!(read_event(&mut two).as_deref(), Some("two"));
        assert_eq!(read_event(&mut two), None);
    }

    #[test]
    fn repeated_unavailable_lines_invalidate_once() {
        let connection = r#"{"kind":"connection"}"#;
        let unavailable = r#"{"kind":"unavailable","message":"hearth manager is unavailable"}"#;
        assert_eq!(
            gated(&[
                connection,
                unavailable,
                connection,
                unavailable,
                connection,
                unavailable
            ]),
            1
        );
    }

    #[test]
    fn a_snapshot_resets_the_outage_so_the_next_one_notifies() {
        let unavailable = r#"{"kind":"unavailable"}"#;
        let snapshot = r#"{"kind":"snapshot"}"#;
        assert_eq!(gated(&[unavailable, unavailable, snapshot, unavailable]), 3);
        let lifecycle = r#"{"type":"service.lifecycle","data":{"serviceId":"api"}}"#;
        assert_eq!(
            gated(&[unavailable, lifecycle, unavailable, unavailable]),
            3
        );
    }

    #[test]
    fn lifecycle_events_still_invalidate_and_logs_do_not() {
        let lifecycle = r#"{"type":"service.lifecycle","data":{"serviceId":"api"}}"#;
        let log = r#"{"type":"service.log","data":{"serviceId":"api"}}"#;
        assert_eq!(gated(&[lifecycle, lifecycle, log, "not json"]), 2);
    }

    #[test]
    fn daemon_tooltip_names_the_port_the_stop_and_the_full_note() {
        assert_eq!(
            daemon_tooltip(true, None, Some(61649), ""),
            "Daemon running · port 61649"
        );
        assert_eq!(daemon_tooltip(true, None, None, ""), "Daemon running");
        // A stale port is not part of the stopped line.
        assert_eq!(
            daemon_tooltip(false, None, Some(61649), ""),
            "Daemon stopped"
        );

        let stopped = daemon_tooltip(
            false,
            None,
            None,
            "hearth manager is unavailable\nhint: run it\nexit 3",
        );
        assert_eq!(
            stopped,
            "Daemon stopped\nhearth manager is unavailable (exit 3)"
        );
        for word in ["hearth", "manager", "is", "unavailable", "exit", "3"] {
            assert!(stopped.contains(word), "{stopped} missing {word}");
        }

        assert_eq!(
            daemon_tooltip(true, Some("Restarting daemon…"), Some(61649), ""),
            "Restarting daemon…"
        );
        assert_eq!(
            daemon_tooltip(false, Some("  "), None, ""),
            "Daemon working…"
        );
        assert_eq!(
            daemon_tooltip(
                false,
                Some("Starting daemon…"),
                None,
                "hearth manager is unavailable\nexit 3"
            ),
            "Starting daemon…\nhearth manager is unavailable (exit 3)"
        );

        // More than a message plus `exit N` stays one line, and every line remains.
        assert_eq!(
            daemon_tooltip(false, None, None, "could not bind\naddress in use\nexit 3"),
            "Daemon stopped\ncould not bind · address in use · exit 3"
        );
        assert_eq!(
            daemon_tooltip(false, None, None, "line one\nline two"),
            "Daemon stopped\nline one · line two"
        );
        assert_eq!(
            daemon_tooltip(false, None, None, "  exit 3  \n"),
            "Daemon stopped\nexit 3"
        );
        assert_eq!(
            daemon_tooltip(false, None, None, "  \n\t"),
            "Daemon stopped"
        );
        // A trailing exit code after one message keeps both, including odd spacing.
        assert_eq!(
            daemon_tooltip(
                false,
                None,
                None,
                "  hearth manager is unavailable  \n  exit 3  \n"
            ),
            "Daemon stopped\nhearth manager is unavailable (exit 3)"
        );
    }

    #[test]
    fn daemon_dot_tone_is_working_before_up_or_down() {
        assert_eq!(daemon_dot_tone(true, false), DaemonDotTone::Running);
        assert_eq!(daemon_dot_tone(false, false), DaemonDotTone::Stopped);
        // A command in flight wins, whether the daemon is up or down.
        assert_eq!(daemon_dot_tone(true, true), DaemonDotTone::Working);
        assert_eq!(daemon_dot_tone(false, true), DaemonDotTone::Working);
    }

    #[test]
    fn a_stopped_daemon_shows_err_and_ignores_the_counts() {
        let counts = Counts {
            ready: 3,
            ..Counts::default()
        };
        assert_eq!(
            workspace_status_text(false, &counts),
            (Tone::Err, "Daemon stopped".to_string())
        );
    }

    #[test]
    fn a_running_daemon_names_its_ready_services() {
        let counts = Counts {
            ready: 10,
            stopped: 1,
            ..Counts::default()
        };
        assert_eq!(
            workspace_status_text(true, &counts),
            (Tone::Ok, "Daemon running · 10 ready".to_string())
        );
    }

    #[test]
    fn failures_turn_the_dot_warn_and_name_the_count() {
        let counts = Counts {
            ready: 2,
            failed: 1,
            ..Counts::default()
        };
        assert_eq!(
            workspace_status_text(true, &counts),
            (
                Tone::Warn,
                "Daemon running · 2 ready · 1 failed".to_string()
            )
        );
    }

    #[test]
    fn a_cached_board_sums_into_the_row_status() {
        let board = Board {
            services: vec![
                Service {
                    id: "api".into(),
                    state: "ready".into(),
                },
                Service {
                    id: "fe".into(),
                    state: "failed".into(),
                },
                Service {
                    id: "nginx-devtool".into(),
                    state: "stopped".into(),
                },
            ],
            urls: Vec::new(),
            catalog: Catalog::default(),
            daemon_up: true,
            port: None,
            daemon_note: String::new(),
            note: String::new(),
            stamp: None,
            runtime: std::path::PathBuf::new(),
        };
        assert_eq!(
            board_status(&board, false),
            (
                Tone::Warn,
                "Daemon running · 1 ready · 1 failed".to_string()
            )
        );
        let mut down = board.clone();
        down.daemon_up = false;
        assert_eq!(
            board_status(&down, false),
            (Tone::Err, "Daemon stopped".to_string())
        );
    }

    #[test]
    fn a_different_folder_pending_clears_and_the_same_folder_does_not() {
        assert!(workspace_root_changed(Some("/viclass"), Some("/infra")));
        assert!(workspace_root_changed(Some("/viclass"), None));
        assert!(workspace_root_changed(None, Some("/viclass")));
        assert!(!workspace_root_changed(Some("/viclass"), Some("/viclass")));
        assert!(!workspace_root_changed(None, None));
    }

    #[test]
    fn a_lifecycle_action_names_its_target_and_paints_those_rows() {
        assert_eq!(
            action_label("start", "shop-backend"),
            "Starting shop-backend…"
        );
        assert_eq!(action_label("stop", "infra"), "Stopping infra…");
        assert_eq!(action_label("restart", "daemon"), "Restarting daemon…");
        assert_eq!(action_label("ensure", "daemon"), "Starting daemon…");
        assert_eq!(action_target(&["shop-backend".into()]), "shop-backend");
        assert_eq!(action_target(&["infra".into()]), "infra");
        assert_eq!(action_target(&["all".into()]), "all services");
        assert_eq!(
            action_target(&["shop".into(), "money".into()]),
            "all services"
        );

        let groups = vec![
            ("infra".into(), vec!["mongod".into(), "redis".into()]),
            ("shop".into(), vec!["shop-backend".into()]),
        ];
        let services = vec![
            Service {
                id: "mongod".into(),
                state: "ready".into(),
            },
            Service {
                id: "redis".into(),
                state: "stopped".into(),
            },
            Service {
                id: "shop-backend".into(),
                state: "ready".into(),
            },
            Service {
                id: "shorturl".into(),
                state: "running".into(),
            },
        ];
        let disabled = vec!["shorturl".into()];
        assert_eq!(
            affected_ids(&["infra".into()], &groups, &[], &services),
            vec!["mongod".to_string(), "redis".to_string()]
        );
        assert_eq!(
            affected_ids(&["shop-backend".into()], &groups, &[], &services),
            vec!["shop-backend".to_string()]
        );
        assert_eq!(
            affected_ids(&["shorturl".into()], &groups, &disabled, &services),
            Vec::<String>::new()
        );

        let flight = inflight(
            "stop",
            "infra",
            affected_ids(&["infra".into()], &groups, &[], &services),
            false,
        );
        assert_eq!(flight.label, "Stopping infra…");
        assert_eq!(
            row_state("ready", "mongod", std::slice::from_ref(&flight), None),
            "stopping"
        );
        assert_eq!(
            row_state("ready", "shop-backend", std::slice::from_ref(&flight), None),
            "ready"
        );
        assert!(row_marked("mongod", std::slice::from_ref(&flight), None));
        assert!(!row_marked(
            "shop-backend",
            std::slice::from_ref(&flight),
            None
        ));
        assert_eq!(row_state("ready", "mongod", &[], None), "ready");
        assert_eq!(
            row_state(
                "running",
                "redis",
                std::slice::from_ref(&inflight("restart", "redis", vec!["redis".into()], false)),
                None
            ),
            "restarting"
        );
        assert_eq!(state_tone("restarting"), state_tone("starting"));
        assert_eq!(state_tone("stopping"), state_tone("starting"));
        assert_eq!(
            busy_status(std::slice::from_ref(&flight), true),
            "Stopping infra…"
        );
        assert_eq!(busy_status(&[], true), "Working");
        assert_eq!(busy_status(&[], false), "Ready");
        assert_eq!(
            failure_notice(&Report {
                ok: true,
                text: "start finished.".into()
            }),
            None
        );
        assert_eq!(
            failure_notice(&Report {
                ok: true,
                text: String::new()
            }),
            None
        );
        assert_eq!(
            failure_notice(&Report {
                ok: false,
                text: "shop-backend: port in use".into()
            })
            .as_deref(),
            Some("shop-backend: port in use")
        );
        let mut installing = inflight("start", "redis", Vec::new(), false);
        installing.shared = true;
        assert_eq!(
            busy_status(std::slice::from_ref(&installing), true),
            "Starting redis…"
        );

        let live = stopping_service_ids(&services, &disabled);
        assert_eq!(live, vec!["mongod".to_string(), "shop-backend".to_string()]);

        // Shared flights carry an empty id list. The instance row matches `target`.
        assert!(!row_marked(
            "redis@7",
            std::slice::from_ref(&installing),
            None
        ));
        assert!(instance_marked("redis", std::slice::from_ref(&installing)));
        assert_eq!(
            instance_state("stopped", "redis", std::slice::from_ref(&installing)),
            "starting"
        );
        assert_eq!(
            instance_state("ready", "other", std::slice::from_ref(&installing)),
            "ready"
        );
        let mut restarting = inflight("restart", "redis@7", Vec::new(), false);
        restarting.shared = true;
        assert_eq!(
            instance_state("ready", "redis@7", std::slice::from_ref(&restarting)),
            "restarting"
        );
        let mut stopping = inflight("stop", "redis@7", Vec::new(), false);
        stopping.shared = true;
        assert_eq!(
            instance_state("ready", "redis@7", std::slice::from_ref(&stopping)),
            "stopping"
        );
        let mut daemon = inflight("stop", "daemon", vec!["redis@7".into()], true);
        daemon.shared = true;
        assert!(!instance_marked("daemon", std::slice::from_ref(&daemon)));
        assert!(!instance_marked("redis@7", std::slice::from_ref(&daemon)));
        assert_eq!(
            instance_state("", "redis@7", std::slice::from_ref(&daemon)),
            ""
        );
        // A workspace command with the same name does not mark the instance.
        let workspace = inflight("restart", "redis", vec!["redis".into()], false);
        assert!(!instance_marked("redis", std::slice::from_ref(&workspace)));
    }

    fn tagged(id: u64, verb: &'static str, target: &str, ids: &[&str], daemon: bool) -> InFlight {
        let mut job = inflight(
            verb,
            target,
            ids.iter().map(|item| (*item).to_string()).collect(),
            daemon,
        );
        job.id = id;
        job
    }

    #[test]
    fn another_group_stays_free_while_one_group_is_in_flight() {
        let infra = tagged(1, "restart", "infra", &["mongod", "redis"], false);
        let jobs = [infra];
        assert!(action_blocked(&jobs, &["infra"], false, None));
        assert!(action_blocked(&jobs, &["mongod"], false, None));
        assert!(action_blocked(&jobs, &["redis"], false, None));
        assert!(!action_blocked(&jobs, &["web"], false, None));
        assert!(!action_blocked(&jobs, &["shop"], false, None));
        assert!(row_marked("mongod", &jobs, None));
        assert!(!row_marked("web", &jobs, None));
        assert_eq!(row_state("ready", "web", &jobs, None), "ready");

        let all = tagged(2, "stop", "all services", &["mongod", "web"], false);
        assert!(action_blocked(
            std::slice::from_ref(&all),
            &["shop"],
            false,
            None
        ));
        let daemon = tagged(3, "restart", "daemon", &[], true);
        assert!(action_blocked(
            std::slice::from_ref(&daemon),
            &["web"],
            false,
            None
        ));

        let mut shared = tagged(4, "restart", "redis", &[], false);
        shared.shared = true;
        assert!(!action_blocked(
            std::slice::from_ref(&shared),
            &["redis"],
            false,
            None
        ));
        assert!(action_blocked(
            std::slice::from_ref(&shared),
            &["redis"],
            true,
            None
        ));
        assert!(!action_blocked(
            std::slice::from_ref(&shared),
            &["minio"],
            true,
            None
        ));

        // A job for another folder does not block this board.
        let mut elsewhere = tagged(5, "restart", "web", &["web"], false);
        elsewhere.root = Some("/other".into());
        assert!(!action_blocked(
            std::slice::from_ref(&elsewhere),
            &["web"],
            false,
            Some("/here")
        ));
        assert!(action_blocked(
            std::slice::from_ref(&elsewhere),
            &["web"],
            false,
            Some("/other")
        ));
    }

    #[test]
    fn finishing_one_job_keeps_the_others_marked() {
        let mut jobs = vec![
            tagged(1, "restart", "api", &["api"], false),
            tagged(2, "restart", "web", &["web"], false),
            tagged(3, "start", "redis", &[], false),
        ];
        jobs[2].shared = true;
        jobs[0].clear_after = Some(4);
        remove_job(&mut jobs, 1);
        assert_eq!(
            jobs.iter().map(|job| job.id).collect::<Vec<_>>(),
            vec![2, 3]
        );
        assert!(row_marked("web", &jobs, None));
        clear_applied(&mut jobs, 4, false);
        assert_eq!(
            jobs.iter().map(|job| job.id).collect::<Vec<_>>(),
            vec![2, 3]
        );
        jobs[0].clear_after = Some(4);
        clear_applied(&mut jobs, 4, false);
        assert_eq!(jobs.iter().map(|job| job.id).collect::<Vec<_>>(), vec![3]);
        jobs[0].clear_after = Some(4);
        clear_applied(&mut jobs, 4, true);
        assert!(jobs.is_empty());
    }

    #[test]
    fn several_jobs_share_one_status_line() {
        let jobs = [
            tagged(1, "restart", "api", &["api"], false),
            tagged(2, "restart", "web", &["web"], false),
        ];
        assert_eq!(busy_status(&jobs, true), "Restarting api, web…");
        let mixed = [
            tagged(1, "restart", "api", &["api"], false),
            tagged(2, "stop", "web", &["web"], false),
        ];
        assert_eq!(busy_status(&mixed, true), "Stopping web…");
    }

    #[test]
    fn counts_cover_only_the_rows_on_screen_and_name_what_is_hidden() {
        let row = |id: &str, state: &str| Service {
            id: id.into(),
            state: state.into(),
        };
        let services = vec![
            row("user", "ready"),
            row("metadata", "failed"),
            row("nats", "stopped"),
            row("fe", "succeeded"),
        ];
        let disabled = vec!["nats".to_string(), "metadata".to_string()];
        assert_eq!(
            count_services(&services, &disabled, false),
            Counts {
                ready: 1,
                stopped: 2,
                failed: 1,
                hidden: 0
            }
        );
        let hiding = count_services(&services, &disabled, true);
        assert_eq!(
            hiding,
            Counts {
                ready: 1,
                stopped: 1,
                failed: 0,
                hidden: 2
            }
        );
        assert_eq!(
            scope_text("viclass", &hiding),
            "viclass · 1 ready · 1 stopped · 2 disabled hidden"
        );
        assert_eq!(
            scope_text("viclass", &count_services(&services, &disabled, false)),
            "viclass · 1 ready · 2 stopped"
        );
    }

    #[test]
    fn running_unready_uses_the_warning_color() {
        assert_eq!(state_tone("running-unready"), state_tone("starting"));
        assert_ne!(state_tone("running-unready"), state_tone("ready"));
        assert_ne!(state_tone("running-unready"), state_tone("failed"));
        assert_eq!(state_tone("ready"), state_tone("running"));
    }

    #[test]
    fn every_state_has_one_tone_and_a_short_label() {
        for (state, tone) in [
            ("ready", Tone::Ok),
            ("running", Tone::Ok),
            ("failed", Tone::Err),
            ("crashed", Tone::Err),
            ("starting", Tone::Warn),
            ("running-unready", Tone::Warn),
            ("succeeded", Tone::Info),
            ("stopped", Tone::Neutral),
        ] {
            assert!(state_tone(state) == tone, "{state}");
        }
        assert_eq!(state_label("externally-owned"), "external");
        assert_eq!(state_label("running-unready"), "unready");
        assert_eq!(state_label(""), "unknown");
        assert_eq!(state_label("ready"), "ready");
    }

    #[test]
    fn start_and_stop_share_one_slot() {
        for state in [
            "queued-start",
            "preparing",
            "starting",
            "running",
            "running-unready",
            "ready",
            "stopping",
        ] {
            assert!(service_shows_stop(state), "{state}");
        }
        for state in [
            "stopped",
            "succeeded",
            "failed",
            "crashed",
            "orphaned",
            "externally-owned",
            "",
        ] {
            assert!(!service_shows_stop(state), "{state}");
        }
    }
}

#[cfg(test)]
mod shared_board_tests {
    use super::{
        apply_catalog_labels, attach_date, catalog_port_labels, display_instance_state,
        env_is_secret, env_shown, find_workspace, group_recipes, hearth_yaml_entry, inflight,
        install_pending, merge_live_instances, parse_instances, parse_recipes, port_line,
        shared_summary, split_instances, stop_confirm, stop_tip,
    };
    use crate::store::Workspace;

    #[test]
    fn the_open_workspace_survives_changes_by_another_window() {
        let row = |id: &str| Workspace {
            id: id.into(),
            path: format!("/work/{id}"),
            trusted: true,
            added_at: String::new(),
        };
        let rows = [row("b"), row("c")];
        // `a` was removed above `b`: the same index is now another folder.
        assert_eq!(super::reselect(Some(1), Some("b"), &rows), Some(0));
        assert_eq!(super::reselect(Some(1), Some("a"), &rows), Some(0));
        assert_eq!(super::reselect(Some(1), Some("a"), &[]), None);
        assert_eq!(super::reselect(None, None, &rows), None);
    }

    #[test]
    fn counts_of_one_are_singular() {
        assert_eq!(shared_summary(1, 1), "1 recipe · 1 instance");
        assert_eq!(shared_summary(0, 6), "0 recipes · 6 instances");
    }

    const INSTALLED: &str = r#"{
      "instances": [
        {
          "name": "redis",
          "version": "8.2.10",
          "port": 43721,
          "installState": "installed",
          "recipe": {},
          "attachments": {
            "zeta": {
              "projectRoot": "/tmp/zeta",
              "provisioned": true,
              "connection": {
                "url": "redis://127.0.0.1:43721/0",
                "env": {
                  "REDIS_URL": "redis://127.0.0.1:43721/0",
                  "REDIS_TOKEN": "not-a-real-token"
                }
              },
              "attachedAt": "2026-10-02T12:00:00Z"
            },
            "alpha": {
              "projectRoot": "/tmp/alpha",
              "provisioned": true,
              "connection": {
                "url": "redis://127.0.0.1:43721/0",
                "env": { "REDIS_URL": "redis://127.0.0.1:43721/0" }
              },
              "attachedAt": "2026-10-01T08:00:00Z",
              "error": "provision failed"
            }
          }
        },
        {
          "name": "minio",
          "version": "2025-10-15",
          "port": 43730,
          "extraPorts": [43731],
          "installState": "failed",
          "installError": "extract failed",
          "recipe": { "extraPortLabels": ["console"] },
          "attachments": {}
        },
        {
          "name": "kafka",
          "version": "4.3.1",
          "port": 43110,
          "extraPorts": [43111, 43112],
          "installState": "installed",
          "recipe": {},
          "attachments": {}
        }
      ]
    }"#;

    const CATALOG: &str = r#"{
      "services": {
        "redis": { "versions": { "8.2.10": {}, "7.2.4": {} } },
        "kafka": {
          "versions": {
            "4.3.1": { "extraPortLabels": ["controller"] },
            "3.7.0": {}
          }
        },
        "minio": { "versions": { "2025-10-15": { "extraPortLabels": ["ignored"] } } }
      }
    }"#;

    const STATUS: &str = r#"{
      "instances": [
        {
          "name": "redis",
          "version": "8.2.10",
          "port": 43721,
          "extraPorts": [],
          "installState": "installed",
          "state": { "actualState": "ready" },
          "attachments": [
            {
              "projectId": "alpha",
              "projectRoot": "/tmp/alpha",
              "provisioned": true,
              "connection": { "url": "redis://127.0.0.1:43721/0" }
            }
          ]
        }
      ]
    }"#;

    #[test]
    fn installed_json_keeps_attachments_ports_and_the_install_error() {
        let instances = parse_instances(INSTALLED);
        assert_eq!(
            instances
                .iter()
                .map(|item| item.id.as_str())
                .collect::<Vec<_>>(),
            vec!["kafka@4.3.1", "minio@2025-10-15", "redis@8.2.10"]
        );

        let minio = instances
            .iter()
            .find(|item| item.id == "minio@2025-10-15")
            .unwrap();
        assert_eq!(minio.extra_ports, vec![43731]);
        assert_eq!(minio.extra_labels, vec!["console".to_string()]);
        assert_eq!(minio.install, "failed");
        assert_eq!(minio.install_error.as_deref(), Some("extract failed"));
        assert_eq!(
            port_line(minio.port, &minio.extra_ports, &minio.extra_labels),
            "port 43730 · console 43731"
        );
        assert!(minio.attachments.is_empty());

        let redis = instances
            .iter()
            .find(|item| item.id == "redis@8.2.10")
            .unwrap();
        assert_eq!(redis.attachments.len(), 2);
        assert_eq!(redis.attachments[0].project_id, "alpha");
        assert_eq!(redis.attachments[0].root, "/tmp/alpha");
        assert_eq!(redis.attachments[1].root, "/tmp/zeta");
        assert_eq!(attach_date(&redis.attachments[0].attached_at), "2026-10-01");
        assert_eq!(
            redis.attachments[0].url.as_deref(),
            Some("redis://127.0.0.1:43721/0")
        );
        assert_eq!(
            redis.attachments[0].error.as_deref(),
            Some("provision failed")
        );
        assert_eq!(
            redis.attachments[1].env,
            vec![
                ("REDIS_TOKEN".into(), "not-a-real-token".into()),
                ("REDIS_URL".into(), "redis://127.0.0.1:43721/0".into()),
            ]
        );

        let (in_use, idle) = split_instances(&instances);
        assert_eq!(in_use, vec![2]);
        assert_eq!(idle, vec![0, 1]);
        let text = stop_confirm(redis);
        assert!(text.contains("2 workspaces lose it until it starts again."));
        assert!(text.contains("/tmp/alpha"));
        assert!(text.contains("/tmp/zeta"));
        assert_eq!(
            stop_tip("redis@8.2.10", 2),
            "Stop redis@8.2.10. 2 workspaces lose it until it starts again."
        );
    }

    #[test]
    fn live_status_overlays_state_and_keeps_attach_dates() {
        let mut installed = parse_instances(INSTALLED);
        let live = parse_instances(STATUS);
        assert_eq!(live[0].attachments[0].project_id, "alpha");
        assert!(live[0].attachments[0].attached_at.is_empty());
        merge_live_instances(&mut installed, live);
        let redis = installed
            .iter()
            .find(|item| item.id == "redis@8.2.10")
            .unwrap();
        assert_eq!(redis.actual, "ready");
        assert_eq!(redis.attachments.len(), 2);
        assert_eq!(redis.attachments[0].attached_at, "2026-10-01T08:00:00Z");
        assert_eq!(
            redis.attachments[0].error.as_deref(),
            Some("provision failed")
        );
    }

    #[test]
    fn catalog_labels_fill_only_when_the_snapshot_has_none() {
        let mut instances = parse_instances(INSTALLED);
        apply_catalog_labels(&mut instances, &catalog_port_labels(CATALOG));
        let kafka = instances
            .iter()
            .find(|item| item.id == "kafka@4.3.1")
            .unwrap();
        assert_eq!(kafka.extra_labels, vec!["controller".to_string()]);
        assert_eq!(
            port_line(kafka.port, &kafka.extra_ports, &kafka.extra_labels),
            "port 43110 · controller 43111 · port 3 43112"
        );
        let minio = instances
            .iter()
            .find(|item| item.id == "minio@2025-10-15")
            .unwrap();
        assert_eq!(minio.extra_labels, vec!["console".to_string()]);
        assert_eq!(port_line(Some(1), &[2], &[]), "port 1 · port 2 2");
    }

    #[test]
    fn secret_env_keys_are_masked_and_the_stored_value_stays() {
        assert!(env_is_secret("AWS_SECRET_ACCESS_KEY"));
        assert!(env_is_secret("minio_root_password"));
        assert!(env_is_secret("Session_Token"));
        assert!(!env_is_secret("REDIS_URL"));
        assert!(!env_is_secret("AWS_ACCESS_KEY_ID"));
        assert_eq!(
            env_shown("REDIS_TOKEN", "not-a-real-token"),
            "REDIS_TOKEN=••••••"
        );
        assert_eq!(
            env_shown("REDIS_URL", "redis://127.0.0.1:43721/0"),
            "REDIS_URL=redis://127.0.0.1:43721/0"
        );
        let redis = parse_instances(INSTALLED)
            .into_iter()
            .find(|item| item.id == "redis@8.2.10")
            .unwrap();
        let token = redis.attachments[1]
            .env
            .iter()
            .find(|(key, _)| key == "REDIS_TOKEN")
            .unwrap();
        assert_eq!(token.1, "not-a-real-token");
        assert_eq!(env_shown(&token.0, &token.1), "REDIS_TOKEN=••••••");
    }

    #[test]
    fn hearth_yaml_entry_is_a_shared_map() {
        assert_eq!(
            hearth_yaml_entry("redis", "8.2.10"),
            "shared:\n  redis: \"8.2.10\""
        );
    }

    #[test]
    fn recipes_group_by_service_name() {
        let groups = group_recipes(&parse_recipes(CATALOG));
        assert_eq!(groups.len(), 3);
        assert_eq!(groups[0].name, "kafka");
        assert_eq!(
            groups[0].versions,
            vec!["3.7.0".to_string(), "4.3.1".to_string()]
        );
        assert_eq!(groups[1].name, "minio");
        assert_eq!(groups[2].name, "redis");
        assert_eq!(
            groups[2].versions,
            vec!["7.2.4".to_string(), "8.2.10".to_string()]
        );
    }

    #[test]
    fn a_down_shared_daemon_reads_as_unknown_until_a_flight_says_otherwise() {
        assert_eq!(
            display_instance_state("", "redis@8.2.10", &[], false),
            "Unknown"
        );
        assert_eq!(display_instance_state("", "redis@8.2.10", &[], true), "—");
        assert_eq!(
            display_instance_state("ready", "redis@8.2.10", &[], false),
            "ready"
        );
        let mut starting = inflight("start", "redis@8.2.10", Vec::new(), false);
        starting.shared = true;
        assert_eq!(
            display_instance_state("", "redis@8.2.10", std::slice::from_ref(&starting), false),
            "starting"
        );
        let mut installing = inflight("start", "redis@8.2.10", Vec::new(), false);
        installing.shared = true;
        installing.label = "Installing redis@8.2.10…".into();
        assert!(install_pending(
            "redis@8.2.10",
            std::slice::from_ref(&installing)
        ));
        assert!(!install_pending(
            "redis@8.2.10",
            std::slice::from_ref(&starting)
        ));
    }

    #[test]
    fn an_attached_root_matches_a_workspace_ignoring_a_trailing_slash() {
        let rows = vec![Workspace {
            id: "1".into(),
            path: "/tmp/alpha/".into(),
            trusted: true,
            added_at: "2026-10-01".into(),
        }];
        assert_eq!(find_workspace(&rows, "/tmp/alpha"), Some(0));
        assert_eq!(find_workspace(&rows, "/tmp/zeta"), None);
    }
}

#[cfg(test)]
mod command_arg_tests {
    use super::{
        manager_args, shared_installed_args, shared_remove_args, shared_status_args, target_args,
    };

    #[test]
    fn shared_board_reads_reveal_secrets() {
        assert_eq!(
            shared_installed_args(),
            ["shared", "installed", "--json", "--reveal"]
        );
        assert_eq!(
            shared_status_args(),
            ["shared", "status", "--json", "--reveal"]
        );
    }

    #[test]
    fn destructive_hearth_calls_pass_yes() {
        assert_eq!(
            shared_remove_args("redis@8.2.10", false),
            ["shared", "remove", "redis@8.2.10", "--json", "--yes"]
        );
        assert_eq!(
            shared_remove_args("redis@8.2.10", true),
            [
                "shared",
                "remove",
                "redis@8.2.10",
                "--json",
                "--yes",
                "--force"
            ]
        );
        assert_eq!(manager_args("stop"), ["manager", "stop", "--yes"]);
        assert_eq!(manager_args("restart"), ["manager", "restart"]);
        assert_eq!(manager_args("ensure"), ["manager", "ensure"]);
        assert_eq!(
            target_args("start", "api", true),
            ["start", "api", "--kill-unowned", "--yes"]
        );
        assert_eq!(target_args("stop", "api", false), ["stop", "api"]);
        assert_eq!(target_args("restart", "api", false), ["restart", "api"]);
    }
}

#[cfg(test)]
mod catalog_error_tests {
    use super::failure_message;

    #[test]
    fn a_failed_list_shows_its_message() {
        let json =
            r#"{"error":{"code":"unavailable","exit":3,"message":"no shared catalog at /x"}}"#;
        assert_eq!(failure_message(json, json), "no shared catalog at /x");
        assert_eq!(
            failure_message("", "hearth: not found\n"),
            "hearth: not found"
        );
    }
}

#[cfg(test)]
mod live_services_tests {
    use super::live_services;

    #[test]
    fn a_failed_status_is_not_an_empty_workspace() {
        let error = r#"{"error":{"code":"unavailable","exit":3,"message":"down"}}"#;
        assert!(live_services(false, error).is_none());
        let rows = r#"{"services":[{"serviceId":"web","actualState":"ready"}]}"#;
        assert_eq!(live_services(true, rows).map(|rows| rows.len()), Some(1));
    }
}
