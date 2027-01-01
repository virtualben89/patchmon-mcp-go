package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type listHostsIn struct {
	Group              string `json:"group,omitempty" jsonschema:"only hosts in these groups: names or UUIDs, comma separated"`
	Search             string `json:"search,omitempty" jsonschema:"case-insensitive part of the friendly name, hostname or IP"`
	NeedsReboot        *bool  `json:"needs_reboot,omitempty" jsonschema:"only hosts that do (true) or do not (false) need a reboot"`
	HasSecurityUpdates *bool  `json:"has_security_updates,omitempty" jsonschema:"only hosts with (true) or without (false) pending security updates"`
	ReportingState     string `json:"reporting_state,omitempty" jsonschema:"only hosts whose agent is in this state"`
	Limit              int    `json:"limit,omitempty" jsonschema:"page size, default 50"`
	Offset             int    `json:"offset,omitempty" jsonschema:"start position, use next_offset of the previous page"`
}

type getHostIn struct {
	Host     string   `json:"host" jsonschema:"host UUID, friendly name or hostname"`
	Sections []string `json:"sections,omitempty" jsonschema:"parts to return, default info, stats and system"`
}

type listPackagesIn struct {
	Host         string `json:"host" jsonschema:"host UUID, friendly name or hostname"`
	UpdatesOnly  bool   `json:"updates_only,omitempty" jsonschema:"only packages with a pending update"`
	SecurityOnly bool   `json:"security_only,omitempty" jsonschema:"only packages with a pending security update"`
	Search       string `json:"search,omitempty" jsonschema:"case-insensitive part of the package name"`
	Full         bool   `json:"full,omitempty" jsonschema:"return all fields including description and category"`
	Limit        int    `json:"limit,omitempty" jsonschema:"page size, default 100"`
	Offset       int    `json:"offset,omitempty" jsonschema:"start position, use next_offset of the previous page"`
}

type reportsIn struct {
	Host  string `json:"host" jsonschema:"host UUID, friendly name or hostname"`
	Limit int    `json:"limit,omitempty" jsonschema:"number of newest reports, default 10"`
}

type queueIn struct {
	Host  string `json:"host" jsonschema:"host UUID, friendly name or hostname"`
	Limit int    `json:"limit,omitempty" jsonschema:"number of newest jobs, default 10"`
	Full  bool   `json:"full,omitempty" jsonschema:"include the output of each job"`
}

type summaryIn struct {
	Group string `json:"group,omitempty" jsonschema:"only hosts in these groups: names or UUIDs, comma separated"`
	Top   int    `json:"top,omitempty" jsonschema:"maximum entries per host list, default 10"`
}

type findPackageIn struct {
	Name        string `json:"name" jsonschema:"package name or part of it, case-insensitive"`
	Exact       bool   `json:"exact,omitempty" jsonschema:"match the whole package name"`
	UpdatesOnly bool   `json:"updates_only,omitempty" jsonschema:"only installations with a pending update"`
	Group       string `json:"group,omitempty" jsonschema:"only hosts in these groups: names or UUIDs, comma separated"`
	MaxHosts    int    `json:"max_hosts,omitempty" jsonschema:"maximum number of hosts to search, default 100"`
	Limit       int    `json:"limit,omitempty" jsonschema:"maximum number of matches to return, default 200"`
}

const (
	maxHostPage    = 200
	maxPackagePage = 500
	maxHistory     = 100 // PatchMon silently falls back to 10 above this
	maxTop         = 100
	maxFindHosts   = 500
	maxFindMatches = 1000
)

var (
	sectionNames    = []any{"info", "stats", "system", "network", "notes", "integrations"}
	reportingStates = []any{"reporting", "overdue", "stale"}
	pageOffset      = bounds{0, maxOffset}
)

