package manager

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/shared"
	"github.com/ngosangns/hearth/go/internal/state"
)

type apiCall struct {
	method, path, body string
	status             int
	// want is the error code for a refusal, or a fragment of the answer.
	want string
}

func api(t *testing.T, m *HearthManager, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, m.BaseURL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+m.BearerToken())
	req.Header.Set("x-hearth-protocol", jsonNumber(state.ProtocolVersion))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func checkAPI(t *testing.T, m *HearthManager, calls []apiCall) {
	t.Helper()
	for _, c := range calls {
		status, answer := api(t, m, c.method, c.path, c.body)
		want := c.want
		if status >= 400 && want != "" {
			want = `"code":"` + want + `"`
		}
		if status != c.status || !strings.Contains(answer, want) {
			t.Errorf("%s %s %.120s: %d %.300s; want %d %s", c.method, c.path, c.body, status, answer, c.status, c.want)
		}
	}
}

// settle waits for an accepted operation and returns its final status.
func settle(t *testing.T, m *HearthManager, body string) string {
	t.Helper()
	var accepted struct{ Operation state.Operation }
	if err := json.Unmarshal([]byte(body), &accepted); err != nil || accepted.Operation.ID == "" {
		t.Fatalf("no operation in %s", body)
	}
	var last state.Operation
	regressionWait(t, "operation "+accepted.Operation.ID, 30*time.Second, func() bool {
		_, raw := api(t, m, "GET", "/v1/operations/"+accepted.Operation.ID, "")
		var got struct{ Operation state.Operation }
		_ = json.Unmarshal([]byte(raw), &got)
		last = got.Operation
		return last.Status == state.OpStatusSucceeded || last.Status == state.OpStatusFailed
	})
	return string(last.Status)
}

func routesBoot(t *testing.T) *HearthManager {
	off := regressionService("off", "sleep 30", "process")
	off.Disabled = true
	unresolved := catalog.ServiceDefinition{ID: "todo", Profiles: catalog.ServiceProfiles{Run: catalog.ServiceRunProfile{
		CommandStatus: "unresolved", Readiness: catalog.ReadinessSpec{Kind: "process"}}}}
	return regressionBoot(t, regressionService("web", "echo hello; exec sleep 30", "process"), off, unresolved)
}

func TestOperationRoutes(t *testing.T) {
	m := routesBoot(t)
	op := func(body string) apiCall { return apiCall{"POST", "/v1/operations", body, 400, "invalid_request"} }
	bulk := func(body string) apiCall {
		return apiCall{"POST", "/v1/operations/bulk-start", body, 400, "invalid_targets"}
	}
	long := strings.Repeat("r", 129)
	checkAPI(t, m, []apiCall{
		{"POST", "/v1/operations", `{`, 400, "invalid_json"},
		op(`[]`),
		op(`{}`),
		op(`{"requestId":"a","serviceId":"web","action":"start","extra":1}`),
		op(`{"requestId":"","serviceId":"web","action":"start"}`),
		op(`{"requestId":"` + long + `","serviceId":"web","action":"start"}`),
		op(`{"requestId":7,"serviceId":"web","action":"start"}`),
		op(`{"requestId":"a","serviceId":"web","action":"start","killUnowned":"yes"}`),
		op(`{"requestId":"a","serviceId":"web","action":"stop","killUnowned":true}`),
		{"POST", "/v1/operations", `{"requestId":"a","serviceId":"nope","action":"start"}`, 400, "invalid_service"},
		{"POST", "/v1/operations", `{"requestId":"a","serviceId":"web","action":"kill"}`, 400, "invalid_action"},
		{"POST", "/v1/operations", `{"requestId":"a","serviceId":"off","action":"start"}`, 409, "service_disabled"},
		{"POST", "/v1/operations/bulk-start", `nope`, 400, "invalid_json"},
		bulk(`{"requestId":"b","targets":[]}`),
		bulk(`{"requestId":"b","targets":"web"}`),
		bulk(`{"requestId":"b","targets":["web","web"]}`),
		bulk(`{"requestId":"b","targets":["web","nope"]}`),
		bulk(`{"requestId":"b","targets":["off"]}`),
		{"POST", "/v1/operations/bulk-start", `{"requestId":"b","targets":["todo"]}`, 409, "unsupported_service"},
		{"POST", "/v1/operations/bulk-start", `{"requestId":"b","targets":["web"],"killUnowned":1}`, 400, "invalid_request"},
		{"POST", "/v1/operations/bulk-start", `{"requestId":"","targets":["web"]}`, 400, "invalid_request"},
		{"GET", "/v1/operations/nope", "", 404, "operation_not_found"},
		{"GET", "/v1/nothing", "", 404, ""},
		{"DELETE", "/v1/operations", "", 404, ""},
	})
	if got := m.ServiceState("web"); got.Generation != 0 {
		t.Fatalf("a refused request started the service: %+v", got)
	}

	// A disabled service can still be asked about.
	status, body := api(t, m, "POST", "/v1/operations", `{"requestId":"s","serviceId":"off","action":"status"}`)
	if status != 202 || settle(t, m, body) != "succeeded" {
		t.Fatalf("status of a disabled service: %d %s", status, body)
	}

	// A bulk start skips the disabled one; a retry is the same operation and
	// the same id for another request is refused.
	start := `{"requestId":"go","targets":["web","off"]}`
	status, body = api(t, m, "POST", "/v1/operations/bulk-start", start)
	if status != 202 || settle(t, m, body) != "succeeded" {
		t.Fatalf("bulk: %d %s", status, body)
	}
	generation := m.ServiceState("web").Generation
	_, again := api(t, m, "POST", "/v1/operations/bulk-start", start)
	if settle(t, m, again) != "succeeded" || m.ServiceState("web").Generation != generation {
		t.Fatal("a retried bulk start ran again")
	}
	checkAPI(t, m, []apiCall{
		{"POST", "/v1/operations", `{"requestId":"go","serviceId":"web","action":"stop"}`, 409, "request_id_conflict"},
		{"POST", "/v1/operations/bulk-start", `{"requestId":"s","targets":["web"]}`, 409, "request_id_conflict"},
		{"GET", "/v1/services", "", 200, `"web"`},
		{"GET", "/v1/manager", "", 200, `"protocolVersion"`},
		{"GET", "/v1/catalog", "", 200, `"web"`},
		{"GET", "/v1/urls", "", 200, `"urls"`},
		{"GET", "/healthz", "", 200, ""},
	})

	for i, action := range []string{"restart", "status", "stop"} {
		status, body := api(t, m, "POST", "/v1/operations", fmt.Sprintf(`{"requestId":"a%d","serviceId":"web","action":%q}`, i, action))
		if status != 202 || settle(t, m, body) != "succeeded" {
			t.Fatalf("%s: %d %s", action, status, body)
		}
	}
	if got := m.ServiceState("web").ActualState; got != state.ActualStopped {
		t.Fatalf("after stop: %s", got)
	}
}

