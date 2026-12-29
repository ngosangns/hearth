//! `workspaces.json`: `{ id, path, trusted, addedAt }`. New folders start untrusted.
//! Adding a path that is already listed returns that row.

use jiff::Timestamp;
use std::fs;
use std::io::Read;
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

use serde::{Deserialize, Serialize};

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct Workspace {
    pub id: String,
    pub path: String,
    #[serde(default)]
    pub trusted: bool,
    #[serde(rename = "addedAt")]
    pub added_at: String,
}

pub fn default_path() -> PathBuf {
    if let Ok(path) = std::env::var("HEARTH_WORKSPACE_FILE")
        && !path.is_empty()
    {
        return PathBuf::from(path);
    }
    // A Dev window keeps its own list, so it never rewrites the release app's.
    let dir = if ns_ui::is_dev_build() {
        "HearthApp Dev"
    } else {
        "HearthApp"
    };
    ns_ui::home_dir()
        .join("Library/Application Support")
        .join(dir)
        .join("workspaces.json")
}

/// The list for `machine`: each one has its own file here, so a folder there
/// never mixes with a folder of this Mac.
pub fn file_for(machine: Option<&ns_ui::Machine>) -> PathBuf {
    let file = default_path();
    match machine {
        None => file,
        Some(machine) => file
            .with_file_name("machines")
            .join(format!("{}.json", machine.name().replace('/', "_"))),
    }
}

/// Adds folders of another machine that the list does not have. A folder
/// trusted there is trusted here; the other way needs the user's word.
pub fn import(path: &Path, found: &[(String, bool)]) -> Result<Vec<Workspace>, String> {
    let _lock = lock(path)?;
    let mut rows = load(path)?;
    let before = rows.clone();
    for (folder, trusted) in found {
        match rows.iter_mut().find(|row| row.path == *folder) {
            Some(row) => row.trusted |= trusted,
            None => rows.push(Workspace {
                id: new_id(),
                path: folder.clone(),
                trusted: *trusted,
                added_at: added_now(),
            }),
        }
    }
    if rows != before {
        save(path, &rows)?;
    }
    Ok(rows)
}

pub fn load(path: &Path) -> Result<Vec<Workspace>, String> {
    let text = match fs::read_to_string(path) {
        Ok(text) => text,
        // A link whose target is away (a disk that is not mounted) is not an empty list.
        Err(error)
            if error.kind() == std::io::ErrorKind::NotFound
                && fs::symlink_metadata(path).is_err() =>
        {
            return Ok(Vec::new());
        }
        Err(error) => return Err(format!("Could not read {}: {error}", path.display())),
    };
    if text.trim().is_empty() {
        return Ok(Vec::new());
    }
    serde_json::from_str(&text)
        .map_err(|error| format!("{} could not be read: {error}", path.display()))
}

/// Held from reading the list to replacing it, so two windows that change it at
/// the same moment both keep their change. The lock is on a file beside the
/// list, because the list itself is replaced.
fn lock(path: &Path) -> Result<fs::File, String> {
    let fail = |error: std::io::Error| format!("Cannot save {}: {error}", path.display());
    let target = fs::canonicalize(path).unwrap_or_else(|_| path.to_path_buf());
    if let Some(parent) = target.parent() {
        fs::create_dir_all(parent).map_err(fail)?;
    }
    let file = fs::OpenOptions::new()
        .create(true)
        .truncate(false)
        .write(true)
        .open(target.with_extension("json.lock"))
        .map_err(fail)?;
    match file.lock() {
        // Some network disks have no locks. Saving still beats refusing there.
        Err(error) if error.kind() != std::io::ErrorKind::Unsupported => Err(fail(error)),
        _ => Ok(file),
    }
}