func (r *registry) registerRead() {
	add(r, toolDef{name: "list_hosts", title: "List hosts",
		description: "List the hosts PatchMon manages, with pending update counts, reboot flag and agent state. Sorted by name, paged.",
		enums:       map[string][]any{"reporting_state": reportingStates},
		bounds:      map[string]bounds{"limit": {1, maxHostPage}, "offset": pageOffset},
	}, r.listHosts)
	add(r, toolDef{name: "get_host", title: "Get host",
		description: "Details of one host: info (OS, agent, groups), stats (package counts), system (kernel, CPU, RAM, disks, uptime, reboot reason), network, notes, integrations (Docker).",
		enums:       map[string][]any{"sections": sectionNames},
	}, r.getHost)
	add(r, toolDef{name: "list_host_packages", title: "List packages of a host",
		description: "Installed packages of one host with current and available version. A host has hundreds of packages: set updates_only, security_only or search when possible.",
		bounds:      map[string]bounds{"limit": {1, maxPackagePage}, "offset": pageOffset},
	}, r.listPackages)
	add(r, toolDef{name: "list_package_reports", title: "List agent reports",
		description: "Newest package reports sent by the agent of one host: date, result, package and update counts, errors. Shows when a host last reported and how its update backlog developed.",
		bounds:      map[string]bounds{"limit": {1, maxHistory}},
	}, r.listReports)
	add(r, toolDef{name: "get_agent_queue", title: "Get agent jobs",
		description: "Job queue counters and recent jobs of the agent on one host. PatchMon reports zero counters when its queue is unavailable.",
		bounds:      map[string]bounds{"limit": {1, maxHistory}},
	}, r.getQueue)
	add(r, toolDef{name: "get_patch_summary", title: "Patch summary",
		description: "Overview of all hosts or of a group: totals of pending and security updates, hosts that need a reboot, hosts whose agent is not reporting, hosts with the most security updates. Best starting point.",
		bounds:      map[string]bounds{"top": {1, maxTop}},
	}, r.summary)
	add(r, toolDef{name: "find_package", title: "Find a package on all hosts",
		description: "Find which hosts have a package installed and in which version. Sends one request per host; check incomplete and failed_hosts before concluding that a host does not have the package.",
		bounds:      map[string]bounds{"max_hosts": {1, maxFindHosts}, "limit": {1, maxFindMatches}},
	}, r.findPackage)
}

func (r *registry) listHosts(ctx context.Context, in listHostsIn) (any, error) {
	limit, err := limitOr("limit", in.Limit, 50, maxHostPage)
	if err != nil {
		return nil, err
	}
	all, warnings, err := r.hosts(ctx, in.Group, true)
	if err != nil {
		return nil, err
	}
	search := strings.TrimSpace(in.Search)
	match := []object{}
	for _, h := range all {
		if search != "" && !containsFold(h.str("friendly_name"), search) && !containsFold(h.str("hostname"), search) && !containsFold(h.str("ip"), search) {
			continue
		}
		if in.NeedsReboot != nil && h.flag("needs_reboot") != *in.NeedsReboot {
			continue
		}
		if in.HasSecurityUpdates != nil && (h.num("security_updates_count") > 0) != *in.HasSecurityUpdates {
			continue
		}
		if in.ReportingState != "" && h.str("reporting_state") != in.ReportingState {
			continue
		}
		delete(h, "status") // stored lifecycle value that never becomes inactive; effective_status is the real one
		match = append(match, h)
	}
	out := map[string]any{}
	if out["hosts"], err = paginate(match, limit, in.Offset, out); err != nil {
		return nil, err
	}
	if warnings != nil {
		out["warnings"] = warnings
	}
	return out, nil
}

