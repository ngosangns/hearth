//! The real window in GPUI's test context, against a fake `hearth`: what each
//! screen shows for what the CLI answers, and what each confirmation sends.
//!
//! The fake records every call in `<root>/calls` and answers from files in
//! `<root>/fake`, so each test has its own folder. Shared-service calls have no
//! root and use the fake HOME.

use super::*;
use gpui::{AppContext as _, Entity, TestAppContext, VisualTestContext};
use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::sync::OnceLock;

const FAKE_HEARTH: &str = r#"#!/bin/sh
root="$HOME"
if [ "$1" = --root ]; then root="$2"; shift 2; fi
[ -d "$root" ] || exit 1
echo "$*" >>"$root/calls"
key=$(printf '%s' "$*" | tr -c 'A-Za-z0-9._@-' '_')
if [ -f "$root/fake/$key.fail" ]; then cat "$root/fake/$key.fail" >&2; exit 1; fi
[ -f "$root/fake/$key" ] && cat "$root/fake/$key"
exit 0
"#;

/// Stands in for `ssh`: runs the remote command here, as the server's shell
/// would. `offline` never answers.
const FAKE_SSH: &str = r#"#!/bin/sh
for last; do :; done
case " $* " in
*" -- offline "*) echo "ssh: connect to host offline port 22: Connection refused" >&2; exit 255 ;;
*" -- box "*) echo "Welcome to box"; exec /bin/sh -c "$last" ;;
esac
exit 255
"#;

/// One fake HOME for the whole test binary: the window finds `hearth` and its
/// preferences through HOME and PATH.
fn home() -> &'static Path {
    static HOME: OnceLock<PathBuf> = OnceLock::new();
    HOME.get_or_init(|| {
        let home = std::env::temp_dir().join(format!("hearth-screens-{}", std::process::id()));
        let _ = fs::remove_dir_all(&home);
        let bin = home.join(".local/bin");
        fs::create_dir_all(&bin).unwrap();
        fs::create_dir_all(home.join("fake")).unwrap();
        // No preference is read from or written to this machine.
        for (name, script) in [
            ("hearth", FAKE_HEARTH),
            ("ssh", FAKE_SSH),
            ("defaults", "#!/bin/sh\nexit 1\n"),
        ] {
            fs::write(bin.join(name), script).unwrap();
            fs::set_permissions(bin.join(name), fs::Permissions::from_mode(0o755)).unwrap();
        }
        let path = format!(
            "{}:{}",
            bin.display(),
            std::env::var("PATH").unwrap_or_default()
        );
        // SAFETY: once, before any window exists to read them.
        unsafe {
            std::env::set_var("HOME", &home);
            std::env::set_var("PATH", path);
            std::env::set_var("NS_SSH", bin.join("ssh"));
            std::env::set_var("NS_MACHINES_FILE", home.join("machines.json"));
            std::env::remove_var("HEARTH_WORKSPACE_FILE");
        }
        home
    })
}

struct Folder {
    root: PathBuf,
}

impl Folder {
    fn new(name: &str) -> Self {
        let root = home().join("projects").join(name);
        let _ = fs::remove_dir_all(&root);
        fs::create_dir_all(root.join("fake")).unwrap();
        fs::write(
            root.join("hearth.yaml"),
            "version: 1\nservices:\n  api:\n    group: core\n  db:\n    group: core\n",
        )
        .unwrap();
        let folder = Self { root };
        folder.answer(
            "status --json",
            &status(&[("api", "ready"), ("db", "stopped")]),
        );
        folder.answer("manager status", r#"{"port":4321}"#);
        folder
    }

    fn path(&self) -> String {
        self.root.to_string_lossy().into_owned()
    }

    fn answer(&self, args: &str, text: &str) {
        fs::write(self.root.join("fake").join(key(args)), text).unwrap();
    }

    fn fail(&self, args: &str, text: &str) {
        fs::write(self.root.join("fake").join(key(args) + ".fail"), text).unwrap();
    }

    fn calls(&self) -> Vec<String> {
        calls_in(&self.root)
    }

    /// Calls that change something: not the reads a board is made of.
    fn commands(&self) -> Vec<String> {
        self.calls()
            .into_iter()
            .filter(|line| {
                ![
                    "status --json",
                    "urls --json",
                    "manager status",
                    "manager reload",
                ]
                .contains(&line.as_str())
            })
            .collect()
    }
}

fn calls_in(root: &Path) -> Vec<String> {
    fs::read_to_string(root.join("calls"))
        .unwrap_or_default()
        .lines()
        .map(str::to_string)
        .collect()
}

fn key(args: &str) -> String {
    args.chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() || "._@-".contains(c) {
                c
            } else {
                '_'
            }
        })
        .collect()
}

