package tools

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/virtualben89/patchmon-mcp-go/internal/fakepatchmon"
	"github.com/virtualben89/patchmon-mcp-go/internal/patchmon"
)

type env struct {
	fake  *fakepatchmon.Server
	cs    *mcp.ClientSession
	names []string
}

func setup(t *testing.T, key string, opts Options) *env {
	t.Helper()
	fake := fakepatchmon.New()
	ts := httptest.NewServer(fake)
	t.Cleanup(ts.Close)
	client, err := patchmon.New(patchmon.Options{BaseURL: ts.URL, TokenKey: key, TokenSecret: key + "-secret", Timeout: 5 * time.Second, Backoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	names := Register(srv, client, opts)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return &env{fake, cs, names}
}

func (e *env) raw(t *testing.T, name string, args any) (string, bool) {
	t.Helper()
	res, err := e.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

// ok calls a tool that must succeed and decodes its JSON.
func (e *env) ok(t *testing.T, name string, args any) map[string]any {
	t.Helper()
	text, isErr := e.raw(t, name, args)
	if isErr {
		t.Fatalf("%s %v: %s", name, args, text)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *env) fails(t *testing.T, name string, args any, want ...string) {
	t.Helper()
	text, isErr := e.raw(t, name, args)
	if !isErr {
		t.Fatalf("%s %v must fail, got %s", name, args, text)
	}
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s %v: %q lacks %q", name, args, text, w)
		}
	}
}

func items(m map[string]any, key, field string) []string {
	var out []string
	list, _ := m[key].([]any)
	for _, it := range list {
		s, _ := it.(map[string]any)[field].(string)
		out = append(out, s)
	}
	return out
}

func want(t *testing.T, got []string, exp ...string) {
	t.Helper()
	if !slices.Equal(got, exp) {
		t.Errorf("got %v, want %v", got, exp)
	}
}

type a = map[string]any

var delOpts = Options{AllowDelete: true}

var readTools = []string{"list_hosts", "get_host", "list_host_packages", "list_package_reports", "get_agent_queue", "get_patch_summary", "find_package"}

func TestDeleteToolOnlyRegisteredWhenAllowed(t *testing.T) {
	want(t, setup(t, "full", Options{}).names, readTools...)
	want(t, setup(t, "full", delOpts).names, append(slices.Clone(readTools), "delete_host")...)
}

func TestSchemasArePortableAndAnnotated(t *testing.T) {
	e := setup(t, "full", delOpts)
	res, err := e.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		b, _ := json.Marshal(tool.InputSchema)
		s := string(b)
		for _, bad := range []string{`"$ref"`, `"type":[`, `"default":`, `"anyOf"`, `"oneOf"`} {
			if strings.Contains(s, bad) {
				t.Errorf("%s: schema contains %s: %s", tool.Name, bad, s)
			}
		}
		an := tool.Annotations
		if tool.Name == "delete_host" {
			if an.ReadOnlyHint || an.DestructiveHint == nil || !*an.DestructiveHint {
				t.Errorf("delete_host annotations %+v", an)
			}
		} else if !an.ReadOnlyHint {
			t.Errorf("%s not read-only", tool.Name)
		}
	}
}

func TestEveryToolSurvivesNilAndEmptyArguments(t *testing.T) {
	e := setup(t, "full", delOpts)
	for _, n := range e.names {
		e.raw(t, n, nil)
		e.raw(t, n, a{})
	}
	e.ok(t, "list_hosts", nil) // server still alive
}

func TestListHostsFiltersAndPages(t *testing.T) {
	e := setup(t, "ro", Options{})
	all := e.ok(t, "list_hosts", nil)
	want(t, items(all, "hosts", "friendly_name"), "db-01", "old-box", "web-01")
	want(t, items(e.ok(t, "list_hosts", a{"needs_reboot": true}), "hosts", "friendly_name"), "web-01")
	want(t, items(e.ok(t, "list_hosts", a{"has_security_updates": true}), "hosts", "friendly_name"), "old-box", "web-01")
	want(t, items(e.ok(t, "list_hosts", a{"has_security_updates": false}), "hosts", "friendly_name"), "db-01")
	want(t, items(e.ok(t, "list_hosts", a{"reporting_state": "stale"}), "hosts", "friendly_name"), "old-box")
	want(t, items(e.ok(t, "list_hosts", a{"search": "WEB"}), "hosts", "friendly_name"), "web-01")
	p := e.ok(t, "list_hosts", a{"limit": 2})
	if p["total"].(float64) != 3 || p["next_offset"].(float64) != 2 {
		t.Errorf("paging %v", p)
	}
	last := e.ok(t, "list_hosts", a{"limit": 2, "offset": 2})
	if _, more := last["next_offset"]; more || len(items(last, "hosts", "id")) != 1 {
		t.Errorf("last page %v", last)
	}
	e.fails(t, "list_hosts", a{"limit": 1000}, "limit")
	e.fails(t, "list_hosts", a{"reporting_state": "nope"}, "reporting_state")
}

func TestListHostsWarnsAboutGroupsPatchMonDropped(t *testing.T) {
	e := setup(t, "ro", Options{})
	m := e.ok(t, "list_hosts", a{"group": "production,prodction"})
	want(t, items(m, "hosts", "friendly_name"), "db-01", "web-01")
	if w, _ := json.Marshal(m["warnings"]); !strings.Contains(string(w), "prodction") || strings.Contains(string(w), `\"production\"`) {
		t.Errorf("warnings %s", w)
	}
	if m := e.ok(t, "list_hosts", a{"group": fakepatchmon.GroupID}); m["warnings"] != nil {
		t.Errorf("UUID group warned: %v", m["warnings"])
	}
	// A filter that empties the page must not produce a false group warning.
	if m := e.ok(t, "list_hosts", a{"group": "production", "search": "zzz"}); m["warnings"] != nil {
		t.Errorf("warned: %v", m["warnings"])
	}
}

func TestGetHostByNameAndSections(t *testing.T) {
	e := setup(t, "ro", Options{})
	m := e.ok(t, "get_host", a{"host": "WEB-01"})
	if m["id"] != fakepatchmon.WebID || m["info"] == nil || m["stats"] == nil || m["notes"] != nil {
		t.Errorf("default sections %v", m)
	}
	text, _ := e.raw(t, "get_host", a{"host": "web01", "sections": []string{"notes"}})
	if !strings.Contains(text, "<a&b>") {
		t.Errorf("HTML escaped or wrong: %s", text)
	}
	m = e.ok(t, "get_host", a{"host": fakepatchmon.DBID, "sections": []string{"system", "network", "integrations"}})
	if m["system"] == nil || m["network"] == nil || m["integrations"] == nil {
		t.Errorf("sections %v", m)
	}
	e.fails(t, "get_host", a{"host": "nope"}, "list_hosts")
	e.fails(t, "get_host", a{"host": ".."}, "list_hosts")
	e.fails(t, "get_host", a{"host": "web-01", "sections": []string{"bogus"}}, "sections")
	e.fails(t, "get_host", a{"host": "00000000-0000-4000-8000-000000000000"}, "Host not found")
}

func TestGetHostAmbiguousName(t *testing.T) {
	e := setup(t, "ro", Options{})
	e.fake.Hosts[1].Hostname = "web01"
	e.fails(t, "get_host", a{"host": "web01"}, fakepatchmon.WebID, fakepatchmon.DBID)
}

func TestGetHostReportsPartialFailure(t *testing.T) {
	e := setup(t, "ro", Options{})
	e.fake.Fail["/stats"] = 500
	m := e.ok(t, "get_host", a{"host": "web-01"})
	if m["info"] == nil || m["errors"].(map[string]any)["stats"] == nil {
		t.Errorf("%v", m)
	}
	e.fails(t, "get_host", a{"host": "web-01", "sections": []string{"stats"}}, "HTTP 500")
}

func TestListHostPackages(t *testing.T) {
	e := setup(t, "ro", Options{})
	m := e.ok(t, "list_host_packages", a{"host": "web-01"})
	want(t, items(m, "packages", "name"), "bash", "curl", "openssl")
	if m["packages"].([]any)[0].(map[string]any)["description"] != nil {
		t.Error("slim output has description")
	}
	want(t, items(e.ok(t, "list_host_packages", a{"host": "web-01", "updates_only": true}), "packages", "name"), "curl", "openssl")
	if !strings.Contains(strings.Join(e.fake.Requests(), "\n"), "/packages?updates_only=true") {
		t.Error("updates_only not sent upstream")
	}
	want(t, items(e.ok(t, "list_host_packages", a{"host": "web-01", "security_only": true}), "packages", "name"), "openssl")
	f := e.ok(t, "list_host_packages", a{"host": "web-01", "search": "CUR", "full": true})
	want(t, items(f, "packages", "description"), "about curl")
	if p := e.ok(t, "list_host_packages", a{"host": "web-01", "limit": 1}); p["next_offset"].(float64) != 1 || p["total"].(float64) != 3 {
		t.Errorf("%v", p)
	}
}

func TestReportsAndQueue(t *testing.T) {
	e := setup(t, "ro", Options{})
	e.ok(t, "list_package_reports", a{"host": "web-01", "limit": 5})
	e.ok(t, "list_package_reports", a{"host": "web-01"})
	log := strings.Join(e.fake.Requests(), "\n")
	if !strings.Contains(log, "package_reports?limit=5") || !strings.Contains(log, "package_reports?limit=10") {
		t.Error(log)
	}
	// PatchMon silently replaces out-of-range limits by 10: reject them here.
	e.fails(t, "list_package_reports", a{"host": "web-01", "limit": 101}, "limit")
	e.fails(t, "get_agent_queue", a{"host": "web-01", "limit": -1}, "limit")
	text, _ := e.raw(t, "get_agent_queue", a{"host": "web-01"})
	if strings.Contains(text, "long output") || !strings.Contains(text, "report_now") {
		t.Error(text)
	}
	if text, _ = e.raw(t, "get_agent_queue", a{"host": "web-01", "full": true}); !strings.Contains(text, "long output") {
		t.Error(text)
	}
}

func TestPatchSummary(t *testing.T) {
	e := setup(t, "ro", Options{})
	m := e.ok(t, "get_patch_summary", nil)
	for k, v := range map[string]float64{"hosts": 3, "updates": 4, "security_updates": 2, "hosts_needing_reboot": 1, "hosts_with_security_updates": 2} {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
	if m["reporting_state"].(map[string]any)["stale"] != 1.0 || m["effective_status"].(map[string]any)["inactive"] != 1.0 {
		t.Errorf("%v", m)
	}
	want(t, items(m, "reboot_needed", "friendly_name"), "web-01")
	want(t, items(m, "not_reporting", "friendly_name"), "old-box")
	if got := items(e.ok(t, "get_patch_summary", a{"top": 1}), "most_security_updates", "friendly_name"); len(got) != 1 {
		t.Error(got)
	}
	if m := e.ok(t, "get_patch_summary", a{"group": "nope"}); m["hosts"] != 0.0 || m["warnings"] == nil {
		t.Errorf("%v", m)
	}
}

func TestFindPackage(t *testing.T) {
	e := setup(t, "ro", Options{})
	m := e.ok(t, "find_package", a{"name": "ssl"})
	want(t, items(m, "matches", "host"), "db-01", "old-box", "web-01")
	if m["hosts_searched"] != 3.0 || m["truncated"] != nil {
		t.Errorf("%v", m)
	}
	want(t, items(e.ok(t, "find_package", a{"name": "openssl", "exact": true}), "matches", "host"), "db-01", "web-01")
	want(t, items(e.ok(t, "find_package", a{"name": "openssl", "updates_only": true}), "matches", "host"), "web-01")
	e.fails(t, "find_package", a{"name": " "}, "name")
	e.fake.Fail[fakepatchmon.DBID+"/packages"] = 500
	m = e.ok(t, "find_package", a{"name": "openssl"})
	want(t, items(m, "failed_hosts", "host"), "db-01")
	want(t, items(m, "matches", "host"), "web-01")
	if m["incomplete"] != true {
		t.Errorf("%v", m)
	}
}

func TestFindPackageTruncation(t *testing.T) {
	e := setup(t, "ro", Options{})
	m := e.ok(t, "find_package", a{"name": "ssl", "max_hosts": 1})
	if m["truncated"] != true || m["incomplete"] != true || m["hosts_searched"] != 1.0 || m["hosts_total"] != 3.0 {
		t.Errorf("%v", m)
	}
	m = e.ok(t, "find_package", a{"name": "ssl", "limit": 1})
	if m["truncated"] != true || len(items(m, "matches", "host")) != 1 || m["matches_total"] != 3.0 {
		t.Errorf("%v", m)
	}
}

func TestFindPackageAllFailed(t *testing.T) {
	e := setup(t, "ro", Options{})
	e.fake.Fail["/packages"] = 500
	e.fails(t, "find_package", a{"name": "ssl"}, "HTTP 500")
}

func TestScopeAndAuthErrors(t *testing.T) {
	setup(t, "none", Options{}).fails(t, "list_hosts", nil, "host:get")
	setup(t, "off", Options{}).fails(t, "list_hosts", nil, "disabled")
	e := setup(t, "ro", delOpts)
	e.fails(t, "delete_host", a{"id": fakepatchmon.OldID, "expected_name": "old-box"}, "host:delete")
	if len(e.fake.Hosts) != 3 {
		t.Fatal("deleted")
	}
}

func deletes(e *env) int {
	n := 0
	for _, r := range e.fake.Requests() {
		if strings.HasPrefix(r, "DELETE") {
			n++
		}
	}
	return n
}

func TestDeleteHostRequiresMatchingName(t *testing.T) {
	e := setup(t, "full", delOpts)
	e.fails(t, "delete_host", a{"id": fakepatchmon.OldID, "expected_name": "web-01"}, "old-box")
	e.fails(t, "delete_host", a{"id": fakepatchmon.OldID, "expected_name": ""}, "expected_name")
	e.fails(t, "delete_host", a{"id": "old-box", "expected_name": "old-box"}, "UUID")
	if deletes(e) != 0 {
		t.Fatal("DELETE was sent")
	}
	m := e.ok(t, "delete_host", a{"id": fakepatchmon.OldID, "expected_name": "old-box"})
	if deletes(e) != 1 || len(e.fake.Hosts) != 2 || m["deleted"] == nil {
		t.Errorf("%v", m)
	}
}

func TestDeleteHostDryRun(t *testing.T) {
	e := setup(t, "full", Options{AllowDelete: true, DryRun: true})
	m := e.ok(t, "delete_host", a{"id": fakepatchmon.OldID, "expected_name": "oldbox"})
	if m["dry_run"] != true || deletes(e) != 0 {
		t.Errorf("%v", m)
	}
}

func TestDeleteHostAmbiguousFailureIsNotRetried(t *testing.T) {
	e := setup(t, "full", delOpts)
	e.fake.Fail[fakepatchmon.OldID] = 502 // the DELETE path; GET .../info still works
	e.fails(t, "delete_host", a{"id": fakepatchmon.OldID, "expected_name": "old-box"}, "may have been deleted")
	if deletes(e) != 1 {
		t.Fatalf("%d DELETEs", deletes(e))
	}
}

// PatchMon answers 200 with zeros for the stats and reports of unknown hosts;
// that must not look like a fully patched host.
func TestUnknownUUIDIsAnError(t *testing.T) {
	e := setup(t, "ro", Options{})
	const id = "00000000-0000-4000-8000-000000000000"
	for name, args := range map[string]map[string]any{
		"get_host":             {"host": id, "sections": []string{"stats"}},
		"list_host_packages":   {"host": id},
		"list_package_reports": {"host": id},
		"get_agent_queue":      {"host": id},
	} {
		e.fails(t, name, args, "404", "Host not found")
	}
}

// A name shared by two hosts proves nothing about which one is meant.
func TestDeleteHostRefusesSharedName(t *testing.T) {
	e := setup(t, "full", delOpts)
	e.fake.Hosts[1].Hostname = "WEB-01" // db-01 now has web-01's friendly name as hostname
	for _, id := range []string{fakepatchmon.WebID, fakepatchmon.DBID} {
		name := "web-01"
		if id == fakepatchmon.DBID {
			name = "WEB-01"
		}
		e.fails(t, "delete_host", a{"id": id, "expected_name": name}, "nothing was deleted", fakepatchmon.WebID, fakepatchmon.DBID)
	}
	if deletes(e) != 0 {
		t.Fatal("DELETE was sent")
	}
	e.ok(t, "delete_host", a{"id": fakepatchmon.DBID, "expected_name": "db-01"})
}

func TestMissingCountsAreAnError(t *testing.T) {
	e := setup(t, "ro", Options{})
	e.fake.OmitCounts = true
	e.fails(t, "get_patch_summary", a{}, "updates_count")
	e.fails(t, "list_hosts", a{"has_security_updates": false}, "updates_count")
}
