package knovia

import (
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// The first paragraph is the stable identity. Keep the private attributes
// inside the same immutable version, away from HTML, clipboard and Yjs.
type taskPlan struct {
	Assignee int64  `json:"assignee"`
	Due      string `json:"due"`
	Remind   bool   `json:"remind"`
}

type taskPlans map[string]taskPlan

type taskChange struct {
	Block    string
	Assignee *int64
	Due      string
	Remind   bool
}

type taskBody struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

type taskFacts map[string]taskBody

var invalidTask = problem{400, "请检查任务、负责人和截止日期"}
var staleTask = problem{409, "任务或权限已变化，请刷新后重试"}

func (a taskPlan) valid() bool {
	if a.Assignee <= 0 {
		return false
	}
	if a.Due == "" {
		return !a.Remind
	}
	d, err := time.ParseInLocation(time.DateOnly, a.Due, time.Local)
	return err == nil && d.Year() > 0
}

func (d documentContent) validFormat() bool {
	if d.Format == 1 {
		return len(d.Tasks) == 0
	}
	if d.Format != 2 || len(d.Tasks) == 0 {
		return false
	}
	for block, a := range d.Tasks {
		if !blockID.MatchString(block) || !a.valid() {
			return false
		}
	}
	return true
}

func taskBlocks(source string) (taskFacts, error) {
	facts := taskFacts{}
	_, err := rewritePageTree(source, func(root *html.Node) (bool, error) {
		for li := range root.Descendants() {
			if li.Type != html.ElementNode || li.Data != "li" || shareAttr(li, "data-type") != "taskItem" ||
				li.Parent.Data != "ul" || shareAttr(li.Parent, "data-type") != "taskList" {
				continue
			}
			// Tiptap serializes a label and a div around the paragraph. Older
			// Markdown imports put that same paragraph directly inside the item.
			for n := range li.ChildNodes() {
				if n.Type != html.ElementNode || n.Data == "label" || n.Data == "input" || n.Data == "span" {
					continue
				}
				if n.Data == "div" {
					for child := range n.ChildNodes() {
						if child.Type == html.ElementNode {
							n = child
							break
						}
					}
				}
				id := shareAttr(n, "data-knovia-block")
				if n.Data == "p" && blockID.MatchString(id) {
					var b strings.Builder
					for child := range n.Descendants() {
						if child.Type == html.TextNode {
							b.WriteString(child.Data)
						}
					}
					txt := strings.Join(strings.Fields(b.String()), " ")
					if runes := []rune(txt); len(runes) > 240 {
						txt = string(runes[:239]) + "…"
					}
					facts[id] = taskBody{Text: txt, Done: shareAttr(li, "data-checked") == "true"}
				}
				break
			}
		}
		return false, nil
	})
	return facts, err
}

// Explicit edits are patches. A save never takes a client-authored list as
// the full replacement, including after a concurrent collaborator's edit.
func (in saveInput) prepareTasks(before taskPlans) (taskPlans, taskFacts, error) {
	if in.TaskFormat != 0 && in.TaskFormat != 1 {
		return nil, nil, invalidTask
	}
	if len(before)+len(in.TaskChanges) == 0 {
		return nil, nil, nil
	}
	// The ordinary block normalizer repairs collisions by keeping the first
	// occurrence. Reject ambiguous assignment identities before trusting it.
	if in.rawHTML != in.HTML {
		selected := map[string]bool{}
		for block := range before {
			selected[block] = true
		}
		for _, change := range in.TaskChanges {
			selected[change.Block] = true
		}
		seen := map[string]bool{}
		z := html.NewTokenizer(strings.NewReader(in.rawHTML))
		for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
			if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
				continue
			}
			for _, attr := range z.Token().Attr {
				if attr.Key == "data-knovia-block" && selected[attr.Val] {
					if seen[attr.Val] {
						return nil, nil, staleTask
					}
					seen[attr.Val] = true
				}
			}
		}
	}
	facts, err := taskBlocks(in.HTML)
	if err != nil {
		return nil, nil, err
	}
	next := taskPlans{}
	var missing []string
	for block, a := range before {
		if _, ok := facts[block]; ok {
			next[block] = a
		} else {
			missing = append(missing, block)
		}
	}
	if in.TaskFormat != 1 && len(missing)+len(in.TaskChanges) > 0 {
		return nil, nil, problem{409, "请导出未提交的草稿并刷新编辑器以保留任务"}
	}
	if in.Source {
		slices.Sort(missing)
		slices.Sort(in.ConfirmTaskLoss)
		if !slices.Equal(missing, in.ConfirmTaskLoss) || len(in.TaskChanges) != 0 {
			return nil, nil, staleTask
		}
	}
	seen := map[string]bool{}
	for _, c := range in.TaskChanges {
		body, ok := facts[c.Block]
		if !ok || seen[c.Block] || c.Assignee == nil {
			return nil, nil, invalidTask
		}
		seen[c.Block] = true
		if *c.Assignee == 0 && c.Due == "" && !c.Remind {
			delete(next, c.Block)
			continue
		}
		a := taskPlan{*c.Assignee, c.Due, c.Remind}
		if !a.valid() || body.Text == "" {
			return nil, nil, invalidTask
		}
		next[c.Block] = a
	}
	return next, facts, nil
}

func checkTaskRecipients(tx *sql.Tx, p Page, old, next taskPlans) error {
	for block, a := range next {
		if old[block] != a && !allowed(tx, User{ID: a.Assignee}, p.ID, p.Space, "read") {
			return invalidTask
		}
	}
	return nil
}

func readDraftTasks(tx *sql.Tx, id int64) (taskPlans, error) {
	var tasks taskPlans
	var data string
	err := tx.QueryRow("SELECT plans FROM draft_tasks WHERE draft_id=?", id).Scan(&data)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal([]byte(data), &tasks)
	return tasks, err
}

func storeDraftTasks(tx *sql.Tx, id int64, plans taskPlans) error {
	if len(plans) == 0 {
		_, err := tx.Exec("DELETE FROM draft_tasks WHERE draft_id=?", id)
		return err
	}
	data, err := json.Marshal(plans)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO draft_tasks VALUES(?,?) ON CONFLICT(draft_id) DO UPDATE SET plans=excluded.plans", id, string(data))
	return err
}

func updateDraftTasks(tx *sql.Tx, page Page, draft reviewDraft, data reviewDraftPage, in saveInput) (bool, error) {
	old, err := readDraftTasks(tx, draft.ID)
	if err != nil {
		return false, err
	}
	next, facts, err := in.prepareTasks(old)
	if err != nil {
		return false, err
	}
	changed := !maps.Equal(old, next)
	if !page.Writable && len(old)+len(next) > 0 {
		// A reader invited to contribute to a draft cannot assign tasks or
		// tick assigned boxes. The full page edit ability is required.
		if changed {
			return false, sql.ErrNoRows
		}
		before, err := taskBlocks(data.HTML)
		if err != nil {
			return false, err
		}
		for id := range old {
			if facts[id].Done != before[id].Done {
				return false, sql.ErrNoRows
			}
		}
	}
	if !changed {
		return false, nil
	}
	if err = checkTaskRecipients(tx, page, old, next); err != nil {
		return false, err
	}
	return true, storeDraftTasks(tx, draft.ID, next)
}