fn status(rows: &[(&str, &str)]) -> String {
    let rows: Vec<String> = rows
        .iter()
        .map(|(id, state)| format!(r#"{{"serviceId":"{id}","actualState":"{state}"}}"#))
        .collect();
    format!(r#"{{"services":[{}]}}"#, rows.join(","))
}

/// A window listing `folders`, the first one selected and read. Their event
/// watchers are stand-ins: a real one never goes quiet.
fn open<'a>(
    cx: &'a mut TestAppContext,
    folders: &[(&Folder, bool)],
) -> (Entity<HearthWindow>, &'a mut VisualTestContext) {
    let list = home().join(format!(
        "{}.json",
        folders
            .first()
            .map(|(folder, _)| folder
                .root
                .file_name()
                .unwrap()
                .to_string_lossy()
                .into_owned())
            .unwrap_or_else(|| "empty".into())
    ));
    let rows: Vec<Workspace> = folders
        .iter()
        .enumerate()
        .map(|(index, (folder, trusted))| Workspace {
            id: format!("w{index}"),
            path: folder.path(),
            trusted: *trusted,
            added_at: String::new(),
        })
        .collect();
    fs::write(&list, serde_json::to_string(&rows).unwrap()).unwrap();
    cx.update(gpui_kit::init);
    let task = cx.update(|cx| ns_ui::open_main_window("Hearth", cx, HearthWindow::new));
    cx.run_until_parked();
    let (window, app) = cx.foreground_executor().block_test(task).expect("window");
    let view = cx.read_entity(&app, |app, _| app.view.clone());
    let cx = VisualTestContext::from_window(window, cx).into_mut();
    view.update(cx, |view, cx| {
        for row in &rows {
            view.watchers.insert(
                row.path.clone(),
                DaemonWatch {
                    shared: Default::default(),
                },
            );
        }
        view.file = list;
        view.workspaces = rows.clone();
        view.selected = (!rows.is_empty()).then_some(0);
        view.board_pending = !rows.is_empty();
        view.reload(cx);
    });
    settle(cx);
    (view, cx)
}

/// A key pressed and released: a focused button acts on the release, which
/// `simulate_keystrokes` never sends.
fn press(cx: &mut VisualTestContext, key: &'static str) {
    let keystroke = gpui::Keystroke::parse(key).unwrap();
    cx.simulate_event(gpui::KeyDownEvent {
        keystroke: keystroke.clone(),
        is_held: false,
        prefer_character_input: false,
    });
    cx.simulate_event(gpui::KeyUpEvent { keystroke });
    settle(cx);
}

fn settle(cx: &mut VisualTestContext) {
    for _ in 0..4 {
        cx.run_until_parked();
        cx.update(|window, _| window.refresh());
    }
    cx.run_until_parked();
}

fn act(
    view: &Entity<HearthWindow>,
    cx: &mut VisualTestContext,
    f: impl FnOnce(&mut HearthWindow, &mut Context<HearthWindow>),
) {
    view.update(cx, f);
    settle(cx);
}

fn asked(view: &Entity<HearthWindow>, cx: &mut VisualTestContext) -> Option<String> {
    view.read_with(cx, |view, _| view.dialog.as_ref().map(|d| d.title.clone()))
}

fn failures(view: &Entity<HearthWindow>, cx: &mut VisualTestContext) -> Vec<String> {
    view.read_with(cx, |view, _| view.failures.clone())
}

fn yes(view: &Entity<HearthWindow>, cx: &mut VisualTestContext) {
    act(view, cx, |view, cx| view.accept_dialog(cx));
}

fn states(view: &Entity<HearthWindow>, cx: &mut VisualTestContext) -> Vec<(String, String)> {
    view.read_with(cx, |view, _| {
        view.services
            .iter()
            .map(|s| (s.id.clone(), s.state.clone()))
            .collect()
    })
}

fn pairs(rows: &[(&str, &str)]) -> Vec<(String, String)> {
    rows.iter()
        .map(|(a, b)| (a.to_string(), b.to_string()))
        .collect()
}

#[gpui::test]
fn the_board_shows_what_the_cli_says_in_each_state(cx: &mut TestAppContext) {
    let folder = Folder::new("states");
    let (view, cx) = open(cx, &[(&folder, true)]);
    assert_eq!(
        states(&view, cx),
        pairs(&[("api", "ready"), ("db", "stopped")])
    );
    view.read_with(cx, |view, _| {
        assert!(view.daemon_up && !view.busy && !view.board_pending);
        assert_eq!(view.port, Some(4321));
    });
    assert!(failures(&view, cx).is_empty());

    // A stopped daemon is a normal state: rows from the file, no warning.
    folder.fail("status --json", "hearth manager is unavailable");
    folder.fail("manager status", "hearth manager is unavailable");
    act(&view, cx, |view, cx| view.reload(cx));
    assert_eq!(
        states(&view, cx),
        pairs(&[("api", "stopped"), ("db", "stopped")])
    );
    view.read_with(cx, |view, _| assert!(!view.daemon_up));
    assert!(failures(&view, cx).is_empty(), "{:?}", failures(&view, cx));

    // A daemon that answers while status fails is an error, said once.
    fs::remove_file(folder.root.join("fake/manager_status.fail")).unwrap();
    folder.fail("status --json", "state file is damaged");
    act(&view, cx, |view, cx| view.reload(cx));
    act(&view, cx, |view, cx| view.reload(cx));
    let said = failures(&view, cx);
    assert_eq!(said.len(), 1, "{said:?}");
    assert!(said[0].contains("state file is damaged"));
}

#[gpui::test]
fn forgetting_a_folder_needs_a_yes_and_stops_nothing(cx: &mut TestAppContext) {
    let folder = Folder::new("forget");
    let (view, cx) = open(cx, &[(&folder, true)]);
    let listed = |view: &Entity<HearthWindow>, cx: &mut VisualTestContext| {
        let file = view.read_with(cx, |view, _| view.file.clone());
        store::load(&file).unwrap().len()
    };
    act(&view, cx, |view, cx| view.request_forget(cx));
    assert_eq!(asked(&view, cx).as_deref(), Some("Forget forget?"));
    assert_eq!(listed(&view, cx), 1);
    cx.simulate_keystrokes("escape");
    settle(cx);
    assert_eq!(asked(&view, cx), None, "escape closes the question");
    assert_eq!(listed(&view, cx), 1);

    act(&view, cx, |view, cx| view.request_forget(cx));
    yes(&view, cx);
    assert_eq!(listed(&view, cx), 0);
    assert!(states(&view, cx).is_empty());
    assert!(folder.commands().is_empty(), "{:?}", folder.commands());
}

#[gpui::test]
fn an_untrusted_folder_runs_nothing_until_trusted(cx: &mut TestAppContext) {
    let folder = Folder::new("trust");
    let (view, cx) = open(cx, &[(&folder, false)]);
    act(&view, cx, |view, cx| view.request_trust(cx));
    assert_eq!(asked(&view, cx).as_deref(), Some("Trust trust?"));
    act(&view, cx, |view, cx| view.dismiss_dialog(cx));
    assert!(folder.commands().is_empty(), "{:?}", folder.commands());
    view.read_with(cx, |view, _| assert!(!view.workspaces[0].trusted));

    act(&view, cx, |view, cx| view.request_trust(cx));
    yes(&view, cx);
    assert_eq!(folder.commands(), ["manager ensure"]);
    let file = view.read_with(cx, |view, _| view.file.clone());
    assert!(store::load(&file).unwrap()[0].trusted);

    // Trusted once: the next start does not ask.
    act(&view, cx, |view, cx| view.request_trust(cx));
    assert_eq!(asked(&view, cx), None);
    assert_eq!(folder.commands(), ["manager ensure", "manager ensure"]);
}

#[gpui::test]
fn daemon_and_service_commands_send_exactly_what_was_asked(cx: &mut TestAppContext) {
    let folder = Folder::new("commands");
    let (view, cx) = open(cx, &[(&folder, true)]);
    act(&view, cx, |view, cx| {
        view.run_command("act:stop-daemon", cx)
    });
    assert!(asked(&view, cx).is_some() && folder.commands().is_empty());
    yes(&view, cx);
    act(&view, cx, |view, cx| {
        view.run_command("act:restart-daemon", cx)
    });
    yes(&view, cx);
    act(&view, cx, |view, cx| view.run_command("svc:stop:api", cx));
    act(&view, cx, |view, cx| view.run_command("svc:start:db", cx));
    act(&view, cx, |view, cx| {
        view.run_command("svc:restart:api", cx)
    });
    act(&view, cx, |view, cx| {
        view.request_group("stop", "core".into(), cx)
    });
    act(&view, cx, |view, cx| view.request_all("start", cx));
    act(&view, cx, |view, cx| view.run_command("svc:stop:nope", cx));
    act(&view, cx, |view, cx| view.run_command("act:nothing", cx));
    assert_eq!(
        folder.commands(),
        [
            "manager stop --yes",
            "manager restart",
            "stop api",
            "start db",
            "restart api",
            "stop core",
            "start api",
            "start db",
        ]
    );
    assert!(failures(&view, cx).is_empty());
}

#[gpui::test]
fn a_held_port_is_only_reclaimed_after_a_yes(cx: &mut TestAppContext) {
    let folder = Folder::new("reclaim");
    folder.answer("status --json", &status(&[("api", "externally-owned")]));
    let (view, cx) = open(cx, &[(&folder, true)]);
    act(&view, cx, |view, cx| {
        view.request_service("start", "api".into(), cx)
    });
    assert_eq!(
        asked(&view, cx).as_deref(),
        Some("Reclaim the port for api?")
    );
    cx.simulate_keystrokes("escape");
    settle(cx);
    assert!(folder.commands().is_empty(), "{:?}", folder.commands());
    act(&view, cx, |view, cx| {
        view.request_service("start", "api".into(), cx)
    });
    yes(&view, cx);
    assert_eq!(folder.commands(), ["start api --kill-unowned --yes"]);
}

#[gpui::test]
fn a_failed_command_stays_on_screen(cx: &mut TestAppContext) {
    let folder = Folder::new("failure");
    folder.fail("start db", "Port 5432 is held by pid 42");
    let (view, cx) = open(cx, &[(&folder, true)]);
    act(&view, cx, |view, cx| {
        view.request_service("start", "db".into(), cx)
    });
    let said = failures(&view, cx);
    assert!(
        said.len() == 1 && said[0].contains("db: Port 5432 is held"),
        "{said:?}"
    );
    view.read_with(cx, |view, _| {
        assert!(
            view.inflight.is_empty(),
            "the row stays marked after failing"
        )
    });
}

#[gpui::test]
fn a_second_click_while_one_runs_sends_nothing_more(cx: &mut TestAppContext) {
    let folder = Folder::new("twice");
    let (view, cx) = open(cx, &[(&folder, true)]);
    act(&view, cx, |view, cx| {
        view.request_service("start", "db".into(), cx);
        view.request_service("start", "db".into(), cx);
        view.run_daemon("restart", cx);
        view.run_daemon("restart", cx);
    });
    let sent = folder.commands();
    assert_eq!(
        sent.iter().filter(|c| *c == "start db").count(),
        1,
        "{sent:?}"
    );
    assert!(
        sent.iter().filter(|c| *c == "manager restart").count() <= 1,
        "{sent:?}"
    );
}

/// An answer belongs to the folder the question named.
#[gpui::test]
fn a_yes_for_a_folder_that_left_the_list_does_nothing(cx: &mut TestAppContext) {
    let (first, second) = (Folder::new("gone"), Folder::new("stays"));
    let (view, cx) = open(cx, &[(&first, true), (&second, true)]);
    act(&view, cx, |view, cx| view.request_stop_daemon(cx));
    act(&view, cx, |view, cx| {
        let file = view.file.clone();
        let mut rows = view.workspaces.clone();
        store::remove(&file, &mut rows, "w0").unwrap();
        view.reload(cx);
    });
    yes(&view, cx);
    assert!(first.commands().is_empty() && second.commands().is_empty());
    assert!(
        failures(&view, cx)
            .iter()
            .any(|text| text.contains("Nothing was done"))
    );
}

/// An answer for the previous folder that arrives late must not paint over the
/// one now open.
#[gpui::test]
fn switching_folders_shows_the_new_ones_rows(cx: &mut TestAppContext) {
    let (first, second) = (Folder::new("one"), Folder::new("two"));
    second.answer("status --json", &status(&[("worker", "failed")]));
    let (view, cx) = open(cx, &[(&first, true), (&second, true)]);
    act(&view, cx, |view, cx| view.select_workspace(1, cx));
    assert_eq!(states(&view, cx), pairs(&[("worker", "failed")]));
    act(&view, cx, |view, cx| view.select_workspace(0, cx));
    assert_eq!(
        states(&view, cx),
        pairs(&[("api", "ready"), ("db", "stopped")])
    );
}

#[gpui::test]
fn adding_a_folder_lists_it_untrusted_and_a_bad_path_says_why(cx: &mut TestAppContext) {
    let (first, other) = (Folder::new("adder"), Folder::new("added"));
    let (view, cx) = open(cx, &[(&first, true)]);
    act(&view, cx, |view, cx| {
        view.watchers.insert(
            fs::canonicalize(&other.root)
                .unwrap()
                .to_string_lossy()
                .into_owned(),
            DaemonWatch {
                shared: Default::default(),
            },
        );
        view.watchers.insert(
            other.path(),
            DaemonWatch {
                shared: Default::default(),
            },
        );
        view.draft = other.path();
        view.commit_add(cx);
    });
    view.read_with(cx, |view, _| {
        assert_eq!(view.workspaces.len(), 2);
        assert_eq!(view.selected, Some(1));
        assert!(!view.workspaces[1].trusted);
    });
    assert!(other.commands().is_empty());
    act(&view, cx, |view, cx| {
        view.draft = "/no/such/folder".into();
        view.commit_add(cx);
    });
    assert_eq!(failures(&view, cx).len(), 1);
    view.read_with(cx, |view, _| assert_eq!(view.workspaces.len(), 2));
}

/// Every pane, the settings, the palette and a question draw at the smallest
/// and a wide window, with names far longer than any column.
#[gpui::test]
fn every_screen_draws_with_long_text(cx: &mut TestAppContext) {
    let folder = Folder::new("long");
    let id = "dịch-vụ-có-tên-rất-dài-".repeat(12);
    folder.answer(
        "status --json",
        &status(&[(&id, "running-unready"), ("api", "failed")]),
    );
    folder.answer(
        "urls --json",
        &format!(r#"{{"urls":[{{"serviceId":"api","label":"{id}","url":"http://{id}.test/"}}]}}"#),
    );
    let (view, cx) = open(cx, &[(&folder, true)]);
    for (width, height) in [(640., 480.), (2000., 1200.)] {
        cx.simulate_resize(gpui::size(gpui::px(width), gpui::px(height)));
        act(&view, cx, |view, cx| view.set_settings(true, cx));
        act(&view, cx, |view, cx| view.set_settings(false, cx));
        act(&view, cx, |view, cx| view.toggle_palette(cx));
        cx.simulate_keystrokes("escape");
        settle(cx);
        act(&view, cx, |view, cx| {
            view.warning(id.repeat(20), cx);
            view.request_stop_daemon(cx);
        });
        assert!(asked(&view, cx).is_some());
        act(&view, cx, |view, cx| view.dismiss_dialog(cx));
        act(&view, cx, |view, cx| view.set_pane(Pane::Shared, cx));
        act(&view, cx, |view, cx| view.set_pane(Pane::Workspaces, cx));
    }
    // An empty list is its own screen.
    act(&view, cx, |view, cx| {
        let file = view.file.clone();
        let mut rows = view.workspaces.clone();
        store::remove(&file, &mut rows, "w0").unwrap();
        view.reload(cx);
    });
    view.read_with(cx, |view, _| {
        assert_eq!(view.note, "Select a workspace.");
        assert!(view.services.is_empty() && !view.busy);
    });
}

/// Shared is machine-wide, so its column title is Shared, not the open folder.
#[gpui::test]
fn the_shared_pane_titles_its_column_shared(cx: &mut TestAppContext) {
    let folder = Folder::new("shared-title");
    let (view, cx) = open(cx, &[(&folder, true)]);
    let workspace_title = view.read_with(cx, |view, _| view.page_title());
    assert!(
        workspace_title.contains("shared-title"),
        "{workspace_title}"
    );
    act(&view, cx, |view, cx| view.set_pane(Pane::Shared, cx));
    assert_eq!(view.read_with(cx, |view, _| view.page_title()), "Shared");
    act(&view, cx, |view, cx| view.set_pane(Pane::Workspaces, cx));
    assert_eq!(
        view.read_with(cx, |view, _| view.page_title()),
        workspace_title
    );
}

/// The shared pane reads the registry, and each command names its instance;
/// removing one that projects use needs `--force`, only after a yes.
#[gpui::test]
fn shared_services_screen_and_commands(cx: &mut TestAppContext) {
    let shared = home().join("fake");
    let answer = |args: &str, text: &str| fs::write(shared.join(key(args)), text).unwrap();
    let row = r#"{"instances":[{"name":"redis","version":"8","port":15000,"state":"ready","attachments":[{"projectRoot":"/p"}]}]}"#;
    answer(
        "shared list --json --reveal",
        r#"{"services":{"redis":{"versions":{"8":{}}},"nats":{"versions":{"2":{}}}}}"#,
    );
    answer("shared installed --json --reveal", row);
    answer("shared status --json --reveal", row);
    let (view, cx) = open(cx, &[]);
    act(&view, cx, |view, cx| view.set_pane(Pane::Shared, cx));
    view.read_with(cx, |view, _| {
        assert!(view.smp_up && view.catalog_error.is_none());
        assert_eq!(view.recipes.len(), 2);
        assert_eq!(view.instances.len(), 1);
    });
    let changes = || -> Vec<String> {
        calls_in(home())
            .into_iter()
            // Other tests of this binary ask `hearth` other things meanwhile.
            .filter(|c| c.starts_with("shared ") && !c.ends_with("--json --reveal"))
            .collect()
    };
    let id = "redis@8".to_string();
    for pending in [
        Pending::InstallShared("nats@2".into()),
        Pending::StartShared(id.clone()),
        Pending::StopShared(id.clone()),
        Pending::RestartShared(id.clone()),
        Pending::RemoveShared {
            id: id.clone(),
            force: false,
        },
        Pending::RemoveShared {
            id: id.clone(),
            force: true,
        },
    ] {
        act(&view, cx, |view, cx| {
            view.ask_for("Sure?", "", "Yes", true, pending, cx)
        });
        yes(&view, cx);
    }
    act(&view, cx, |view, cx| view.ensure_shared(cx));
    assert_eq!(
        changes(),
        [
            "shared install nats@2 --json",
            "shared start redis@8 --json",
            "shared stop redis@8 --json",
            "shared stop redis@8 --json",
            "shared start redis@8 --json",
            "shared remove redis@8 --json --yes",
            "shared remove redis@8 --json --yes --force",
            "shared ensure --json",
        ]
    );

    // smp down and a catalog that cannot be read are both said, not blank.
    fs::write(
        shared.join(key("shared status --json --reveal") + ".fail"),
        "smp is not running",
    )
    .unwrap();
    fs::write(
        shared.join(key("shared list --json --reveal") + ".fail"),
        "catalog.json: bad",
    )
    .unwrap();
    act(&view, cx, |view, cx| view.load_shared(cx));
    view.read_with(cx, |view, _| {
        assert!(!view.smp_up);
        assert_eq!(view.instances.len(), 1, "the registry still answers");
        assert!(
            view.catalog_error
                .as_deref()
                .is_some_and(|e| e.contains("bad"))
        );
    });
}

#[gpui::test]
fn stopping_a_shared_service_asks_first(cx: &mut TestAppContext) {
    let folder = Folder::new("attached");
    fs::write(
        folder.root.join("hearth.yaml"),
        "version: 1\nshared:\n  redis: \"8\"\nservices:\n  api:\n    run: {}\n",
    )
    .unwrap();
    folder.answer(
        "status --json",
        &status(&[("api", "ready"), ("redis", "ready")]),
    );
    let (view, cx) = open(cx, &[(&folder, true)]);
    act(&view, cx, |view, cx| {
        view.request_service("stop", "redis".into(), cx)
    });
    assert_eq!(asked(&view, cx).as_deref(), Some("Stop redis?"));
    act(&view, cx, |view, cx| view.dismiss_dialog(cx));
    act(&view, cx, |view, cx| view.request_all("stop", cx));
    assert!(asked(&view, cx).is_some(), "stop all reaches redis too");
    act(&view, cx, |view, cx| view.dismiss_dialog(cx));
    assert!(folder.commands().is_empty(), "{:?}", folder.commands());

    act(&view, cx, |view, cx| {
        view.request_service("restart", "redis".into(), cx)
    });
    assert_eq!(asked(&view, cx).as_deref(), Some("Restart redis?"));
    yes(&view, cx);
    // Its own service needs no question.
    act(&view, cx, |view, cx| {
        view.request_service("stop", "api".into(), cx)
    });
    assert_eq!(folder.commands(), ["restart redis", "stop api"]);
}

/// The open log pane follows the file on its timer, and stops when the folder
/// is left.
#[gpui::test]
fn the_open_log_follows_the_file(cx: &mut TestAppContext) {
    let (folder, other) = (Folder::new("logs"), Folder::new("quiet"));
    let runtime = logbuf::runtime_directory(&folder.root);
    let log = logbuf::service_log_path(&runtime, "api").unwrap();
    fs::create_dir_all(log.parent().unwrap()).unwrap();
    fs::write(&log, "first line\n").unwrap();
    let (view, cx) = open(cx, &[(&folder, true), (&other, true)]);
    act(&view, cx, |view, cx| view.run_command("svc:log:api", cx));
    let tick = |cx: &mut VisualTestContext| {
        cx.executor()
            .advance_clock(std::time::Duration::from_millis(600));
        settle(cx);
    };
    tick(cx);
    let end = |cx: &mut VisualTestContext| view.read_with(cx, |view, _| view.log_end);
    assert_eq!(end(cx), 11);
    fs::write(&log, "first line\nsecond\n").unwrap();
    tick(cx);
    assert_eq!(end(cx), 18);
    act(&view, cx, |view, cx| view.select_workspace(1, cx));
    fs::write(&log, "first line\nsecond\nthird\n").unwrap();
    tick(cx);
    assert_ne!(end(cx), 24, "a log of a folder no longer shown is not read");
}

/// From key presses alone: ⌘K, type, Enter. The question opens on Cancel, so a
/// second Enter backs out; Tab then Enter says yes.
#[gpui::test]
fn the_keyboard_alone_stops_the_daemon(cx: &mut TestAppContext) {
    let folder = Folder::new("keys");
    let (view, cx) = open(cx, &[(&folder, true)]);
    let ask = |cx: &mut VisualTestContext| {
        cx.simulate_keystrokes("cmd-k");
        settle(cx);
        view.read_with(cx, |view, _| assert!(view.palette_open));
        cx.simulate_keystrokes("s t o p space d a e m o n");
        press(cx, "enter");
        cx.executor()
            .advance_clock(std::time::Duration::from_secs(1));
        settle(cx);
        assert!(asked(&view, cx).is_some(), "the palette entry asks first");
    };
    ask(cx);
    press(cx, "enter");
    assert_eq!(asked(&view, cx), None);
    assert!(folder.commands().is_empty(), "{:?}", folder.commands());

    ask(cx);
    press(cx, "tab");
    press(cx, "enter");
    assert_eq!(folder.commands(), ["manager stop --yes"]);
}

/// The window on another machine: what it reads, what it asks, what it sends.
#[gpui::test]
fn another_machine_is_checked_named_and_kept_apart(cx: &mut TestAppContext) {
    let folder = Folder::new("remote-shop");
    fs::create_dir_all(folder.root.join(".hearth/runtime-v1/logs")).unwrap();
    fs::write(
        folder.root.join(".hearth/runtime-v1/logs/api.log"),
        "first\nsecond\n",
    )
    .unwrap();
    let known = format!(
        r#"{{"workspaces":[{{"id":"r1","path":{:?},"trusted":true,"addedAt":""}}]}}"#,
        folder.path()
    );
    fs::write(
        home().join("fake").join(key("workspaces list --json")),
        known,
    )
    .unwrap();
    let version = home().join("fake").join(key("--version"));
    fs::write(&version, "hearth 0.1.0\n").unwrap();

    cx.update(gpui_kit::init);
    let task = cx.update(|cx| ns_ui::open_main_window("Hearth", cx, HearthWindow::new));
    cx.run_until_parked();
    let (window, app) = cx.foreground_executor().block_test(task).expect("window");
    let here = cx.read_entity(&app, |app, _| app.view.clone());
    let cx = VisualTestContext::from_window(window, cx).into_mut();
    let pick = |view: &Entity<HearthWindow>, name: &str, cx: &mut VisualTestContext| {
        let machine = Machine::parse(name).unwrap();
        act(view, cx, |view, cx| {
            view.machines
                .update(cx, |picker, cx| picker.pick(Some(machine), cx));
        });
    };

    // A machine that is off, or whose hearth is too old, does not open.
    pick(&here, "offline", cx);
    assert_eq!(app.read_with(cx, |app, _| app.view.clone()), here);
    cx.update(|window, cx| window.close_all_dialogs(cx));
    pick(&here, "box", cx);
    assert_eq!(app.read_with(cx, |app, _| app.view.clone()), here);
    cx.update(|window, cx| window.close_all_dialogs(cx));

    // Leaving waits for a running command.
    fs::write(&version, "hearth 0.32.0\n").unwrap();
    here.update(cx, |view, _| {
        view.inflight
            .push(inflight("start", "api", vec!["api".into()], false));
    });
    pick(&here, "box", cx);
    assert_eq!(app.read_with(cx, |app, _| app.view.clone()), here);
    assert!(failures(&here, cx)[0].contains("Wait for this first"));
    here.update(cx, |view, _| view.inflight.clear());

    pick(&here, "box", cx);
    let there = app.read_with(cx, |app, _| app.view.clone());
    assert_ne!(there, here);
    assert_eq!(states(&there, cx).len(), 2);
    assert_eq!(
        there.read_with(cx, |view, _| view.root()),
        Some(folder.path())
    );

    // Its log, read through the remote shell.
    act(&there, cx, |view, cx| view.act_on_service("log", "api", cx));
    let text = there.read_with(cx, |view, cx| view.log.view.read(cx).text(cx));
    assert_eq!(text.trim_end(), "first\nsecond");

    // Every stop asks, and names the machine. Nothing is sent before the yes.
    act(&there, cx, |view, cx| {
        view.request_service("stop", "api".into(), cx)
    });
    assert_eq!(asked(&there, cx), Some("Stop api on box?".into()));
    assert_eq!(sent(&folder), Vec::<String>::new());
    yes(&there, cx);
    assert_eq!(sent(&folder), ["stop api"]);

    // The two machines keep separate lists.
    let box_list = store::file_for(Machine::parse("box").ok().as_ref());
    assert!(box_list.ends_with("machines/box.json"));
    assert_eq!(store::load(&box_list).unwrap().len(), 1);
    assert_ne!(box_list, store::file_for(None));

    // A folder is taken only when it holds a catalog there.
    act(&there, cx, |view, cx| {
        view.add_remote("/nowhere".into(), cx)
    });
    assert!(failures(&there, cx)[0].contains("Folder does not exist: /nowhere (box)"));
    let odd = Folder::new("it's $(odd)");
    act(&there, cx, |view, cx| view.add_remote(odd.path(), cx));
    let root = there.read_with(cx, |view, _| view.root()).unwrap();
    assert_eq!(
        fs::canonicalize(root).unwrap(),
        fs::canonicalize(&odd.root).unwrap()
    );
    assert!(!there.read_with(cx, |view, _| view.current().unwrap().trusted));
}

/// The lifecycle commands that reached the folder, without the event stream.
fn sent(folder: &Folder) -> Vec<String> {
    folder
        .commands()
        .into_iter()
        .filter(|line| !line.starts_with("events"))
        .collect()
}
