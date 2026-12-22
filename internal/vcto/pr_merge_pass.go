package vcto

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A merge pass covers the whole scan, not just the GitHub write. The scope
// includes the canonical repository; pinned applies compete for the same lock.
// The per-PR claim, not this temporary lock, records an uncertain write.
type mergePass struct {
	ledger    *Ledger
	scope     Enrollment
	owner     string
	attempted bool
}

const mergeLockKey = "merge-lock"

func beginMergePass(ctx context.Context, repo, db string, policy PRMergePolicy, apply bool) (*mergePass, error) {
	scope, err := Enroll([]string{repo}, []string{"pr-merge"})
	if err != nil {
		return nil, err
	}
	if !policy.AllowMerge || !strings.EqualFold(policy.Repo, repo) || len(policy.Branches) == 0 {
		return nil, fmt.Errorf("require an enrolled repository, approved base branches and allow_merge")
	}
	l, err := publicationLedger(db, apply)
	if err != nil {
		return nil, err
	}
	pass := &mergePass{ledger: l, scope: scope}
	if !apply {
		return pass, nil
	}
	pass.owner = rand.Text()
	ok, err := l.ClaimAction(ctx, scope, mergeLockKey, pass.owner, time.Now().Add(10*time.Minute))
	if err != nil || !ok {
		l.Close()
		if err != nil {
			return nil, fmt.Errorf("claim repository merge lock: %w", err)
		}
		return nil, fmt.Errorf("repository merge lock held for %s; inspect the ledger if no apply is running", repo)
	}
	return pass, nil
}

func (p *mergePass) close(result *error) {
	defer p.ledger.Close()
	if p.owner == "" {
		return
	}
	// A timeout must not strand the lock. Never release a successor's claim.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := p.ledger.db.ExecContext(ctx, `DELETE FROM action_journal WHERE scope=? AND action_key=? AND owner=? AND outcome=''`, p.scope.key(), mergeLockKey, p.owner)
	if err == nil {
		var n int64
		n, err = r.RowsAffected()
		if err == nil && n != 1 {
			err = fmt.Errorf("lock ownership changed")
		}
	}
	if err != nil {
		*result = errors.Join(*result, fmt.Errorf("release repository merge lock: %w", err))
	}
}
