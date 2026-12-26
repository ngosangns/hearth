// registry.json — smp's instance table. One writer (the smp daemon); CLI
// processes only ever mutate it through the daemon's HTTP API. Follows the
// same discipline as state.json: atomic writes, corrupt file quarantined.
package shared

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"sync"

	"github.com/ngosangns/hearth/go/internal/fileio"
	"github.com/ngosangns/hearth/go/internal/paths"
)

const registryFileName = "registry.json"
const registryVersion = 1

// InstallState is kebab-case on the wire.
type InstallState string

const (
	InstallPending    InstallState = "pending"
	InstallInstalling InstallState = "installing"
	InstallInstalled  InstallState = "installed"
	InstallFailed     InstallState = "failed"
)

// SharedAttachment is one attached project. `connection` is the recipe's
// connection block rendered for this project's template vars, cached at
// provision time so re-attaches are cheap and stable.
type SharedAttachment struct {
	ProjectRoot string          `json:"projectRoot"`
	Provisioned bool            `json:"provisioned"`
	Connection  json.RawMessage `json:"connection,omitempty"`
	Error       *string         `json:"error,omitempty"`
	AttachedAt  string          `json:"attachedAt"`
}

// SharedInstance is a registered `name@version` singleton. `recipe` is the
// snapshot taken at registration — installs never re-read the catalog for this
// instance.
type SharedInstance struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// Resolved listen port — derived deterministically, collision-shifted at
	// registration. Extra listeners live in ExtraPorts, contiguous after this.
	Port         uint16       `json:"port"`
	ExtraPorts   []uint16     `json:"extraPorts,omitempty"`
	InstallState InstallState `json:"installState"`
	InstallError *string      `json:"installError,omitempty"`
	Recipe       SharedRecipe `json:"recipe"`
	// Keyed by project id.
	Attachments map[string]SharedAttachment `json:"attachments"`
}

func (i *SharedInstance) ID() string { return InstanceID(i.Name, i.Version) }
func (i *SharedInstance) InstallDir(root string) string {
	return filepath.Join(root, "installs", i.Name, i.Version)
}
func (i *SharedInstance) DataDir(root string) string {
	return filepath.Join(root, "instances", i.ID())
}

// CheckFolders refuses an instance whose install or data folder is not inside
// root: a saved name that climbs out, or a link on the way. id is the key the
// row was saved under.
func (i *SharedInstance) CheckFolders(root, id string) error {
	if i.ID() != id || !paths.IsFolderName(i.Name) || !paths.IsFolderName(i.Version) {
		return Errorf("the saved entry for %s in %s names another folder (%s); fix that file by hand", id, registryFileName, i.ID())
	}
	for _, dir := range []string{i.InstallDir(root), i.DataDir(root)} {
		if !paths.Contains(root, dir) {
			return Errorf("%s is reached through a link that leaves %s; nothing was removed", dir, root)
		}
	}
	return nil
}

// AllPorts returns the primary port, then every extra port.
func (i *SharedInstance) AllPorts() []uint16 {
	return append([]uint16{i.Port}, i.ExtraPorts...)
}

type SharedRegistryData struct {
	Instances map[string]SharedInstance `json:"instances"`
}

type registryFile struct {
	Version uint32 `json:"version"`
	SharedRegistryData
}

type SharedRegistry struct {
	io   fileio.FileIO
	path string
	mu   sync.Mutex
	data SharedRegistryData
}

// Load reads registry.json; a present-but-corrupt file is renamed aside and
// the registry starts empty — same quarantine discipline as state.json,
// because a panic here would kill the daemon at bootstrap.
func LoadRegistry(io fileio.FileIO, root string) (*SharedRegistry, error) {
	path := filepath.Join(root, registryFileName)
	data := SharedRegistryData{Instances: map[string]SharedInstance{}}
	if text, err := io.ReadFile(path); err != nil {
		return nil, err
	} else if text != nil {
		var file registryFile
		if err := json.Unmarshal([]byte(*text), &file); err == nil && file.Version == registryVersion {
			if file.Instances == nil {
				file.Instances = map[string]SharedInstance{}
			}
			data = file.SharedRegistryData
		} else {
			_ = io.Quarantine(path, "corrupt")
		}
	}
	return &SharedRegistry{io: io, path: path, data: data}, nil
}

func (r *SharedRegistry) List() []SharedInstance {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]SharedInstance, 0, len(r.data.Instances))
	for _, inst := range r.data.Instances {
		out = append(out, inst.snapshot())
	}
	return out
}

func (r *SharedRegistry) Get(id string) *SharedInstance {
	r.mu.Lock()
	defer r.mu.Unlock()
	if inst, ok := r.data.Instances[id]; ok {
		copy := inst.snapshot()
		return &copy
	}
	return nil
}

// snapshot copies Attachments, the one field Update changes in place: a reader
// outside the mutex must not share it.
func (i SharedInstance) snapshot() SharedInstance {
	i.Attachments = maps.Clone(i.Attachments)
	return i
}

// Update mutates + persists atomically. The closure runs under the registry
// mutex; keep it small. The file write happens under the same mutex: writing
// after unlocking let two concurrent updates land on disk out of order. The
// closure works on a copy, so a change whose write failed is not kept in memory
// either: the caller was told it did not happen.
func (r *SharedRegistry) Update(fn func(*SharedRegistryData) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := SharedRegistryData{Instances: make(map[string]SharedInstance, len(r.data.Instances))}
	for id, instance := range r.data.Instances {
		next.Instances[id] = instance.snapshot()
	}
	if err := fn(&next); err != nil {
		return err
	}
	text, err := json.MarshalIndent(&registryFile{registryVersion, next}, "", "  ")
	if err != nil {
		return err
	}
	if err := r.io.WriteFile(r.path, string(text)); err != nil {
		return err
	}
	r.data = next
	return nil
}

func (r *SharedRegistry) Remove(id string) (*SharedInstance, error) {
	var removed *SharedInstance
	err := r.Update(func(d *SharedRegistryData) error {
		if inst, ok := d.Instances[id]; ok {
			copy := inst
			removed = &copy
			delete(d.Instances, id)
		}
		return nil
	})
	return removed, err
}
