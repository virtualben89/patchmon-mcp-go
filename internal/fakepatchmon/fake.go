// Package fakepatchmon is an in-memory stand-in for PatchMon's scoped
// Integration API, used by tests. It reproduces the behaviour the server relies
// on (auth errors, scopes, group filter, limits); it is not PatchMon.
package fakepatchmon

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// Fixed host ids and group of the default data set.
const (
	WebID     = "11111111-1111-4111-8111-111111111111"
	DBID      = "22222222-2222-4222-8222-222222222222"
	OldID     = "33333333-3333-4333-8333-333333333333"
	GroupID   = "99999999-9999-4999-8999-999999999999"
	GroupName = "production"
)

// Token describes one API credential of the fake.
type Token struct {
	Secret   string
	Scopes   []string // "get", "delete"
	Disabled bool
}

// Package is one installed package of a host.
type Package struct {
	Name, Current, Available string
	Update, Security         bool
}

// Host is one fake host.
type Host struct {
	ID, Name, Hostname, Group string
	Reporting                 string // reporting | overdue | stale
	Reboot                    bool
	Notes                     string
	Packages                  []Package
}

// Server is the fake API. Fail maps a path suffix to a status code to inject.
type Server struct {
	mu     sync.Mutex
	Tokens map[string]Token
	Hosts  []Host
	Fail   map[string]int
	Log    []string // "METHOD path?query"

	OmitCounts bool // leave the update counts out of the host list
}

// New returns a fake with three hosts and the tokens full, ro, none and off
// (secret "<key>-secret").
func New() *Server {
	return &Server{
		Tokens: map[string]Token{
			"full": {Secret: "full-secret", Scopes: []string{"get", "delete"}},
			"ro":   {Secret: "ro-secret", Scopes: []string{"get"}},
			"none": {Secret: "none-secret"},
			"off":  {Secret: "off-secret", Scopes: []string{"get"}, Disabled: true},
		},
		Hosts: []Host{
			{ID: WebID, Name: "web-01", Hostname: "web01", Group: GroupName, Reporting: "reporting", Reboot: true,
				Notes: "front end <a&b>", Packages: []Package{
					{"openssl", "3.0.1", "3.0.2", true, true},
					{"curl", "8.0.0", "8.1.0", true, false},
					{"bash", "5.2", "5.2", false, false},
				}},
			{ID: DBID, Name: "db-01", Hostname: "db01", Group: GroupName, Reporting: "reporting", Packages: []Package{
				{"openssl", "3.0.2", "3.0.2", false, false},
				{"postgresql-17", "17.1", "17.2", true, false},
			}},
			{ID: OldID, Name: "old-box", Hostname: "oldbox", Reporting: "stale", Packages: []Package{
				{"libssl3", "3.0.0", "3.0.2", true, true},
			}},
		},
		Fail: map[string]int{},
	}
}

// Requests returns a copy of the request log.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Log)
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}

func (h Host) counts() (updates, security int) {
	for _, p := range h.Packages {
		if p.Update {
			updates++
			if p.Security {
				security++
			}
		}
	}
	return
}

func (h Host) groups() []map[string]string {
	if h.Group == "" {
		return []map[string]string{}
	}
	return []map[string]string{{"id": GroupID, "name": h.Group}}
}

