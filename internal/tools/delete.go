package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/virtualben89/patchmon-mcp-go/internal/patchmon"
)

type deleteHostIn struct {
	ID           string `json:"id" jsonschema:"UUID of the host (names are not accepted)"`
	ExpectedName string `json:"expected_name" jsonschema:"exact friendly name or hostname of that host, checked before deleting"`
}

func (r *registry) registerDelete() {
	add(r, toolDef{name: "delete_host", title: "Delete host", destructive: true,
		description: "Permanently remove a host and its history from PatchMon. The machine itself is not touched. Cannot be undone. Only call this after the user explicitly asked to delete this host.",
	}, r.deleteHost)
}

func (r *registry) deleteHost(ctx context.Context, in deleteHostIn) (any, error) {
	id := strings.ToLower(strings.TrimSpace(in.ID))
	if !uuidRE.MatchString(id) {
		return nil, errors.New("id must be the UUID of the host (see list_hosts)")
	}
	if strings.TrimSpace(in.ExpectedName) == "" {
		return nil, errors.New("expected_name is required")
	}
	info, err := r.section(ctx, id, "info", nil)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(info.str("id"), id) {
		return nil, errors.New("PatchMon returned a different host; nothing was deleted")
	}
	if in.ExpectedName != info.str("friendly_name") && in.ExpectedName != info.str("hostname") {
		return nil, fmt.Errorf("nothing was deleted: host %s is named %q (hostname %q), not %q; confirm with the user which host is meant",
			id, info.str("friendly_name"), info.str("hostname"), in.ExpectedName)
	}
	same, err := r.named(ctx, in.ExpectedName)
	if err != nil {
		return nil, fmt.Errorf("nothing was deleted, checking that the name is unique failed: %w", err)
	}
	if len(same) != 1 || !strings.EqualFold(same[0].str("id"), id) {
		return nil, fmt.Errorf("nothing was deleted: the name %q does not identify exactly one host: %s; confirm with the user which host is meant and pass a name only that host has",
			in.ExpectedName, describe(same))
	}
	if r.opts.DryRun {
		return map[string]any{"dry_run": true, "would_delete": info.pick("id", "friendly_name", "hostname", "ip")}, nil
	}
	var out object
	if err := r.client.Delete(ctx, "/hosts/"+id, &out); err != nil {
		if patchmon.IsAmbiguous(err) {
			return nil, fmt.Errorf("the host may have been deleted, check with list_hosts before trying again: %w", err)
		}
		return nil, err
	}
	return out, nil
}
