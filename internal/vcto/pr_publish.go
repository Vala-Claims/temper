package vcto

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/prsandbox"
)

// PRPublishPolicy grants only inline publication, independently of worker routes.
type PRPublishPolicy struct {
	Repo        string   `json:"repo"`
	Authors     []string `json:"authors"`
	Publisher   string   `json:"publisher"`
	AllowInline bool     `json:"allow_inline"`
}

// UnmarshalJSON rejects duplicate and case-variant grants rather than
// silently accepting the last allow_inline value.
func (p *PRPublishPolicy) UnmarshalJSON(data []byte) error {
	var next PRPublishPolicy
	if !reviewObject(data, map[string]any{
		"repo": &next.Repo, "authors": &next.Authors,
		"publisher": &next.Publisher, "allow_inline": &next.AllowInline,
	}) {
		return fmt.Errorf("invalid inline publication policy")
	}
	*p = next
	return nil
}

// PRPublishOptions selects a controller-admitted run and, on apply, one exact finding.
type PRPublishOptions struct {
	Repo, Checkout, DB, RunID, ExpectedHead, Finding string
	Policy                                           PRPublishPolicy
	Apply                                            bool
}

// PRPublication reports the exact GitHub payloads and durable receipt states.
type PRPublication struct {
	reviewIdentity
	Publisher string          `json:"publisher"`
	Comments  []inlineComment `json:"comments"`
}

