package cli

import (
	"errors"
	"io"
	"os"

	"github.com/ngosangns/hearth/go/internal/omap"
	"github.com/ngosangns/hearth/go/internal/shared"
)

func runSharedCatalog(io *Io, flags *Flags, rest []string) (int, error) {
	if len(rest) == 0 {
		return 0, usageErr(catalogUsage)
	}
	action := rest[0]
	if flags.Reveal && action != "get" {
		return 0, usageErr("--reveal is only supported by `shared catalog get`")
	}
	if flags.Yes && action != "set" && action != "remove" {
		return 0, usageErr("--yes is only supported by `shared catalog set` and `shared catalog remove`")
	}
	path, err := shared.ResolveCatalogPath(shared.SharedRoot(), os.Getenv("HEARTH_SHARED_CATALOG"))
	if err != nil {
		return 0, failErr(ExitUnavailable, err.Error())
	}
	// `path` only prints, and `init` asks for an empty file.
	switch action {
	case "validate", "get", "set", "remove":
		seedStarterCatalog(io)
	}
	switch action {
	case "path":
		if len(rest) != 1 {
			return 0, usageErr(catalogUsage)
		}
		writeCatalogStatus(io, flags.JSON, path, "exists", catalogFileExists(path))
		return 0, nil
	case "init":
		if len(rest) != 1 {
			return 0, usageErr(catalogUsage)
		}
		if err := shared.InitCatalogFile(path); err != nil {
			if errors.Is(err, shared.ErrCatalogExists) {
				return 0, failErr(ExitConflict, err.Error())
			}
			return 0, failErr(ExitFailed, err.Error())
		}
		writeCatalogStatus(io, flags.JSON, path, "created", true)
		return 0, nil
	case "validate":
		if len(rest) != 1 {
			return 0, usageErr(catalogUsage)
		}
		if err := shared.ValidateCatalogFile(path); err != nil {
			return 0, failErr(ExitFailed, err.Error())
		}
		writeCatalogStatus(io, flags.JSON, path, "ok", true)
		return 0, nil
	case "get":
		if len(rest) != 2 {
			return 0, usageErr(catalogUsage)
		}
		if _, err := parseSharedID(&rest[1]); err != nil {
			return 0, err
		}
		recipe, err := shared.GetCatalogRecipe(path, rest[1])
		if err != nil {
			return 0, failErr(ExitFailed, err.Error())
		}
		emitSharedJSON(io, recipe, !flags.Reveal)
		return 0, nil
	case "set":
		if len(rest) != 3 {
			return 0, usageErr(catalogUsage)
		}
		if _, err := parseSharedID(&rest[1]); err != nil {
			return 0, err
		}
		present, err := shared.CatalogHasRecipe(path, rest[1])
		if err != nil {
			return 0, failErr(ExitFailed, err.Error())
		}
		if present {
			if err := requireYes(io, flags.Yes, "replacing "+rest[1]+" needs confirmation"); err != nil {
				return 0, err
			}
		}
		body, err := readRecipeFile(rest[2])
		if err != nil {
			return 0, failErr(ExitFailed, err.Error())
		}
		// A recipe that appeared since the check above was not confirmed.
		replaced, err := shared.UpsertCatalogRecipe(path, rest[1], body, present || flags.Yes)
		if errors.Is(err, shared.ErrRecipePresent) {
			return 0, failErrHint(ExitNeedsConfirm, err.Error(), "pass --yes")
		}
		if err != nil {
			return 0, failErr(ExitFailed, err.Error())
		}
		if flags.JSON {
			doc := omap.New()
			doc.Set("path", path)
			doc.Set("id", rest[1])
			doc.Set("replaced", replaced)
			out(io, compactJSON(doc))
			return 0, nil
		}
		verb := "added"
		if replaced {
			verb = "replaced"
		}
		out(io, verb+" "+rest[1])
		return 0, nil
	case "remove":
		if len(rest) != 2 {
			return 0, usageErr(catalogUsage)
		}
		if _, err := parseSharedID(&rest[1]); err != nil {
			return 0, err
		}
		if err := requireYes(io, flags.Yes, "removing "+rest[1]+" from the catalog needs confirmation"); err != nil {
			return 0, err
		}
		if err := shared.RemoveCatalogRecipe(path, rest[1]); err != nil {
			return 0, failErr(ExitFailed, err.Error())
		}
		if flags.JSON {
			writeCatalogStatus(io, true, path, "removed", rest[1])
		} else {
			out(io, "removed "+rest[1])
		}
		return 0, nil
	default:
		return 0, usageErr(catalogUsage)
	}
}

// seedStarterCatalog fills in the starter files this machine lacks. A failure is
// reported and the command goes on to read whatever is there.
func seedStarterCatalog(io *Io) {
	if err := shared.SeedStarterCatalog(shared.SharedRoot(), os.Getenv("HEARTH_SHARED_CATALOG")); err != nil {
		errOut(io, "starter catalog: "+err.Error())
	}
}

func catalogFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func writeCatalogStatus(io *Io, jsonMode bool, path, field string, value any) {
	if !jsonMode {
		if field == "exists" {
			out(io, path)
			return
		}
		if field == "created" {
			out(io, "created "+path)
			return
		}
		if field == "ok" {
			out(io, "ok "+path)
			return
		}
	}
	doc := omap.New()
	doc.Set("path", path)
	doc.Set(field, value)
	if jsonMode {
		out(io, compactJSON(doc))
		return
	}
	out(io, prettyJSON(doc))
}

func readRecipeFile(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}