func TestLogAndEventRoutes(t *testing.T) {
	m := routesBoot(t)
	_, body := api(t, m, "POST", "/v1/operations", `{"requestId":"a","serviceId":"web","action":"start"}`)
	settle(t, m, body)
	regressionWait(t, "log line", 10*time.Second, func() bool {
		_, raw := api(t, m, "GET", "/v1/logs/web", "")
		return strings.Contains(raw, "hello")
	})
	daemonLog := filepath.Join(m.runtimeDirectory, daemonLogName)
	// A tail that would begin in the middle of "é".
	if err := os.WriteFile(daemonLog, []byte("aaaé-tail"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkAPI(t, m, []apiCall{
		{"GET", "/v1/logs/web?limit=1&cursor=0&generation=1", "", 200, `"data"`},
		{"GET", "/v1/logs/nope", "", 404, "service_not_found"},
		{"GET", "/v1/logs/web?cursor=-1", "", 400, "invalid_cursor"},
		{"GET", "/v1/logs/web?limit=0", "", 400, "invalid_limit"},
		{"GET", "/v1/logs/web?limit=x", "", 400, "invalid_limit"},
		{"GET", "/v1/logs/web?generation=x", "", 400, "invalid_generation"},
		{"GET", "/v1/daemon/log", "", 200, "aaaé-tail"},
		{"GET", "/v1/daemon/log?bytes=6", "", 200, `"data":"-tail"`},
		{"GET", "/v1/daemon/log?bytes=0", "", 400, "invalid_bytes"},
		{"GET", "/v1/daemon/log?bytes=1048577", "", 400, "invalid_bytes"},
		{"GET", "/v1/events", "", 200, `"reset":false`},
		{"GET", "/v1/events?epoch=other&after=1", "", 200, `"reset":true`},
		{"GET", "/v1/events?after=x", "", 400, "invalid_cursor"},
		{"GET", "/v1/events/stream?after=x", "", 400, "invalid_cursor"},
		{"GET", "/v1/events/stream?after=1&epoch=other", "", 200, "reset"},
	})
	if err := os.Remove(daemonLog); err != nil {
		t.Fatal(err)
	}
	checkAPI(t, m, []apiCall{{"GET", "/v1/daemon/log", "", 200, `"data":""`}})
	if err := os.Mkdir(daemonLog, 0o700); err != nil {
		t.Fatal(err)
	}
	checkAPI(t, m, []apiCall{{"GET", "/v1/daemon/log", "", 500, "daemon_log_unreadable"}})
}

func TestReloadAndShutdownRoutes(t *testing.T) {
	m := routesBoot(t)
	next, _ := json.Marshal(catalog.ServiceCatalog{Services: []catalog.ServiceDefinition{regressionService("api", "sleep 30", "process")},
		Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted})
	reload := `{"requestId":"r1","catalog":` + string(next) + `}`
	bad := func(c string) apiCall {
		return apiCall{"POST", "/v1/manager/reload", `{"requestId":"x","catalog":` + c + `}`, 400, "invalid_catalog"}
	}
	checkAPI(t, m, []apiCall{
		{"POST", "/v1/manager/reload", `{`, 400, "invalid_json"},
		{"POST", "/v1/manager/reload", `{"requestId":"x"}`, 400, "invalid_request"},
		{"POST", "/v1/manager/reload", `{"requestId":"","catalog":{}}`, 400, "invalid_request"},
		bad(`[]`),
		bad(`{"services":{},"groups":{}}`),
		bad(`{"services":[],"groups":{},"startFailurePolicy":1}`),
		bad(`{"services":[1],"groups":{}}`),
		{"POST", "/v1/manager/shutdown", `{"requestId":"q","mode":"now"}`, 400, "invalid_shutdown_mode"},
		{"POST", "/v1/manager/shutdown", `{"requestId":"q","mode":1}`, 400, "invalid_shutdown_mode"},
		{"POST", "/v1/manager/shutdown", `{}`, 400, "invalid_request"},
		{"POST", "/v1/manager/shutdown", `x`, 400, "invalid_json"},
		{"POST", "/v1/manager/reload", reload, 200, `"changed"`},
		{"POST", "/v1/manager/reload", reload, 200, `"changed"`},
		{"POST", "/v1/manager/reload", `{"requestId":"r1","catalog":{"services":[],"groups":{}}}`, 409, "request_id_conflict"},
		{"GET", "/v1/logs/web", "", 404, "service_not_found"},
	})
	_, body := api(t, m, "POST", "/v1/operations", `{"requestId":"a","serviceId":"api","action":"start"}`)
	settle(t, m, body)
	// Shutting down with a service running is refused unless told what to do.
	checkAPI(t, m, []apiCall{{"POST", "/v1/manager/shutdown", `{"requestId":"q1"}`, 409, "active_services"}})
	if got := m.ServiceState("api"); got.DesiredState != state.DesiredRunning || got.Identity == nil {
		t.Fatalf("a refused shutdown touched the service: %+v", got)
	}
}

// The shared routes: each refuses what it cannot act on, and the whole
// install, attach, detach, remove round works over HTTP.
func TestSharedRoutes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	catalogDir := t.TempDir()
	catalogPath := filepath.Join(catalogDir, "catalog.json")
	root := filepath.Join(home, ".hearth", "shared")
	ctx, err := shared.NewContext(root, &catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Bootstrap(HearthManagerOptions{Root: &root, Shared: ctx, Catalog: catalog.ServiceCatalog{
		Services: []catalog.ServiceDefinition{}, Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (&StopServicesOnDrop{Manager: m}).Stop(); m.CloseServer() })
	post := func(path, body string, status int, want string) apiCall {
		return apiCall{"POST", "/v1/shared/" + path, body, status, want}
	}
	checkAPI(t, m, []apiCall{
		{"GET", "/v1/shared", "", 200, `"instances":[]`},
		{"GET", "/v1/shared/catalog", "", 404, "catalog_unavailable"},
		post("install", `{"service":"echo@1.0.0"}`, 404, "catalog_unavailable"),
	})
	recipe := fmt.Sprintf(`{"version":1,"services":{
	 "echo":{"versions":{"1.0.0":{
	  "artifacts":{%q:{"script":"pack.sh","sha256":%q}},
	  "run":{"shell":"exec nc -lk {port}","exec":true},"readiness":{"kind":"tcp"},
	  "connection":{"url":"echo://127.0.0.1:{port}/{projectDb}"}}}},
	 "broken":{"versions":{"1.0.0":{
	  "artifacts":{%q:{"script":"fail.sh","sha256":%q}},
	  "run":{"shell":"exec nc -lk {port}","exec":true},"readiness":{"kind":"tcp"},"connection":{"url":"x"}}}},
	 "typo":{"versions":{"1.0.0":{
	  "artifacts":{%q:{"script":"pack.sh","sha256":%q}},
	  "run":{"shell":"exec nc -lk {port}","exec":true},"readiness":{"kind":"tcp"},
	  "connection":{"url":"x://{projectDB}"}}}}
	}}`, shared.SharedArtifactPlatform, strings.Repeat("0", 64), shared.SharedArtifactPlatform, strings.Repeat("0", 64), shared.SharedArtifactPlatform, strings.Repeat("0", 64))
	pack := "set -e\ndest=\"${@: -1}\"\nwork=\"$(mktemp -d)\"\necho ok > \"$work/marker\"\ntar -czf \"$dest\" -C \"$work\" .\nrm -rf \"$work\"\n"
	for name, content := range map[string]string{"catalog.json": recipe, "pack.sh": pack, "fail.sh": "echo boom >&2; exit 3\n"} {
		if err := os.WriteFile(filepath.Join(catalogDir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	project := t.TempDir()
	attach := fmt.Sprintf(`{"service":"echo@1.0.0","projectRoot":%q}`, project)
	checkAPI(t, m, []apiCall{
		{"GET", "/v1/shared/catalog", "", 200, `"echo"`},
		post("install", `x`, 400, "invalid_json"),
		post("install", `{}`, 400, "invalid_request"),
		post("install", `{"service":"echo"}`, 400, "invalid_service"),
		post("install", `{"service":"echo@"}`, 400, "invalid_service"),
		post("install", `{"service":"echo@1@2"}`, 400, "invalid_service"),
		post("install", `{"service":"..@1.0.0"}`, 400, "invalid_service"),
		post("install", `{"service":"a/b@1.0.0"}`, 400, "invalid_service"),
		post("install", `{"service":"nope@1.0.0"}`, 404, "unknown_shared_service"),
		post("install", `{"service":"broken@1.0.0"}`, 500, "install_failed"),
		post("attach", `x`, 400, "invalid_json"),
		post("attach", `{"service":"echo@1.0.0","args":"a"}`, 400, "invalid_request"),
		post("attach", `{"service":"echo@1.0.0","args":[1]}`, 400, "invalid_request"),
		post("attach", `{"service":"echo@1.0.0","projectRoot":""}`, 400, "invalid_request"),
		post("attach", `{"service":"echo@1.0.0","projectRoot":1}`, 400, "invalid_request"),
		post("attach", fmt.Sprintf(`{"service":"typo@1.0.0","projectRoot":%q}`, project), 500, "invalid_recipe"),
		post("install", `{"service":"echo@1.0.0"}`, 200, `"installState":"installed"`),
		post("attach", `{"service":"echo@1.0.0"}`, 200, `"port"`),
		post("attach", attach, 200, `echo://127.0.0.1:`),
		post("attach", attach, 200, `echo://127.0.0.1:`),
		{"GET", "/v1/shared", "", 200, `"echo@1.0.0"`},
		{"GET", "/v1/shared/probe", "", 400, "invalid_request"},
		{"GET", "/v1/shared/probe?service=echo&projectRoot=" + project, "", 400, "invalid_service"},
		{"GET", "/v1/shared/probe?service=echo@1.0.0&projectRoot=" + project, "", 200, `"ready":true`},
		{"GET", "/v1/shared/probe?service=echo@1.0.0&projectRoot=/elsewhere", "", 200, `"ready":false`},
		{"GET", "/v1/shared/probe?service=nope@1.0.0&projectRoot=" + project, "", 200, `"ready":false`},
		post("remove", `{"service":"nope@1.0.0"}`, 404, "unknown_shared_service"),
		post("remove", `{"service":"echo@1.0.0","force":"yes"}`, 400, "invalid_request"),
		post("remove", `{"service":"echo"}`, 400, "invalid_service"),
		post("remove", `{"service":"echo@1.0.0"}`, 409, "shared_service_attached"),
		post("detach", `x`, 400, "invalid_json"),
		post("detach", `{"service":"echo@1.0.0"}`, 400, "invalid_request"),
		post("detach", fmt.Sprintf(`{"service":"nope@1.0.0","projectRoot":%q}`, project), 404, "unknown_shared_service"),
		post("detach", fmt.Sprintf(`{"service":"echo@1.0.0","projectRoot":%q,"stopIfUnused":1}`, project), 400, "invalid_request"),
	})
	if got := m.ServiceState("echo@1.0.0"); got == nil || got.ActualState != state.ActualReady {
		t.Fatalf("a refused remove or detach stopped it: %+v", got)
	}
	data := ctx.Registry.Get("echo@1.0.0").DataDir(ctx.Root)
	if err := os.WriteFile(filepath.Join(data, "kept"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	checkAPI(t, m, []apiCall{
		post("detach", fmt.Sprintf(`{"service":"echo@1.0.0","projectRoot":%q,"stopIfUnused":true}`, project), 200, `"echo@1.0.0"`),
	})
	regressionWait(t, "stopped", 10*time.Second, func() bool { return m.ServiceState("echo@1.0.0").ActualState == state.ActualStopped })
	if _, err := os.Stat(filepath.Join(data, "kept")); err != nil {
		t.Fatalf("detach deleted data: %v", err)
	}
	checkAPI(t, m, []apiCall{post("remove", `{"service":"echo@1.0.0"}`, 200, `"removed"`)})
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("remove left the data folder: %v", err)
	}
}