type inlinePayload struct {
	CommitID string `json:"commit_id"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Side     string `json:"side"`
	Body     string `json:"body"`
}

type inlineComment struct {
	inlinePayload
	FindingID string `json:"finding_id"`
	State     string `json:"state"`
	CommentID int64  `json:"comment_id,omitempty"`
}

// Store a receipt, not worker prose. A valid-looking file alone cannot prove
// that dispatch accepted this run, or that its contents haven't since changed.
type reviewAdmission struct {
	reviewIdentity
	Path          string
	Base          string
	Author        string
	Digest        string
	Reviewer      string
	AcceptedAt    time.Time
	FindingsCount *int
	ContentDigest string
	MarkdownPath  string `json:",omitempty"`
}

func reviewDigest(r reviewReport) string {
	data, _ := json.Marshal(r)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (l *Ledger) admitReview(ctx context.Context, r reviewReport, path, base, author, reviewer string) error {
	_, err := l.admitReviewStored(ctx, r, path, base, author, reviewer)
	return err
}

func (l *Ledger) admitReviewStored(ctx context.Context, r reviewReport, path, base, author, reviewer string) (reviewAdmission, error) {
	var a reviewAdmission
	scope, err := Enroll([]string{r.Repo}, []string{"pr-publish"})
	if err != nil {
		return a, err
	}
	durablePath, contentDigest, err := l.persistReviewReport(path, ".json")
	if err != nil {
		return a, fmt.Errorf("persist admitted review report: %w", err)
	}
	markdownPath := ""
	markdownSource := filepath.Join(filepath.Dir(path), "temper-pr-report.md")
	if _, err := os.Lstat(markdownSource); err == nil {
		markdownPath, _, err = l.persistReviewReport(markdownSource, ".md")
		if err != nil {
			return a, fmt.Errorf("persist admitted review Markdown: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return a, err
	}
	count := len(r.Findings)
	a = reviewAdmission{
		reviewIdentity: r.reviewIdentity,
		Path:           durablePath,
		Base:           base,
		Author:         author,
		Digest:         reviewDigest(r),
		Reviewer:       reviewer,
		AcceptedAt:     time.Now().UTC(),
		FindingsCount:  &count,
		ContentDigest:  contentDigest,
		MarkdownPath:   markdownPath,
	}
	data, err := json.Marshal(a)
	if err != nil {
		return reviewAdmission{}, err
	}
	_, err = l.db.ExecContext(ctx, `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,outcome,created_ns) VALUES (?,?,?,0,?,?)`, scope.key(), "review:"+r.RunID, "dispatch", string(data), time.Now().UnixNano())
	if err != nil {
		return reviewAdmission{}, err
	}
	return a, nil
}

func (l *Ledger) acceptedReview(ctx context.Context, scope Enrollment, repo, run string) (reviewAdmission, reviewReport, error) {
	data, found, err := noticeOutcome(ctx, l, scope, "review:"+run)
	var a reviewAdmission
	if err != nil {
		return a, reviewReport{}, err
	}
	if !found || json.Unmarshal([]byte(data), &a) != nil || a.RunID != run || !strings.EqualFold(a.Repo, repo) ||
		a.PR <= 0 || !gitHubHead.MatchString(a.Base) || !gitHubHead.MatchString(a.Head) || a.Author == "" {
		return a, reviewReport{}, fmt.Errorf("no trusted admission for this repository and run")
	}
	raw, err := l.readDurableReviewReport(a)
	if err != nil {
		return a, reviewReport{}, fmt.Errorf("accepted report missing or changed: %w", err)
	}
	r, status := parseReviewReport(raw, a.reviewIdentity)
	if status != "findings" || reviewDigest(r) != a.Digest {
		return a, reviewReport{}, fmt.Errorf("accepted report missing or changed")
	}
	return a, r, nil
}

// Never initialize, migrate or clean up a ledger as a side effect of preview.
func publicationLedger(path string, apply bool) (*Ledger, error) {
	configuredPath := path
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("publication requires the existing private dispatch ledger")
	}
	mode := "ro"
	if apply {
		mode = "rw"
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=" + mode + "&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	reportStore, err := reviewReportStorePath(configuredPath)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Ledger{db: db, reportStore: reportStore}, nil
}

func newInlineComment(id reviewIdentity, f reviewFinding) inlineComment {
	// Render untrusted evidence as indented code, not Markdown instructions,
	// mentions or remote images. Exclude run ID so repeated reports coalesce.
	text := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(f.Evidence), "\r\n", "\n"), "\r", "\n")
	body := "**Temper · " + f.Severity + "**\n\n    " + strings.ReplaceAll(redactCILog(text), "\n", "\n    ")
	payload := inlinePayload{id.Head, f.Path, f.Line, "RIGHT", body}
	data, _ := json.Marshal(payload)
	key := fmt.Sprintf("%s#%d:%s:%x", strings.ToLower(id.Repo), id.PR, id.Head, sha256.Sum256(data))
	return inlineComment{inlinePayload: payload, FindingID: key, State: "preview"}
}

// PublishPRFinding previews all unique findings or posts just one selected
// comment. The controller alone invokes gh; no worker receives its credentials.
func PublishPRFinding(ctx context.Context, o PRPublishOptions) (PRPublication, error) {
	var out PRPublication
	p := o.Policy
	if !p.AllowInline || !strings.EqualFold(p.Repo, o.Repo) || p.Publisher == "" || len(p.Authors) == 0 || o.RunID == "" {
		return out, fmt.Errorf("require an enrolled repository, authors, publisher, allow_inline and run ID")
	}
	if o.Apply && (o.Finding == "" || !gitHubHead.MatchString(o.ExpectedHead)) {
		return out, fmt.Errorf("--apply requires --finding and --expected-head from preview")
	}
	scope, err := Enroll([]string{o.Repo}, []string{"pr-publish"})
	if err != nil {
		return out, err
	}
	root, _, err := dispatchCheckout(ctx, o.Checkout, o.Repo)
	if err != nil {
		return out, err
	}
	l, err := publicationLedger(o.DB, o.Apply)
	if err != nil {
		return out, err
	}
	defer l.Close()
	a, r, err := l.acceptedReview(ctx, scope, o.Repo, o.RunID)
	if err != nil {
		return out, err
	}
	if !slices.Contains(p.Authors, strings.ToLower(a.Author)) {
		return out, fmt.Errorf("author not enrolled for publication")
	}
	if o.ExpectedHead != "" && a.Head != o.ExpectedHead {
		return out, fmt.Errorf("preview head mismatch")
	}
	out.reviewIdentity, out.Publisher = a.reviewIdentity, p.Publisher
	seen := map[string]bool{}
	var locations []prsandbox.Location
	for _, f := range r.Findings {
		c := newInlineComment(a.reviewIdentity, f)
		if seen[c.FindingID] || (o.Finding != "" && o.Finding != c.FindingID) {
			continue
		}
		seen[c.FindingID] = true
		locations = append(locations, prsandbox.Location{Path: f.Path, Line: f.Line})
		prior, exists, err := noticeOutcome(ctx, l, scope, "inline:"+c.FindingID)
		if err != nil {
			return out, err
		}
		if exists {
			c.State = "verification_required"
			if id, err := strconv.ParseInt(prior, 10, 64); err == nil && id > 0 {
				c.State, c.CommentID = "already_published", id
			}
		}
		out.Comments = append(out.Comments, c)
	}
	if len(out.Comments) == 0 {
		return out, fmt.Errorf("finding not present in accepted report")
	}
	// An incremental delta can include lines absent from the actual PR diff.
	job := prsandbox.Job{Action: "review", Base: a.Base, Head: a.Head}
	if !job.ReviewLocations(ctx, root, locations) {
		return PRPublication{}, fmt.Errorf("cannot verify added lines against the full PR diff")
	}
	if err := a.verifyTarget(ctx, p.Publisher); err != nil {
		return PRPublication{}, err
	}
	now := time.Now()
	pauses, err := l.readPauses(ctx, now)
	if err != nil {
		return out, err
	}
	if reason, blocked := pauseBlockReason(pauses, PauseScopeRepository, o.Repo, now); blocked {
		return PRPublication{}, fmt.Errorf("publication refused: %s", reason)
	}
	if !o.Apply {
		return out, nil
	}
	comment := &out.Comments[0]
	if comment.State == "already_published" {
		return out, nil
	}
	key := "inline:" + comment.FindingID
	claimed, err := l.ClaimAction(ctx, scope, key, p.Publisher, now.Add(time.Minute))
	if err != nil {
		return out, err
	}
	if !claimed {
		return out, fmt.Errorf("publication already attempted; inspect GitHub and the ledger before retrying")
	}
	comment.State = "verification_required"
	id, err := a.postInline(ctx, p.Publisher, comment.inlinePayload)
	if err != nil {
		return out, fmt.Errorf("publication unverified; claim retained for inspection: %w", err)
	}
	ok, err := l.FinishAction(ctx, scope, key, p.Publisher, strconv.FormatInt(id, 10))
	if err != nil || !ok {
		return out, fmt.Errorf("inspect verified comment %d; could not journal receipt", id)
	}
	comment.State, comment.CommentID = "published", id
	return out, nil
}
