package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// object is a JSON object of the API; unknown fields pass through to the model.
type object map[string]any

func (o object) str(key string) string {
	s, _ := o[key].(string)
	return s
}

func (o object) num(key string) int {
	n, _ := o[key].(json.Number)
	i, _ := strconv.Atoi(n.String())
	return i
}

func (o object) flag(key string) bool {
	b, _ := o[key].(bool)
	return b
}

func (o object) pick(keys ...string) object {
	out := object{}
	for _, k := range keys {
		if v, ok := o[k]; ok {
			out[k] = v
		}
	}
	return out
}

func sortBy(list []object, key string) {
	slices.SortStableFunc(list, func(a, b object) int {
		if c := strings.Compare(strings.ToLower(a.str(key)), strings.ToLower(b.str(key))); c != 0 {
			return c
		}
		return strings.Compare(a.str("id"), b.str("id"))
	})
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// hosts returns the hosts sorted by name, and a warning for every requested
// group that no returned host belongs to: PatchMon silently ignores unknown groups.
func (r *registry) hosts(ctx context.Context, group string, stats bool) ([]object, []string, error) {
	q := url.Values{}
	var wanted []string
	for _, g := range strings.Split(group, ",") {
		if g = strings.TrimSpace(g); g != "" {
			wanted = append(wanted, g)
		}
	}
	if group != "" && len(wanted) == 0 {
		return nil, nil, errors.New("group must be a group name or UUID")
	}
	if len(wanted) > 0 {
		q.Set("hostgroup", strings.Join(wanted, ","))
	}
	if stats {
		q.Set("include", "stats")
	}
	var resp struct {
		Hosts []object `json:"hosts"`
	}
	if err := r.client.Get(ctx, "/hosts", q, &resp); err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	for _, h := range resp.Hosts {
		if stats {
			for _, k := range []string{"updates_count", "security_updates_count"} {
				if _, ok := h[k].(json.Number); !ok {
					return nil, nil, fmt.Errorf("PatchMon sent no %s for host %q, so its patch state is unknown (unsupported PatchMon version?)", k, h.str("friendly_name"))
				}
			}
		}
		groups, _ := h["host_groups"].([]any)
		for _, g := range groups {
			if m, ok := g.(map[string]any); ok {
				seen[object(m).str("id")], seen[object(m).str("name")] = true, true
			}
		}
	}
	var warnings []string
	for _, g := range wanted {
		if !seen[g] {
			warnings = append(warnings, fmt.Sprintf("no host found in group %q: it does not exist (names are case-sensitive) or is empty", g))
		}
	}
	sortBy(resp.Hosts, "friendly_name")
	return resp.Hosts, warnings, nil
}

// resolve turns a UUID, friendly name or hostname into the id of an existing
// host. UUIDs are checked because PatchMon answers some requests for unknown
// hosts with zeros instead of 404.
func (r *registry) resolve(ctx context.Context, host string) (string, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "", errors.New("host is required: a host UUID, friendly name or hostname (see list_hosts)")
	}
	if uuidRE.MatchString(host) {
		id := strings.ToLower(host)
		_, err := r.section(ctx, id, "info", nil)
		return id, err
	}
	found, err := r.named(ctx, host)
	if err != nil {
		return "", err
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no host named %q; use list_hosts with search to find it", host)
	case 1:
		if id := found[0].str("id"); uuidRE.MatchString(id) {
			return id, nil
		}
		return "", errors.New("PatchMon returned a host without a valid id")
	}
	return "", fmt.Errorf("%q matches %d hosts, pass the UUID instead: %s", host, len(found), describe(found))
}

// named returns all hosts with this friendly name or hostname, ignoring case.
func (r *registry) named(ctx context.Context, name string) ([]object, error) {
	all, _, err := r.hosts(ctx, "", false)
	if err != nil {
		return nil, err
	}
	var found []object
	for _, h := range all {
		if strings.EqualFold(h.str("friendly_name"), name) || strings.EqualFold(h.str("hostname"), name) {
			found = append(found, h)
		}
	}
	return found, nil
}

func describe(hosts []object) string {
	var out []string
	for _, h := range hosts {
		out = append(out, fmt.Sprintf("%s (%s, hostname %s)", h.str("id"), h.str("friendly_name"), h.str("hostname")))
	}
	return strings.Join(out, ", ")
}

// section fetches /hosts/{id}/{name}. id must come from resolve.
func (r *registry) section(ctx context.Context, id, name string, q url.Values) (object, error) {
	var out object
	if err := r.client.Get(ctx, "/hosts/"+id+"/"+name, q, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func objects(v any) []object {
	list, _ := v.([]any)
	out := make([]object, 0, len(list))
	for _, it := range list {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
