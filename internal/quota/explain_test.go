package quota

import (
	"strings"
	"testing"
)

const quotaWindowReset = "2026-12-01T00:00:00Z"

func TestExplainResetCreditFixtures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		body           string
		kind           string
		ineligible     bool
		selectable     []string
		dated          []DatedCredit
		missingDates   []string
		expired        []string
		englishNeedles []string
		chineseNeedles []string
		forbidden      []string
	}{
		{
			name: "summary-only",
			body: `{"credits":null,"available_count":3,"applicable_available_count":0}`,
			kind: "summary_only", ineligible: true,
			englishNeedles: []string{"Banked reset credits: 3", "Currently applicable reset credits: 0", "individual credit selection are unavailable", "not a credit date", "none of the banked credits"},
			chineseNeedles: []string{"已存储重置券：3", "当前可使用重置券：0", "指定某一张券都不可用", "不是重置券日期", "现在都不能用"},
			forbidden:      []string{"Never expires", "永不过期", quotaWindowReset, "2026-"},
		},
		{
			name: "empty",
			body: `{"credits":[],"available_count":0,"applicable_available_count":0}`,
			kind: "empty", ineligible: true,
			englishNeedles: []string{"empty list", "not an unavailable detail"},
			chineseNeedles: []string{"空列表", "不是无法获取明细"},
			forbidden:      []string{"Banked reset credits: 3", quotaWindowReset, "Never expires", "永不过期"},
		},
		{
			name: "ineligible detailed",
			body: `{"credits":[{"id":"credit-real","status":"available","granted_at":"2026-07-01T00:00:00Z","expires_at":"2026-08-01T00:00:00Z"}],"available_count":1,"applicable_available_count":0}`,
			kind: "detailed", ineligible: true,
			selectable:     []string{"credit-real"},
			dated:          []DatedCredit{{ID: "credit-real", GrantedAt: "2026-07-01T00:00:00Z", ExpiresAt: "2026-08-01T00:00:00Z"}},
			englishNeedles: []string{"None of these credits are applicable to the current quota window"},
			chineseNeedles: []string{"当前都不能用于额度窗口"},
			forbidden:      []string{quotaWindowReset, "Never expires"},
		},
		{
			name:           "missing date",
			body:           `{"credits":[{"id":"credit-undated","status":"available","granted_at":null,"expires_at":null}],"available_count":1,"applicable_available_count":1}`,
			kind:           "detailed",
			selectable:     []string{"credit-undated"},
			missingDates:   []string{"credit-undated"},
			englishNeedles: []string{"missing date is not a never-expiring credit", "time is unavailable"},
			chineseNeedles: []string{"并不表示永不过期", "这些时间不可用"},
			forbidden:      []string{quotaWindowReset, "Never expires"},
		},
		{
			name:           "expired",
			body:           `{"credits":[{"id":"credit-expired","status":"expired","granted_at":"2026-01-01T00:00:00Z","expires_at":"2026-02-01T00:00:00Z"}],"available_count":1,"applicable_available_count":1}`,
			kind:           "detailed",
			expired:        []string{"credit-expired"},
			englishNeedles: []string{"Expired credits are not offered"},
			chineseNeedles: []string{"已过期的券不能选择"},
			forbidden:      []string{quotaWindowReset, "Never expires"},
		},
		{
			name:           "real detail",
			body:           `{"credits":[{"id":"credit-1","status":"available","granted_at":"2026-07-01T00:00:00Z","expires_at":"2026-08-01T00:00:00Z"},{"id":"credit-expired","status":"expired","expires_at":"2026-02-01T00:00:00Z"}],"available_count":2,"applicable_available_count":1}`,
			kind:           "detailed",
			selectable:     []string{"credit-1"},
			dated:          []DatedCredit{{ID: "credit-1", GrantedAt: "2026-07-01T00:00:00Z", ExpiresAt: "2026-08-01T00:00:00Z"}},
			expired:        []string{"credit-expired"},
			englishNeedles: []string{"Banked reset credits: 2", "Currently applicable reset credits: 1", "only for credits that include an ID"},
			chineseNeedles: []string{"已存储重置券：2", "当前可使用重置券：1", "只有返回了券编号"},
			forbidden:      []string{quotaWindowReset},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			view, err := ExplainResetCredits([]byte(test.body), quotaWindowReset)
			if err != nil {
				t.Fatal(err)
			}
			if view.Kind != test.kind || view.Ineligible != test.ineligible {
				t.Fatalf("kind=%s ineligible=%v, want %s %v", view.Kind, view.Ineligible, test.kind, test.ineligible)
			}
			if strings.Join(view.SelectableIDs, ",") != strings.Join(test.selectable, ",") {
				t.Fatalf("selectable=%v want %v", view.SelectableIDs, test.selectable)
			}
			if len(view.DatedCredits) != len(test.dated) {
				t.Fatalf("dated=%+v want %+v", view.DatedCredits, test.dated)
			}
			for index, dated := range test.dated {
				if view.DatedCredits[index] != dated {
					t.Fatalf("dated[%d]=%+v want %+v", index, view.DatedCredits[index], dated)
				}
			}
			if strings.Join(view.MissingDateIDs, ",") != strings.Join(test.missingDates, ",") {
				t.Fatalf("missing dates=%v want %v", view.MissingDateIDs, test.missingDates)
			}
			if strings.Join(view.ExpiredIDs, ",") != strings.Join(test.expired, ",") {
				t.Fatalf("expired=%v want %v", view.ExpiredIDs, test.expired)
			}
			for _, needle := range test.englishNeedles {
				if !strings.Contains(view.English, needle) {
					t.Fatalf("english %q missing %q", view.English, needle)
				}
			}
			for _, needle := range test.chineseNeedles {
				if !strings.Contains(view.Chinese, needle) {
					t.Fatalf("chinese %q missing %q", view.Chinese, needle)
				}
			}
			for _, needle := range test.forbidden {
				if strings.Contains(view.English, needle) || strings.Contains(view.Chinese, needle) {
					t.Fatalf("explanation invented %q\n%s\n%s", needle, view.English, view.Chinese)
				}
			}
			if view.Kind == "summary_only" && (len(view.SelectableIDs) > 0 || len(view.DatedCredits) > 0) {
				t.Fatal("summary-only response offered per-credit selection")
			}
		})
	}
}

func TestExplainResetCreditsPreservesNullVersusEmpty(t *testing.T) {
	summary, err := ExplainResetCredits([]byte(`{"credits":null,"available_count":3,"applicable_available_count":0}`), "")
	if err != nil {
		t.Fatal(err)
	}
	empty, err := ExplainResetCredits([]byte(`{"credits":[],"available_count":0}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if summary.Kind == empty.Kind || summary.English == empty.English || summary.Chinese == empty.Chinese {
		t.Fatalf("null and empty were collapsed: %#v %#v", summary, empty)
	}
}

func TestAcceptQuotaContentRequiresJSON(t *testing.T) {
	body, err := AcceptQuotaContent(200, `{"credits":null,"available_count":3,"applicable_available_count":0}`)
	if err != nil || !strings.Contains(string(body), `"credits":null`) {
		t.Fatalf("body=%s err=%v", body, err)
	}
	if _, err := AcceptQuotaContent(200, `{&#34;credits&#34;:null}`); err == nil {
		t.Fatal("HTML-escaped JSON was accepted from status alone")
	}
	if _, err := AcceptQuotaContent(401, `{"error":{"code":"no_matching_rule"}}`); err == nil {
		t.Fatal("rejected detail status was accepted")
	}
}
