package knovia

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"
)

// Use the same transport, path prefix and credential checks as inference.
// Never pass provider response bodies or unrecognized metadata to the UI.
func listAnswerModels(w http.ResponseWriter, r *http.Request, model *answerModel) error {
	failed := problem{400, "无法获取模型列表，请检查地址和密钥，或手动填写模型名称"}
	endpoint := strings.TrimSuffix(model.endpoint, "/chat/completions") + "/models"
	req, err := http.NewRequestWithContext(r.Context(), "GET", endpoint, nil)
	if err != nil {
		return failed
	}
	if model.external != nil && model.external.secret != "" {
		req.Header.Set("Authorization", "Bearer "+model.external.secret)
	}
	resp, err := model.client.Do(req)
	if err != nil {
		return failed
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return failed
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var reply struct{ Data []struct{ ID string } }
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &reply) != nil {
		return failed
	}
	ids := []string{}
	for _, m := range reply.Data {
		if m.ID != "" && strings.TrimSpace(m.ID) == m.ID && len(m.ID) <= 256 && !strings.ContainsFunc(m.ID, unicode.IsControl) {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return failed
	}
	slices.Sort(ids)
	write(w, 200, map[string][]string{"models": slices.Compact(ids)})
	return nil
}
