package quota

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ResetCreditView is the read-only explanation of one reset-credit payload.
// It never invents grant or expiry times and never treats the quota window's
// reset time as a credit date.
type ResetCreditView struct {
	// Kind is summary_only, empty, detailed, or invalid.
	// summary_only preserves credits: null. empty preserves a successful [].
	Kind string
	// Ineligible is true when an applicable count is present and zero.
	// A banked count can still be positive.
	Ineligible bool
	// SelectableIDs are available credits that expose an ID.
	// A missing date does not remove the ID and is not a never-expiring claim.
	SelectableIDs []string
	// DatedCredits are selectable credits whose payload included a grant or expiry time.
	DatedCredits []DatedCredit
	// MissingDateIDs are selectable credits with neither grant nor expiry time.
	MissingDateIDs []string
	// ExpiredIDs are credits the payload marked expired. They are not selectable.
	ExpiredIDs []string
	English    string
	Chinese    string
}

// DatedCredit is one upstream date pair. Empty fields were absent.
type DatedCredit struct {
	ID        string
	GrantedAt string
	ExpiresAt string
}

type resetCreditPayload struct {
	Credits                  json.RawMessage `json:"credits"`
	AvailableCount           *int64          `json:"available_count"`
	ApplicableAvailableCount *int64          `json:"applicable_available_count"`
	QuotaWindowReset         string          `json:"quota_window_reset"`
}

type resetCredit struct {
	ID        string  `json:"id"`
	Status    string  `json:"status"`
	GrantedAt *string `json:"granted_at"`
	ExpiresAt *string `json:"expires_at"`
}

// ExplainResetCredits describes a synthetic or upstream reset-credit document.
// quotaWindowReset is accepted only so callers can prove it is not copied into
// the explanation. A missing expires_at is not reported as never expiring.
func ExplainResetCredits(body []byte, quotaWindowReset string) (ResetCreditView, error) {
	var payload resetCreditPayload
	decoder := json.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&payload); err != nil {
		return invalidView(), err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return invalidView(), errors.New("multiple JSON values")
		}
		return invalidView(), err
	}
	if payload.AvailableCount != nil && *payload.AvailableCount < 0 {
		return invalidView(), fmt.Errorf("available_count is negative")
	}
	if payload.ApplicableAvailableCount != nil && *payload.ApplicableAvailableCount < 0 {
		return invalidView(), fmt.Errorf("applicable_available_count is negative")
	}
	windowReset := strings.TrimSpace(quotaWindowReset)
	if windowReset == "" {
		windowReset = strings.TrimSpace(payload.QuotaWindowReset)
	}
	view := ResetCreditView{Ineligible: payload.ApplicableAvailableCount != nil && *payload.ApplicableAvailableCount == 0}
	credits := bytes.TrimSpace(payload.Credits)
	switch {
	case len(payload.Credits) == 0:
		view = invalidView()
		return view, fmt.Errorf("credits field is missing")
	case bytes.Equal(credits, []byte("null")):
		view.Kind = "summary_only"
		view.English, view.Chinese = summaryText(payload, view.Ineligible)
	default:
		var creditsList []resetCredit
		if err := json.Unmarshal(credits, &creditsList); err != nil {
			view = invalidView()
			return view, err
		}
		if len(creditsList) == 0 {
			view.Kind = "empty"
			view.English = "The detail request succeeded and returned no reset credits. This is an empty list, not an unavailable detail response. No grant time, expiry time, or credit can be selected."
			view.Chinese = "明细请求成功，但没有任何重置券。这是空列表，不是无法获取明细。没有可选择的发放时间、过期时间或某一张券。"
			break
		}
		view.Kind = "detailed"
		for _, credit := range creditsList {
			id := strings.TrimSpace(credit.ID)
			if id == "" {
				continue
			}
			status := strings.ToLower(strings.TrimSpace(credit.Status))
			if status == "expired" {
				view.ExpiredIDs = append(view.ExpiredIDs, id)
				continue
			}
			if status != "" && status != "available" {
				continue
			}
			view.SelectableIDs = append(view.SelectableIDs, id)
			granted := deref(credit.GrantedAt)
			expires := deref(credit.ExpiresAt)
			if granted == "" && expires == "" {
				view.MissingDateIDs = append(view.MissingDateIDs, id)
				continue
			}
			view.DatedCredits = append(view.DatedCredits, DatedCredit{ID: id, GrantedAt: granted, ExpiresAt: expires})
		}
		view.English, view.Chinese = detailText(payload, view)
	}
	if windowReset != "" && (strings.Contains(view.English, windowReset) || strings.Contains(view.Chinese, windowReset)) {
		return invalidView(), fmt.Errorf("explanation copied the quota window reset time")
	}
	return view, nil
}

