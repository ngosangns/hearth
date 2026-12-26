// Package paths defines the runtime directory layout shared with the Rust daemon.
package paths

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ngosangns/hearth/go/internal/state"
)

const DefaultRuntimeDirectoryName = state.DefaultRuntimeDirName

func ResolveRuntimeDirectory(root, catalogRuntimeDirectory string) string {
	if catalogRuntimeDirectory == "" {
		catalogRuntimeDirectory = DefaultRuntimeDirectoryName
	}
	return filepath.Join(root, catalogRuntimeDirectory)
}

func LockDir(runtimeDirectory string) string {
	return filepath.Join(runtimeDirectory, "manager.lock")
}

func TokenPath(runtimeDirectory string) string {
	return filepath.Join(LockDir(runtimeDirectory), "token")
}

func MetadataPath(runtimeDirectory string) string {
	return filepath.Join(LockDir(runtimeDirectory), "metadata.json")
}

func ProofPath(runtimeDirectory string) string {
	return filepath.Join(LockDir(runtimeDirectory), state.LockOwnershipProofName)
}

func OwnershipKeyPath(runtimeDirectory string) string {
	return filepath.Join(runtimeDirectory, state.OwnershipKeyName)
}

func StatePath(runtimeDirectory string) string {
	return filepath.Join(runtimeDirectory, "state.json")
}

func LogsDir(runtimeDirectory string) string {
	return filepath.Join(runtimeDirectory, "logs")
}

func RawLogPath(runtimeDirectory, serviceID string) string {
	return filepath.Join(LogsDir(runtimeDirectory), serviceID+".raw")
}

func InstallDir(runtimeDirectory, serviceID, version string) string {
	return filepath.Join(runtimeDirectory, "installs", serviceID, version)
}

func ServiceDataDir(runtimeDirectory, serviceID string) string {
	return filepath.Join(runtimeDirectory, "data", serviceID)
}

func DownloadsDir(runtimeDirectory string) string {
	return filepath.Join(runtimeDirectory, "downloads")
}

// IsFolderName reports whether name can be one folder of a path hearth builds:
// it neither climbs out of the parent nor names something deeper.
func IsFolderName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

// Contains reports whether path, with every link above its last element
// followed, is still inside root. The last element may itself be a link:
// removing or renaming one touches the link and not what it points at. Parents
// that do not exist yet cannot lead anywhere.
func Contains(root, path string) bool {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	parent := filepath.Dir(filepath.Clean(path))
	missing := ""
	for {
		real, err := filepath.EvalSymlinks(parent)
		if err == nil {
			parent = filepath.Join(real, missing)
			break
		}
		if _, lerr := os.Lstat(parent); !os.IsNotExist(lerr) || parent == filepath.Dir(parent) {
			return false // a dangling link, or something unreadable
		}
		missing = filepath.Join(filepath.Base(parent), missing)
		parent = filepath.Dir(parent)
	}
	relative, err := filepath.Rel(realRoot, filepath.Join(parent, filepath.Base(path)))
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