fn save(path: &Path, rows: &[Workspace]) -> Result<(), String> {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)
            .map_err(|error| format!("Cannot save {}: {error}", path.display()))?;
    }
    let data = serde_json::to_vec_pretty(rows).map_err(|error| error.to_string())?;
    let mut file = data;
    file.push(b'\n');
    // Replace the file in one step, so a crash cannot leave half a list. A
    // linked list is replaced where it points, not at the link.
    let target = fs::canonicalize(path).unwrap_or_else(|_| path.to_path_buf());
    let staged = target.with_extension(format!("json.{}", std::process::id()));
    let write = || -> std::io::Result<()> {
        fs::write(&staged, file)?;
        if let Ok(old) = fs::metadata(&target) {
            fs::set_permissions(&staged, old.permissions())?;
        }
        // On the disk before it replaces the old list, or a power cut can leave
        // an empty file, which reads as an empty list.
        fs::File::open(&staged)?.sync_all()?;
        fs::rename(&staged, &target)
    };
    write().map_err(|_| {
        let _ = fs::remove_file(&staged);
        format!("Cannot save {}", path.display())
    })
}

pub fn add(
    path: &Path,
    rows: &mut Vec<Workspace>,
    input: &str,
) -> Result<(Workspace, bool), String> {
    let folder = normalize(input)?;
    if !Path::new(&folder).is_dir() {
        return Err(format!("Folder does not exist: {folder}"));
    }
    // Every change starts from the file, not from what this window last read:
    // another window may have saved since, and an unreadable file stays as is.
    let _lock = lock(path)?;
    let mut fresh = load(path)?;
    if let Some(row) = fresh.iter().find(|row| row.path == folder) {
        let row = row.clone();
        *rows = fresh;
        return Ok((row, false));
    }
    let record = Workspace {
        id: new_id(),
        path: folder,
        trusted: false,
        added_at: added_now(),
    };
    fresh.push(record.clone());
    save(path, &fresh)?;
    *rows = fresh;
    Ok((record, true))
}

pub fn trust(path: &Path, rows: &mut Vec<Workspace>, id: &str) -> Result<(), String> {
    let _lock = lock(path)?;
    let mut fresh = load(path)?;
    fresh
        .iter_mut()
        .find(|row| row.id == id)
        .ok_or_else(|| "Workspace not found.".to_string())?
        .trusted = true;
    save(path, &fresh)?;
    *rows = fresh;
    Ok(())
}

pub fn remove(path: &Path, rows: &mut Vec<Workspace>, id: &str) -> Result<(), String> {
    let _lock = lock(path)?;
    let mut fresh = load(path)?;
    fresh.retain(|row| row.id != id);
    save(path, &fresh)?;
    *rows = fresh;
    Ok(())
}

pub fn normalize(input: &str) -> Result<String, String> {
    let mut input = input.trim().to_string();
    if input.is_empty() || input.contains('\0') {
        return Err("Path must be an absolute folder.".into());
    }
    if input == "~" || input.starts_with("~/") {
        let home = home();
        input = if input == "~" {
            home.to_string_lossy().into_owned()
        } else {
            format!("{}{}", home.display(), &input[1..])
        };
    }
    if !input.starts_with('/') {
        return Err("Path must be an absolute folder.".into());
    }
    let path = Path::new(&input);
    if path.exists() {
        return Ok(fs::canonicalize(path)
            .unwrap_or(path.to_path_buf())
            .to_string_lossy()
            .into_owned());
    }
    Ok(input)
}

fn added_now() -> String {
    let secs = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0);
    format_unix(secs)
}

/// `2026-10-21T18:20:00Z`.
fn format_unix(secs: u64) -> String {
    i64::try_from(secs)
        .ok()
        .and_then(|secs| Timestamp::from_second(secs).ok())
        .unwrap_or(Timestamp::MAX)
        .to_string()
}

fn new_id() -> String {
    let mut bytes = [0u8; 16];
    if let Ok(mut file) = fs::File::open("/dev/urandom") {
        let _ = file.read_exact(&mut bytes);
    }
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    format!(
        "{:02X}{:02X}{:02X}{:02X}-{:02X}{:02X}-{:02X}{:02X}-{:02X}{:02X}-{:02X}{:02X}{:02X}{:02X}{:02X}{:02X}",
        bytes[0],
        bytes[1],
        bytes[2],
        bytes[3],
        bytes[4],
        bytes[5],
        bytes[6],
        bytes[7],
        bytes[8],
        bytes[9],
        bytes[10],
        bytes[11],
        bytes[12],
        bytes[13],
        bytes[14],
        bytes[15]
    )
}