func summaryText(payload resetCreditPayload, ineligible bool) (string, string) {
	english := fmt.Sprintf(
		"Banked reset credits: %s. Currently applicable reset credits: %s. Banked count is every stored credit; applicable count is how many can be used against the present quota window. Grant time, expiry time, and individual credit selection are unavailable. The quota window reset time is not a credit date.",
		countText(payload.AvailableCount), countText(payload.ApplicableAvailableCount),
	)
	chinese := fmt.Sprintf(
		"已存储重置券：%s。当前可使用重置券：%s。已存储数量是全部重置券；当前可使用数量是现在能用于额度窗口的张数。发放时间、过期时间和指定某一张券都不可用。额度窗口的重置时间不是重置券日期。",
		countTextZH(payload.AvailableCount), countTextZH(payload.ApplicableAvailableCount),
	)
	if ineligible {
		english += " An applicable count of zero means none of the banked credits can be used right now."
		chinese += "当前可使用数量为 0，表示已存储的券现在都不能用。"
	}
	return english, chinese
}

func detailText(payload resetCreditPayload, view ResetCreditView) (string, string) {
	english := fmt.Sprintf(
		"Banked reset credits: %s. Currently applicable reset credits: %s. Per-credit dates and selection are offered only for credits that include an ID. A missing date is not a never-expiring credit. The quota window reset time is not a credit date.",
		countText(payload.AvailableCount), countText(payload.ApplicableAvailableCount),
	)
	chinese := fmt.Sprintf(
		"已存储重置券：%s。当前可使用重置券：%s。只有返回了券编号时才提供单券日期和选择。缺少日期并不表示永不过期。额度窗口的重置时间不是重置券日期。",
		countTextZH(payload.AvailableCount), countTextZH(payload.ApplicableAvailableCount),
	)
	if len(view.MissingDateIDs) > 0 {
		english += " Some credits did not include a grant or expiry time; that time is unavailable."
		chinese += "有的券没有发放或过期时间，这些时间不可用。"
	}
	if len(view.ExpiredIDs) > 0 {
		english += " Expired credits are not offered for selection."
		chinese += "已过期的券不能选择。"
	}
	if view.Ineligible {
		english += " None of these credits are applicable to the current quota window."
		chinese += "这些券当前都不能用于额度窗口。"
	}
	return english, chinese
}

func countText(value *int64) string {
	if value == nil {
		return "not provided"
	}
	return fmt.Sprintf("%d", *value)
}

func countTextZH(value *int64) string {
	if value == nil {
		return "上游未提供"
	}
	return fmt.Sprintf("%d", *value)
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func invalidView() ResetCreditView {
	return ResetCreditView{
		Kind:    "invalid",
		English: "The reset-credit payload is not valid. No date was inferred.",
		Chinese: "重置券响应无效。没有推测任何日期。",
	}
}

// AcceptQuotaContent rejects a successful transport status whose body is not
// JSON. HTML-escaped plugin bodies stay invalid; this does not unescape them.
func AcceptQuotaContent(status int, body string) ([]byte, error) {
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("quota status %d is not success", status)
	}
	if !json.Valid([]byte(body)) {
		return nil, fmt.Errorf("quota status %d is not valid JSON content", status)
	}
	return []byte(body), nil
}
