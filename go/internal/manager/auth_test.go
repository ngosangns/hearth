package manager

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/shared"
	"github.com/ngosangns/hearth/go/internal/state"
)

// Every route except /healthz needs the current bearer token and the current
// protocol. A refused call must not do its work: these routes start and stop
// processes and delete shared data.
func TestEveryRouteRefusesStrangers(t *testing.T) {
	root := t.TempDir()
	ctx, err := shared.NewContext(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Bootstrap(HearthManagerOptions{Root: &root, Shared: ctx, Catalog: catalog.ServiceCatalog{
		Services: []catalog.ServiceDefinition{regressionService("job", "sleep 30", "process")},
		Groups:   map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (&StopServicesOnDrop{Manager: m}).Stop(); m.CloseServer() })

	body := `{"requestId":"x","serviceId":"job","action":"start","serviceIds":["job"],"service":"a@1","stopServices":true}`
	call := func(method, path, authorization, protocol string) (int, string) {
		req, _ := http.NewRequest(method, m.BaseURL()+path, strings.NewReader(body))
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		if protocol != "" {
			req.Header.Set("x-hearth-protocol", protocol)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode >= 200 && res.StatusCode < 300 && strings.HasSuffix(path, "stream") {
			return res.StatusCode, ""
		}
		answer, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(answer)
	}
	current := jsonNumber(state.ProtocolVersion)
	bearer := "Bearer " + m.BearerToken()
	checked := 0
	for _, route := range m.routes {
		path := "/" + strings.ReplaceAll(strings.Join(route.pattern, "/"), ":id", "job")
		if !route.auth {
			if path != "/healthz" {
				t.Errorf("%s %s is open to anyone", route.method, path)
			}
			continue
		}
		checked++
		for _, bad := range []string{"", "Bearer ", "Bearer wrong", m.BearerToken(), "bearer " + m.BearerToken(), bearer + "x", bearer[:len(bearer)-1]} {
			if status, answer := call(route.method, path, bad, current); status != 401 {
				t.Errorf("%s %s with Authorization %q: %d %s, want 401", route.method, path, bad, status, answer)
			}
		}
		for _, protocol := range []string{"", "2", "4", "3x", "-3", "4294967299"} {
			if status, answer := call(route.method, path, bearer, protocol); status != 426 {
				t.Errorf("%s %s with protocol %q: %d %s, want 426", route.method, path, protocol, status, answer)
			}
		}
	}
	if checked < 18 {
		t.Fatalf("only %d guarded routes; the shared routes are missing", checked)
	}
	if got := m.ServiceState("job"); got.ActualState != state.ActualStopped || got.Generation != 0 {
		t.Fatalf("a refused call started the service: %+v", got)
	}

	// Without the token, /healthz says nothing about the instance.
	_, anonymous := call("GET", "/healthz", "", "")
	_, trusted := call("GET", "/healthz", bearer, "")
	if strings.Contains(anonymous, "instanceId") || !strings.Contains(trusted, "instanceId") {
		t.Fatalf("healthz: anonymous %s, trusted %s", anonymous, trusted)
	}
}