pub fn home() -> PathBuf {
    ns_ui::home_dir()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn add_trust_remove_round_trip() {
        let dir = std::env::temp_dir().join(format!("hearth-store-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        let file = dir.join("workspaces.json");
        let mut rows = Vec::new();
        let (row, created) = add(&file, &mut rows, dir.to_str().unwrap()).unwrap();
        assert!(created);
        assert!(!row.trusted);
        let (_, again) = add(&file, &mut rows, dir.to_str().unwrap()).unwrap();
        assert!(!again);
        assert_eq!(rows.len(), 1);
        trust(&file, &mut rows, &row.id).unwrap();
        assert!(load(&file).unwrap()[0].trusted);
        remove(&file, &mut rows, &row.id).unwrap();
        assert!(load(&file).unwrap().is_empty());
        let _ = fs::remove_dir_all(&dir);
    }

    fn temp_list(name: &str) -> (PathBuf, PathBuf, PathBuf) {
        let dir = std::env::temp_dir().join(format!("hearth-store-{name}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        let (one, two) = (dir.join("one"), dir.join("two"));
        fs::create_dir_all(&one).unwrap();
        fs::create_dir_all(&two).unwrap();
        (dir.join("workspaces.json"), one, two)
    }

    #[test]
    fn a_list_that_cannot_be_read_is_never_overwritten() {
        let (file, one, _) = temp_list("broken");
        let broken = "[{\"id\": \"1\", \"path\": \"/work\", ";
        fs::write(&file, broken).unwrap();
        // What the window holds after failing to read the file: nothing.
        let mut rows = Vec::new();
        assert!(add(&file, &mut rows, one.to_str().unwrap()).is_err());
        assert_eq!(fs::read_to_string(&file).unwrap(), broken);
        assert!(rows.is_empty());
        let _ = fs::remove_dir_all(file.parent().unwrap());
    }

    #[test]
    fn a_change_keeps_what_another_window_saved() {
        let (file, one, two) = temp_list("two-windows");
        let (mut first, mut second) = (Vec::new(), Vec::new());
        let (kept, _) = add(&file, &mut first, one.to_str().unwrap()).unwrap();
        let (other, _) = add(&file, &mut second, two.to_str().unwrap()).unwrap();
        assert_eq!(
            load(&file).unwrap().len(),
            2,
            "the second add lost the first"
        );
        // The first window has not reread the list; it must not drop the other row.
        trust(&file, &mut first, &kept.id).unwrap();
        assert_eq!(load(&file).unwrap().len(), 2);
        remove(&file, &mut second, &other.id).unwrap();
        let left = load(&file).unwrap();
        assert_eq!(left.len(), 1);
        assert!(left[0].trusted, "a stale window took the trust back");
        let _ = fs::remove_dir_all(file.parent().unwrap());
    }

    #[test]
    fn windows_changing_the_list_together_lose_nothing() {
        let (file, one, _) = temp_list("together");
        let base = one.parent().unwrap().to_path_buf();
        let threads: Vec<_> = (0..8)
            .map(|index| {
                let (file, folder) = (file.clone(), base.join(format!("folder-{index}")));
                fs::create_dir_all(&folder).unwrap();
                std::thread::spawn(move || {
                    let mut rows = Vec::new();
                    for step in 0..10 {
                        let inner = folder.join(step.to_string());
                        fs::create_dir_all(&inner).unwrap();
                        add(&file, &mut rows, inner.to_str().unwrap()).unwrap();
                    }
                })
            })
            .collect();
        for thread in threads {
            thread.join().unwrap();
        }
        assert_eq!(load(&file).unwrap().len(), 80);
        let _ = fs::remove_dir_all(base);
    }

    #[test]
    fn a_list_on_a_disk_that_is_away_is_not_replaced() {
        let (file, one, _) = temp_list("away");
        let target = file.with_file_name("not-mounted").join("list.json");
        std::os::unix::fs::symlink(&target, &file).unwrap();
        let mut rows = Vec::new();
        assert!(load(&file).is_err());
        assert!(add(&file, &mut rows, one.to_str().unwrap()).is_err());
        assert_eq!(fs::read_link(&file).unwrap(), target);
        let _ = fs::remove_dir_all(file.parent().unwrap());
    }

    #[test]
    fn a_private_list_stays_private() {
        use std::os::unix::fs::PermissionsExt;
        let (file, one, _) = temp_list("private");
        fs::write(&file, "[]").unwrap();
        fs::set_permissions(&file, fs::Permissions::from_mode(0o600)).unwrap();
        add(&file, &mut Vec::new(), one.to_str().unwrap()).unwrap();
        assert_eq!(
            fs::metadata(&file).unwrap().permissions().mode() & 0o777,
            0o600
        );
        let _ = fs::remove_dir_all(file.parent().unwrap());
    }

    /// Two windows add, trust and remove at random, each with its own stale
    /// copy of the list. The file always equals a plain list of the changes.
    #[test]
    fn two_windows_against_a_plain_list() {
        let (file, one, _) = temp_list("model");
        let base = one.parent().unwrap().to_path_buf();
        let folders: Vec<String> = (0..4)
            .map(|index| {
                let folder = base.join(format!("folder-{index}"));
                fs::create_dir_all(&folder).unwrap();
                normalize(folder.to_str().unwrap()).unwrap()
            })
            .collect();
        let mut windows = [Vec::new(), Vec::new()];
        // (path, trusted), in the order added.
        let mut want: Vec<(String, bool)> = Vec::new();
        let mut seed: u64 = 0x2545_F491_4F6C_DD1D;
        let mut next = |below: usize| {
            seed ^= seed << 13;
            seed ^= seed >> 7;
            seed ^= seed << 17;
            (seed % below as u64) as usize
        };
        for _ in 0..300 {
            let rows: &mut Vec<Workspace> = &mut windows[next(2)];
            let folder = folders[next(folders.len())].clone();
            // What this window last saw, which may be gone by now.
            let seen = rows
                .iter()
                .find(|row| row.path == folder)
                .map(|row| row.id.clone());
            let current = load(&file)
                .unwrap()
                .iter()
                .any(|row| Some(&row.id) == seen.as_ref());
            match next(3) {
                0 => {
                    let (row, created) = add(&file, rows, &folder).unwrap();
                    assert_eq!(created, !want.iter().any(|(path, _)| *path == folder));
                    assert_eq!(row.path, folder);
                    if created {
                        want.push((folder, false));
                    }
                }
                1 => {
                    let Some(id) = seen else { continue };
                    assert_eq!(trust(&file, rows, &id).is_ok(), current);
                    if current {
                        want.iter_mut().find(|(path, _)| *path == folder).unwrap().1 = true;
                    }
                }
                _ => {
                    let Some(id) = seen else { continue };
                    remove(&file, rows, &id).unwrap();
                    if current {
                        want.retain(|(path, _)| *path != folder);
                    }
                }
            }
            let got: Vec<(String, bool)> = load(&file)
                .unwrap()
                .into_iter()
                .map(|row| (row.path, row.trusted))
                .collect();
            assert_eq!(got, want);
        }
        let _ = fs::remove_dir_all(base);
    }

    /// The `addedAt` text for every day up to the year 2517.
    #[test]
    fn every_day_is_written_as_its_date() {
        let (mut year, mut month, mut day) = (1970u64, 1, 1);
        for index in 0..200_000u64 {
            let leap = year % 4 == 0 && (year % 100 != 0 || year % 400 == 0);
            assert_eq!(
                format_unix(index * 86_400 + 45_296),
                format!("{year:04}-{month:02}-{day:02}T12:34:56Z")
            );
            let length = match month {
                2 => 28 + u64::from(leap),
                4 | 6 | 9 | 11 => 30,
                _ => 31,
            };
            day += 1;
            if day > length {
                (day, month) = (1, month + 1);
            }
            if month > 12 {
                (month, year) = (1, year + 1);
            }
        }
    }
}
