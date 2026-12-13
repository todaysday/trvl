package batchexec

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Only interpret status slots and actual error envelopes. Fare and property
// payloads can legitimately contain the same numbers and words.
type googleReplyIssue struct {
	code            int
	envelope, quota bool
	wait            time.Duration
}

type googleErrorEnvelope struct {
	Error *struct {
		Code    json.RawMessage `json:"code"`
		Status  string          `json:"status"`
		Details []struct {
			Reason            string          `json:"reason"`
			RetryAfterSeconds json.RawMessage `json:"retryAfterSeconds"`
			RetryDelay        string          `json:"retryDelay"`
		} `json:"details"`
	} `json:"error"`
}

func inspectGoogleReply(body []byte) googleReplyIssue {
	var issue googleReplyIssue
	raw := StripAntiXSSI(body)
	if len(raw) == 0 || raw[0] == '<' {
		return issue
	}
	if raw[0] == '{' {
		issue.readEnvelope(raw)
		return issue
	}
	for _, row := range wrbRows(raw) {
		if len(row) >= 6 {
			if slot, ok := row[5].([]any); ok && len(slot) > 0 {
				code, valid := asInt(slot[0])
				if valid && code > 0 && (issue.code == 0 || code == 8 || (code == 13 && issue.code != 8)) {
					issue.code = code
					issue.quota = issue.quota || code == 8
				}
			}
		}
		if len(row) >= 3 {
			if inner, ok := row[2].(string); ok && strings.HasPrefix(strings.TrimSpace(inner), "{") {
				issue.readEnvelope([]byte(inner))
			}
		}
	}
	return issue
}

func (i *googleReplyIssue) readEnvelope(raw []byte) {
	var env googleErrorEnvelope
	if err := json.Unmarshal(raw, &env); err != nil || env.Error == nil {
		return
	}
	i.envelope = true
	code, _ := strconv.Atoi(strings.Trim(string(env.Error.Code), `"`))
	if code == http.StatusTooManyRequests || code == 8 || env.Error.Status == "RESOURCE_EXHAUSTED" {
		i.quota = true
	}
	for _, d := range env.Error.Details {
		if d.Reason == "RATE_LIMIT_EXCEEDED" || d.Reason == "QUOTA_EXCEEDED" {
			i.quota = true
		}
		if secs, err := strconv.Atoi(strings.Trim(string(d.RetryAfterSeconds), `"`)); err == nil && secs > 0 {
			i.wait = max(i.wait, capSeconds(secs))
		}
		// google.rpc.RetryInfo represents the delay as a protobuf duration.
		if delay, err := time.ParseDuration(d.RetryDelay); err == nil && delay > 0 {
			i.wait = max(i.wait, capRefusal(delay))
		}
	}
}