func (r *registry) getHost(ctx context.Context, in getHostIn) (any, error) {
	sections := in.Sections
	if len(sections) == 0 {
		sections = []string{"info", "stats", "system"}
	}
	for _, s := range sections {
		if !slices.Contains(sectionNames, any(s)) {
			return nil, fmt.Errorf("unknown entry in sections: %q", s)
		}
	}
	slices.Sort(sections)
	sections = slices.Compact(sections)
	id, err := r.resolve(ctx, in.Host)
	if err != nil {
		return nil, err
	}
	results, errs := make([]object, len(sections)), make([]error, len(sections))
	forEach(len(sections),
		func(i int) { results[i], errs[i] = r.section(ctx, id, sections[i], nil) },
		func(i int) { errs[i] = errors.New("internal error") })

	out, failed := map[string]any{"id": id}, map[string]string{}
	for i, s := range sections {
		if errs[i] != nil {
			failed[s] = errs[i].Error()
			continue
		}
		delete(results[i], "id")
		delete(results[i], "host_id")
		switch s {
		case "notes", "integrations":
			out[s] = results[i][s]
		default:
			out[s] = results[i]
		}
	}
	if len(failed) == len(sections) {
		return nil, errs[0]
	}
	if len(failed) > 0 {
		out["errors"] = failed
	}
	return out, nil
}

var slimPackage = []string{"name", "current_version", "available_version", "needs_update", "is_security_update"}

func (r *registry) packages(ctx context.Context, id string, updatesOnly bool) ([]object, object, error) {
	q := url.Values{}
	if updatesOnly {
		q.Set("updates_only", "true")
	}
	resp, err := r.section(ctx, id, "packages", q)
	if err != nil {
		return nil, nil, err
	}
	list := objects(resp["packages"])
	sortBy(list, "name")
	host, _ := resp["host"].(map[string]any)
	return list, host, nil
}

func (r *registry) listPackages(ctx context.Context, in listPackagesIn) (any, error) {
	limit, err := limitOr("limit", in.Limit, 100, maxPackagePage)
	if err != nil {
		return nil, err
	}
	id, err := r.resolve(ctx, in.Host)
	if err != nil {
		return nil, err
	}
	all, host, err := r.packages(ctx, id, in.UpdatesOnly || in.SecurityOnly)
	if err != nil {
		return nil, err
	}
	match := []object{}
	for _, p := range all {
		if (in.SecurityOnly && !p.flag("is_security_update")) || !containsFold(p.str("name"), strings.TrimSpace(in.Search)) {
			continue
		}
		if !in.Full {
			p = p.pick(slimPackage...)
		}
		match = append(match, p)
	}
	out := map[string]any{"host": host}
	if out["packages"], err = paginate(match, limit, in.Offset, out); err != nil {
		return nil, err
	}
	return out, nil
}

// history fetches a host section that takes a limit.
func (r *registry) history(ctx context.Context, host, section string, limit int) (object, error) {
	limit, err := limitOr("limit", limit, 10, maxHistory)
	if err != nil {
		return nil, err
	}
	id, err := r.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	return r.section(ctx, id, section, url.Values{"limit": {strconv.Itoa(limit)}})
}

func (r *registry) listReports(ctx context.Context, in reportsIn) (any, error) {
	return r.history(ctx, in.Host, "package_reports", in.Limit)
}

func (r *registry) getQueue(ctx context.Context, in queueIn) (any, error) {
	out, err := r.history(ctx, in.Host, "agent_queue", in.Limit)
	if err != nil {
		return nil, err
	}
	if !in.Full {
		for _, job := range objects(out["job_history"]) {
			delete(job, "output")
		}
	}
	return out, nil
}

