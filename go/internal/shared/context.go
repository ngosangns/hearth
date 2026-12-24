package shared

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/ngosangns/hearth/go/internal/fileio"
	"github.com/ngosangns/hearth/go/internal/syncx"
)

// Context is everything the smp daemon needs beyond HearthManager: instance
// registry, the local catalog, per-instance serialization, and port
// allocation.
type Context struct {
	Root       string
	Registry   *SharedRegistry
	Catalog    *LocalCatalog
	CatalogURL string

	io             fileio.FileIO
	instanceLocks  *syncx.KeyedLock[string]
	portAllocation sync.Mutex
}

// ResolveCatalogPath is the catalog file smp and `hearth shared list` read.
// override is HEARTH_SHARED_CATALOG: empty means <root>/catalog.json. A URL
// is rejected so an old catalog URL cannot fetch.
func ResolveCatalogPath(root, override string) (string, error) {
	path := strings.TrimSpace(override)
	if strings.Contains(path, "://") {
		return "", Errorf("HEARTH_SHARED_CATALOG must be a filesystem path, not a URL (%s)", path)
	}
	if path == "" {
		path = filepath.Join(root, CatalogFileName)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", Errorf("shared catalog path: %v", err)
	}
	return abs, nil
}

// CatalogFileURL is the file:// URL the installer uses so a relative script
// artifact resolves next to the catalog file.
func CatalogFileURL(path string) string {
	return "file://" + path
}

// NewContext opens the smp context at root. catalogPath is an optional
// filesystem path (HEARTH_SHARED_CATALOG). Empty uses <root>/catalog.json.
// The file is not read here; Document fails later when it is missing.
func NewContext(root string, catalogPath *string) (*Context, error) {
	io := fileio.New(true)
	if err := io.EnsureDirectory(root); err != nil {
		return nil, &SharedError{Message: err.Error()}
	}
	override := ""
	if catalogPath != nil {
		override = *catalogPath
	}
	path, err := ResolveCatalogPath(root, override)
	if err != nil {
		return nil, err
	}
	registry, err := LoadRegistry(io, root)
	if err != nil {
		return nil, err
	}
	return &Context{
		Root:          root,
		Registry:      registry,
		Catalog:       NewLocalCatalog(path),
		CatalogURL:    CatalogFileURL(path),
		io:            io,
		instanceLocks: syncx.NewKeyedLock[string](),
	}, nil
}

func (c *Context) RuntimeDirectory() string {
	return filepath.Join(c.Root, SharedRuntimeDirectoryName)
}

func (c *Context) DownloadsDir() string { return filepath.Join(c.Root, "downloads") }

func (c *Context) InstanceLock(id string) func() { return c.instanceLocks.Lock(id) }

func (c *Context) PortAllocationLock() func() {
	c.portAllocation.Lock()
	return func() { c.portAllocation.Unlock() }
}
