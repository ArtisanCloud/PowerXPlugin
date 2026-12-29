package home

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
)

// apply holds a shared lock during --check and an exclusive one during --apply.
// The digest pins the entire registration (including its target and instance
// identity) without revealing its token. It is a freshness check, not DB approval.
func (p *project) reviewMigration(ctx context.Context, req request, res result) (result, error) {
	data, err := p.registrationBytes()
	if err != nil {
		return res, err
	}
	st, err := p.decodeRegistration(data, false)
	if err != nil {
		return res, err
	}
	if err = p.daemon(ctx); err != nil {
		return res, err
	}
	if err = p.validateRegisteredComponents(ctx, st); err != nil {
		return res, err
	}

	review := &migrationReview{Current: st.Guards, Sections: []string{}, Files: []string{}}
	review.Next, err = p.scanGuard(runtimeInputs, review)
	if err != nil {
		return res, errors.New("RUNTIME_VALIDATION_FAILED")
	}
	review.Changed = st.GuardVersion != 2 || review.Current != review.Next
	if review.Changed {
		review.Review = digest([]byte("migration-v2:" + digest(data) + ":" + review.Next))
	}
	res.Migration = review
	if req.mode == "--check" {
		res.Message = "migration_checked"
		if !review.Changed {
			res.Message = "migration_unchanged"
		}
		return res, nil
	}
	if req.mode != "--apply" || !review.Changed || req.confirm != review.Review {
		return res, errors.New("RUNTIME_MIGRATION_REVIEW_STALE")
	}

	// The lock serializes CLI writers, not editors or source checkouts.
	current, err := resolveTarget(p.root, p.target)
	if err != nil || current.id != p.id || current.root != p.root || current.state != p.state {
		return res, errors.New("RUNTIME_CONFIG_DRIFT")
	}
	if err = current.load(); err != nil || current.configSHA != st.Config {
		return res, errors.New("RUNTIME_CONFIG_DRIFT")
	}
	next, err := current.guards()
	if err != nil {
		return res, errors.New("RUNTIME_VALIDATION_FAILED")
	}
	now, err := current.registrationBytes()
	if err != nil || !bytes.Equal(now, data) || next != review.Next {
		return res, errors.New("RUNTIME_MIGRATION_REVIEW_STALE")
	}
	// Preserve fields outside the guard, including legacy target omission.
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(data, &fields); err != nil {
		return res, errors.New("RUNTIME_VALIDATION_FAILED")
	}
	fields["guard_version"] = json.RawMessage("2")
	fields["guard_sha256"], err = json.Marshal(next)
	if err != nil {
		return res, err
	}
	updated, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return res, err
	}
	if err = ctx.Err(); err != nil {
		return res, err
	}
	if err = writeAtomic(filepath.Join(p.state, "registration.json"), append(updated, '\n')); err != nil {
		return res, err
	}
	res.Message = "migration_applied"
	return res, nil
}