func (r *registry) summary(ctx context.Context, in summaryIn) (any, error) {
	top, err := limitOr("top", in.Top, 10, maxTop)
	if err != nil {
		return nil, err
	}
	all, warnings, err := r.hosts(ctx, in.Group, true)
	if err != nil {
		return nil, err
	}
	var updates, security, withUpdates int
	reporting, status := map[string]int{}, map[string]int{}
	reboot, silent, worst := []object{}, []object{}, []object{}
	for _, h := range all {
		updates += h.num("updates_count")
		security += h.num("security_updates_count")
		if h.num("updates_count") > 0 {
			withUpdates++
		}
		reporting[h.str("reporting_state")]++
		status[h.str("effective_status")]++
		if h.flag("needs_reboot") {
			reboot = append(reboot, h.pick("id", "friendly_name"))
		}
		if h.str("reporting_state") != "reporting" {
			silent = append(silent, h.pick("id", "friendly_name", "reporting_state", "last_update"))
		}
		if h.num("security_updates_count") > 0 {
			worst = append(worst, h.pick("id", "friendly_name", "security_updates_count", "updates_count"))
		}
	}
	slices.SortStableFunc(worst, func(a, b object) int {
		return cmp.Or(cmp.Compare(b.num("security_updates_count"), a.num("security_updates_count")), cmp.Compare(b.num("updates_count"), a.num("updates_count")))
	})
	first := func(l []object) []object { return l[:min(top, len(l))] }
	out := map[string]any{
		"hosts": len(all), "updates": updates, "security_updates": security,
		"hosts_with_updates": withUpdates, "hosts_with_security_updates": len(worst),
		"hosts_needing_reboot": len(reboot), "hosts_not_reporting": len(silent),
		"reporting_state": reporting, "effective_status": status,
		"reboot_needed": first(reboot), "not_reporting": first(silent), "most_security_updates": first(worst),
	}
	if warnings != nil {
		out["warnings"] = warnings
	}
	return out, nil
}

func (r *registry) findPackage(ctx context.Context, in findPackageIn) (any, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, errors.New("name is required")
	}
	maxHosts, err := limitOr("max_hosts", in.MaxHosts, 100, maxFindHosts)
	if err != nil {
		return nil, err
	}
	limit, err := limitOr("limit", in.Limit, 200, maxFindMatches)
	if err != nil {
		return nil, err
	}
	all, warnings, err := r.hosts(ctx, in.Group, false)
	if err != nil {
		return nil, err
	}
	search := all[:min(maxHosts, len(all))]
	found, errs := make([][]object, len(search)), make([]error, len(search))
	forEach(len(search), func(i int) {
		h := search[i]
		if !uuidRE.MatchString(h.str("id")) {
			errs[i] = errors.New("PatchMon returned no valid host id")
			return
		}
		list, _, err := r.packages(ctx, h.str("id"), in.UpdatesOnly)
		if err != nil {
			errs[i] = err
			return
		}
		for _, p := range list {
			if in.Exact && !strings.EqualFold(p.str("name"), name) || !containsFold(p.str("name"), name) {
				continue
			}
			m := p.pick(slimPackage...)
			m["host"], m["host_id"] = h["friendly_name"], h["id"]
			found[i] = append(found[i], m)
		}
	}, func(i int) { errs[i] = errors.New("internal error") })

	matches, failed := []object{}, []object{}
	var firstErr error
	for i, h := range search {
		matches = append(matches, found[i]...)
		if errs[i] != nil {
			firstErr = cmp.Or(firstErr, errs[i])
			failed = append(failed, object{"host": h["friendly_name"], "host_id": h["id"], "error": errs[i].Error()})
		}
	}
	if len(search) > 0 && len(failed) == len(search) {
		return nil, fmt.Errorf("the package list of none of the %d hosts could be read: %w", len(search), firstErr)
	}
	out := map[string]any{
		"matches": matches[:min(limit, len(matches))], "matches_total": len(matches),
		"hosts_searched": len(search) - len(failed), "hosts_total": len(all),
	}
	if len(search) < len(all) || len(matches) > limit {
		out["truncated"] = true
	}
	if len(search) < len(all) || len(failed) > 0 {
		out["incomplete"] = true // some hosts were not searched
	}
	if len(failed) > 0 {
		out["failed_hosts"] = failed
	}
	if warnings != nil {
		out["warnings"] = warnings
	}
	return out, nil
}
