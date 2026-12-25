package configfile

import (
	"strings"
	"testing"
)

// The service id and artifact version are folder names under the runtime
// directory, and installing moves whatever is at that path aside: a value that
// climbs out would move the project itself.
func TestArtifactNamesStayInsideTheRuntimeDirectory(t *testing.T) {
	config := func(id, version string) string {
		return `version: 1
services:
  "` + id + `":
    artifact: { version: "` + version + `", script: pack.sh }
    run: { argv: ["{installDir}/bin"] }
    readiness: { kind: process }
`
	}
	for _, c := range [][2]string{{"db", ".."}, {"db", "."}, {"db", "../../.."}, {"db", "1/2"}, {"..", "1"}, {"a/../..", "1"}} {
		if _, err := loadYAML(t, config(c[0], c[1])); err == nil || !strings.Contains(err.Error(), "path separator") {
			t.Errorf("service %q version %q: %v", c[0], c[1], err)
		}
	}
	if _, err := loadYAML(t, config("db", "16.4-rc1+2")); err != nil {
		t.Errorf("a normal version: %v", err)
	}
}
