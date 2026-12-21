package knovia

import (
	"fmt"
	"strings"
	"testing"
)

func TestAnswerSynthesisAcrossSpacesAndFollowUp(t *testing.T) {
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "view")
	answerPage(f, f.page(1, 0, "发布"), "上线需要检查备份。")
	answerPage(f, f.page(space.ID, 0, "部署"), "上线需要登记版本。")
	hidden := answerPage(f, f.page(space.ID, 0, "隐藏"), "上线跳过登记。")
	archivePages(f, hidden, false, false, 1)
	withLocalAnswers(f, func(p answerPrompt) string {
		if len(p.Sources) != 2 || p.Sources[0].Title == "隐藏" || p.Sources[1].Title == "隐藏" {
			t.Errorf("wrong evidence for follow-up: %+v", p)
		}
		return `{"status":"answer","points":[{"text":"先核对备份，再登记版本。","ids":[2,1]},{"text":"确保备份可用。","ids":[2]}]}`
	})
	saveAnswers(f, f.admin, 1, true)
	in := map[string]any{"user": 1, "space": 0, "synthesize": true, "previousQuestions": []string{"上线怎么做？"}, "question": "列成清单"}
	var result struct {
		answerOutput
		HistoryID int64
		Points    []struct {
			Text string
			IDs  []int
		}
	}
	raw := f.request(f.admin, "POST", askEndpoint, 200, in, &result)
	if result.Status != "answer" || len(result.Citations) != 2 || len(result.Points) != 2 || result.Points[0].Text != "先核对备份，再登记版本。" ||
		fmt.Sprint(result.Points[0].IDs) != "[1 2]" || fmt.Sprint(result.Points[1].IDs) != "[1]" || result.Citations[0].Space != 1 || result.HistoryID == 0 {
		t.Fatalf("unusable synthesis or mismatched citations: %s", raw)
	}
	history := f.request(f.admin, "GET", fmt.Sprintf("%s/%d", answerHistoryURL, result.HistoryID), 200, nil, nil)
	if !strings.Contains(string(history), "上线需要登记版本") || strings.Contains(string(history), "先核对备份") {
		t.Fatalf("history must recheck the original excerpts without saving generated text: %s", history)
	}
	in["previousQuestions"] = []string{"a", "b", "c", "d"}
	f.request(f.admin, "POST", askEndpoint, 400, in, nil)
	in["previousQuestions"] = []string{strings.Repeat("a", 513)}
	f.request(f.admin, "POST", askEndpoint, 400, in, nil)
}

func TestAnswerSynthesisRequiresValidSources(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Deploy"), "Deploy after review.")
	replies := make(chan string, 1)
	withLocalAnswers(f, func(p answerPrompt) string { return <-replies })
	for _, reply := range []string{
		`{"status":"answer","points":[{"text":"untrusted","ids":[]}]}`,
		`{"status":"answer","points":[{"text":"untrusted","ids":[2]}]}`,
		`{"status":"answer","points":[{"text":"untrusted","ids":[1,1]}]}`,
		`{"status":"answer","points":[{"text":"untrusted","ids":[1],"ids":[1]}]}`,
		`{"status":"answer","points":[{"text":"untrusted","ids":[1],"url":"https://example.test"}]}`,
		`{"status":"answer","points":[{"text":"untrusted","ids":[1]},{"text":"other","ids":[3]}]}`,
		`{"status":"conflict","points":[{"text":"untrusted","ids":[1]}]}`,
		`{"status":"unknown","points":[{"text":"untrusted","ids":[1]}]}`,
	} {
		replies <- reply
		var result answerOutput
		data := f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "question": "Deploy", "synthesize": true}, &result)
		if strings.Contains(string(data), "untrusted") || result.Status != "unavailable" || len(result.Related) != 1 {
			t.Fatalf("unexpected generated text or lost source: %s", data)
		}
	}
}