// ServeHTTP implements the /api/v1/api routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := r.Method + " " + r.URL.Path
	if r.URL.RawQuery != "" {
		entry += "?" + r.URL.RawQuery
	}
	s.Log = append(s.Log, entry)

	path, ok := strings.CutPrefix(r.URL.Path, "/api/v1/api/hosts")
	if !ok {
		fail(w, 404, "Not found")
		return
	}
	key, secret, _ := r.BasicAuth()
	tok, known := s.Tokens[key]
	switch {
	case !known:
		fail(w, 401, "Invalid API key")
		return
	case tok.Disabled:
		fail(w, 401, "API key is disabled")
		return
	case tok.Secret != secret:
		fail(w, 401, "Invalid API secret")
		return
	}
	need := "get"
	if r.Method == http.MethodDelete {
		need = "delete"
	}
	if !slices.Contains(tok.Scopes, need) {
		reply(w, 403, map[string]string{"error": "Access denied", "message": "This API key does not have permission to " + need + " host"})
		return
	}
	for suffix, code := range s.Fail {
		if strings.HasSuffix(r.URL.Path, suffix) {
			fail(w, code, "injected failure")
			return
		}
	}
	if path == "" {
		s.list(w, r)
		return
	}
	id, section, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	i := slices.IndexFunc(s.Hosts, func(h Host) bool { return h.ID == id })
	if i < 0 {
		// Two endpoints of the real API answer 200 with empty data here.
		switch section {
		case "stats":
			reply(w, 200, map[string]any{"host_id": id, "total_installed_packages": 0, "outdated_packages": 0, "security_updates": 0})
		case "package_reports":
			reply(w, 200, map[string]any{"host_id": id, "reports": []any{}, "total": 0})
		default:
			fail(w, 404, "Host not found")
		}
		return
	}
	h := s.Hosts[i]
	if r.Method == http.MethodDelete && section == "" {
		s.Hosts = slices.Delete(s.Hosts, i, i+1)
		reply(w, 200, map[string]any{"message": "Host deleted successfully",
			"deleted": map[string]any{"id": h.ID, "friendly_name": h.Name, "hostname": h.Hostname}})
		return
	}
	updates, security := h.counts()
	switch section {
	case "info":
		reply(w, 200, map[string]any{"id": h.ID, "friendly_name": h.Name, "hostname": h.Hostname, "os_type": "Debian", "host_groups": h.groups()})
	case "stats":
		reply(w, 200, map[string]any{"host_id": h.ID, "total_installed_packages": len(h.Packages), "outdated_packages": updates, "security_updates": security})
	case "system":
		reply(w, 200, map[string]any{"id": h.ID, "kernel_version": "6.12.0", "needs_reboot": h.Reboot})
	case "network":
		reply(w, 200, map[string]any{"id": h.ID, "ip": "192.0.2.10", "dns_servers": []string{"192.0.2.1"}})
	case "notes":
		reply(w, 200, map[string]any{"host_id": h.ID, "notes": h.Notes})
	case "integrations":
		reply(w, 200, map[string]any{"host_id": h.ID, "integrations": map[string]any{"docker": map[string]any{"enabled": false}}})
	case "packages":
		out := []map[string]any{}
		for _, p := range h.Packages {
			if r.URL.Query().Get("updates_only") == "true" && !p.Update {
				continue
			}
			out = append(out, map[string]any{"id": h.ID + p.Name, "name": p.Name, "description": "about " + p.Name, "category": "misc",
				"current_version": p.Current, "available_version": p.Available, "needs_update": p.Update, "is_security_update": p.Security})
		}
		reply(w, 200, map[string]any{"host": map[string]any{"id": h.ID, "friendly_name": h.Name}, "packages": out, "total": len(out)})
	case "package_reports":
		reply(w, 200, map[string]any{"host_id": h.ID, "reports": []any{map[string]any{"status": "success", "outdated_packages": updates}}, "total": 1})
	case "agent_queue":
		reply(w, 200, map[string]any{"host_id": h.ID, "queue_status": map[string]int{"waiting": 0},
			"job_history": []any{map[string]any{"job_name": "report_now", "status": "completed", "output": map[string]any{"log": "long output"}}}, "total_jobs": 1})
	default:
		fail(w, 404, "Not found")
	}
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	var filter []string
	for _, v := range strings.Split(r.URL.Query().Get("hostgroup"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			filter = append(filter, v)
		}
	}
	stats := r.URL.Query().Get("include") == "stats"
	out := []map[string]any{}
	for _, h := range s.Hosts {
		if len(filter) > 0 && !(h.Group != "" && (slices.Contains(filter, h.Group) || slices.Contains(filter, GroupID))) {
			continue
		}
		item := map[string]any{"id": h.ID, "friendly_name": h.Name, "hostname": h.Hostname, "ip": "192.0.2.10", "host_groups": h.groups()}
		if stats {
			updates, security := h.counts()
			state, status := "up_to_date", "active"
			if security > 0 {
				state = "security_required"
			} else if updates > 0 {
				state = "updates_pending"
			}
			if h.Reporting == "stale" {
				status = "inactive"
			}
			item["os_type"], item["os_version"], item["last_update"] = "Debian", "13", "2027-01-01T00:00:00Z"
			item["status"], item["effective_status"], item["needs_reboot"] = "active", status, h.Reboot
			item["updates_count"], item["security_updates_count"], item["total_packages"] = updates, security, len(h.Packages)
			item["reporting_state"], item["update_state"] = h.Reporting, state
			if s.OmitCounts {
				delete(item, "updates_count")
				delete(item, "security_updates_count")
			}
		}
		out = append(out, item)
	}
	resp := map[string]any{"hosts": out, "total": len(out)}
	if len(filter) > 0 {
		resp["filtered_by_groups"] = filter
	}
	reply(w, 200, resp)
}
