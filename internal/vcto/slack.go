package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	slackChannel   = regexp.MustCompile(`^[CG][A-Z0-9]{8,}$`)
	slackUser      = regexp.MustCompile(`^[UW][A-Z0-9]{8,}$`)
	slackTimestamp = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{6}$`)
)

func slackTime(ts string) (time.Time, error) {
	if !slackTimestamp.MatchString(ts) {
		return time.Time{}, fmt.Errorf("invalid Slack timestamp")
	}
	seconds, micros, _ := strings.Cut(ts, ".")
	sec, _ := strconv.ParseInt(seconds, 10, 64)
	us, _ := strconv.ParseInt(micros, 10, 64)
	return time.Unix(sec, us*1000), nil
}

func newSlackReviewPoster(token string) reviewPoster {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return slackReviewPoster(client, "https://slack.com/api/", token)
}

func slackReviewPoster(client *http.Client, base, token string) reviewPoster {
	return func(ctx context.Context, channel, text, thread string) (slackReceipt, error) {
		payload := map[string]any{"channel": channel, "text": text, "unfurl_links": false, "unfurl_media": false}
		if thread != "" {
			payload["thread_ts"] = thread
			payload["reply_broadcast"] = false
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return slackReceipt{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"chat.postMessage", bytes.NewReader(data))
		if err != nil {
			return slackReceipt{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		posted, err := slackCall(client, req, token)
		if err != nil {
			return slackReceipt{}, err
		}
		if posted.Channel != channel || !slackTimestamp.MatchString(posted.TS) || thread != "" && posted.Message.ThreadTS != thread {
			return slackReceipt{}, fmt.Errorf("Slack post response did not match the requested channel/thread")
		}
		q := url.Values{"message_ts": {posted.TS}, "channel": {channel}}
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, base+"chat.getPermalink?"+q.Encode(), nil)
		if err != nil {
			return slackReceipt{}, err
		}
		verified, err := slackCall(client, req, token)
		if err != nil {
			return slackReceipt{}, err
		}
		link, err := url.Parse(verified.Permalink)
		if err != nil || verified.Channel != channel || link.Scheme != "https" || !strings.HasSuffix(link.Hostname(), ".slack.com") || link.Path != "/archives/"+channel+"/p"+strings.ReplaceAll(posted.TS, ".", "") {
			return slackReceipt{}, fmt.Errorf("Slack permalink did not verify the requested message")
		}
		return slackReceipt{TS: posted.TS, Permalink: verified.Permalink}, nil
	}
}

type slackResult struct {
	OK                            bool
	Error, Channel, TS, Permalink string
	Message                       struct {
		ThreadTS string `json:"thread_ts"`
	}
}

func slackCall(client *http.Client, req *http.Request, token string) (slackResult, error) {
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return slackResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return slackResult{}, fmt.Errorf("Slack returned HTTP %d", resp.StatusCode)
	}
	var result slackResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return slackResult{}, fmt.Errorf("invalid Slack API response: %w", err)
	}
	if !result.OK {
		return slackResult{}, fmt.Errorf("Slack rejected request: %q", result.Error)
	}
	return result, nil
}
