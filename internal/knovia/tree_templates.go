package knovia

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// A NULL scope is the workspace library. A positive scope always names
// an existing space and is removed on permanent space deletion.
const treeTemplateSchema = `
CREATE TABLE IF NOT EXISTS tree_templates(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 space_id INTEGER REFERENCES spaces(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL, name TEXT NOT NULL, draft TEXT NOT NULL,
 version INTEGER NOT NULL DEFAULT 0, disabled INTEGER NOT NULL DEFAULT 0,
 published_name TEXT NOT NULL DEFAULT '', published TEXT, summary TEXT
);
CREATE UNIQUE INDEX IF NOT EXISTS tree_template_names ON tree_templates(coalesce(space_id,0),name);`

type treeChange struct {
	UserID   int64      `json:"userId"`
	Action   string     `json:"action"`
	ID       int64      `json:"id"`
	Revision int64      `json:"revision"`
	Draft    *treeDraft `json:"draft"`
}

type treeTemplateRecord struct {
	ID       int64        `json:"id"`
	Revision int64        `json:"revision"`
	Version  int64        `json:"version"`
	Disabled bool         `json:"disabled,omitempty"`
	Draft    treeDraft    `json:"draft"`
	Preview  templatePlan `json:"preview"`
}

type treeBranch struct {
	Title    string `json:"title"`
	Depth    int    `json:"depth"`
	Optional bool   `json:"optional,omitempty"`
}

type treeSummary struct {
	pageTemplateSummary
	Branches []treeBranch `json:"branches,omitempty"`
}

func listTreeTemplates(tx *sql.Tx, space int64, manage bool) ([]treeSummary, error) {
	query := `SELECT summary FROM tree_templates WHERE space_id IS nullif(?,0) AND version>0 ORDER BY published_name`
	if manage {
		query = `SELECT json_object('id',id,'name',name,'revision',revision,'version',version,'disabled',json(iif(disabled,'true','false'))) FROM tree_templates WHERE space_id IS nullif(?,0) ORDER BY name`
	}
	rows, err := tx.Query(query, space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []treeSummary{}
	for rows.Next() {
		var data string
		var item treeSummary
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(data), &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func readTreeTemplate(tx *sql.Tx, space, id int64) (treeTemplateRecord, error) {
	var rec treeTemplateRecord
	var data string
	err := tx.QueryRow("SELECT id,revision,version,disabled,draft FROM tree_templates WHERE space_id IS nullif(?,0) AND id=?", space, id).Scan(&rec.ID, &rec.Revision, &rec.Version, &rec.Disabled, &data)
	if err == nil {
		err = json.Unmarshal([]byte(data), &rec.Draft)
	}
	return rec, err
}

func (rec *treeTemplateRecord) sample(tx *sql.Tx, u User, space int64) (treeDraft, error) {
	name := u.lang.text("新建空间")
	if space > 0 {
		if err := tx.QueryRow("SELECT name FROM active_spaces WHERE id=?", space).Scan(&name); err != nil {
			return treeDraft{}, err
		}
	}
	compiled, preview, err := rec.Draft.compile(tx, u, space, name, templateDate(time.Now()))
	if err == nil {
		rec.Preview = preview
	}
	return compiled, err
}

func treeScope(r *http.Request) (int64, error) {
	if r.PathValue("id") == "" {
		return 0, nil
	}
	id := pageID(r)
	if id < 1 || strconv.FormatInt(id, 10) != r.PathValue("id") {
		return 0, sql.ErrNoRows
	}
	return id, nil
}

func (s *Server) getTreeTemplates(w http.ResponseWriter, r *http.Request, u User) error {
	q := r.URL.Query()
	space, err := treeScope(r)
	if err != nil || q.Get("userId") != strconv.FormatInt(u.ID, 10) {
		return sql.ErrNoRows
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	manage := q.Has("manage") || q.Has("edit")
	if manage {
		err = verifyManagementScope(tx, r, u, space)
	} else if err = verifyAccountSession(tx, r, u.ID, false); err == nil {
		if space == 0 {
			err = checkNewSpace(tx, u)
		} else {
			parent := parseID(q.Get("parent"))
			if q.Has("parent") && (parent < 0 || strconv.FormatInt(parent, 10) != q.Get("parent")) {
				return invalidTemplate
			}
			_, err = s.bulkTarget(tx, u, bulkDestination{Space: space, Parent: parent})
		}
	}
	if err != nil {
		return err
	}
	if r.Method == http.MethodHead {
		write(w, 200, nil)
		return nil
	}
	if q.Has("edit") {
		rec, err := readTreeTemplate(tx, space, parseID(q.Get("edit")))
		if err != nil {
			return err
		}
		// A disabled or updated child must not strand a manager's draft.
		if _, err = rec.sample(tx, u, space); err != nil {
			if _, recoverable := err.(problem); !recoverable {
				return err
			}
		}
		write(w, 200, rec)
		return nil
	}
	list, err := listTreeTemplates(tx, space, manage)
	if err != nil {
		return err
	}
	write(w, 200, list)
	return nil
}

func (s *Server) updateTreeTemplate(w http.ResponseWriter, r *http.Request, u User) error {
	space, err := treeScope(r)
	if err != nil {
		return err
	}
	var c treeChange
	r.Body = maxRequestBody(w, r.Body, 1<<20)
	if err = read(w, r, &c); err != nil {
		return err
	}
	if c.UserID != u.ID {
		return sql.ErrNoRows
	}
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	if c.Action != "draft" && c.Action != "publish" && c.Action != "disable" {
		return invalidTemplate
	}
	object := "directoryTemplate"
	if space == 0 {
		object = "spaceTemplate"
	}
	action := object + "." + c.Action
	rec, err := changeTreeTemplate(tx, u, space, c)
	if err != nil {
		if _, ok := err.(problem); ok {
			finish()
			auditObjectRejection(r.Context(), s.db, u.ID, space, object, rec.ID, action, "template,version")
		}
		return err
	}
	if _, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
 VALUES(?,?,?,'web',?,?,?,'success',?,'template,version')`, rand.Text(), space, u.ID, object, rec.ID, action, rand.Text()); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, rec)
	return nil
}

func changeTreeTemplate(tx *sql.Tx, u User, space int64, c treeChange) (treeTemplateRecord, error) {
	var rec treeTemplateRecord
	var err error
	if c.ID != 0 {
		rec, err = readTreeTemplate(tx, space, c.ID)
		if err != nil {
			return rec, err
		}
	} else if c.Action != "draft" {
		return rec, invalidTemplate
	}
	if c.Revision != rec.Revision {
		return rec, staleTemplateDraft
	}
	if (c.Action == "draft") != (c.Draft != nil) {
		return rec, invalidTemplate
	}
	if c.Draft != nil {
		rec.Draft = *c.Draft
		rec.Draft.Name = strings.TrimSpace(rec.Draft.Name)
	}
	rec.Revision++
	if c.Action == "disable" {
		if rec.Version == 0 {
			return rec, staleTemplateDraft
		}
		rec.Disabled, rec.Version = true, 0
		_, err = tx.Exec(`UPDATE tree_templates SET revision=?,version=0,disabled=1,published=NULL,published_name='',summary=NULL WHERE id=?`, rec.Revision, c.ID)
		return rec, err
	}
	compiled, err := rec.sample(tx, u, space)
	if err != nil {
		return rec, err
	}
	if c.Action == "publish" {
		rec.Disabled, rec.Version = false, rec.Revision
		summary := treeSummary{pageTemplateSummary: pageTemplateSummary{ID: c.ID, Name: compiled.Name, Version: rec.Version, Fields: compiled.Fields}}
		for _, n := range compiled.Nodes {
			summary.Branches = append(summary.Branches, treeBranch{n.Title, n.Depth, n.Optional})
		}
		data, err := json.Marshal(compiled)
		if err != nil {
			return rec, err
		}
		listing, err := json.Marshal(summary)
		if err != nil {
			return rec, err
		}
		_, err = tx.Exec(`UPDATE tree_templates SET revision=?1,version=?1,disabled=0,published_name=name,published=?2,summary=?3 WHERE id=?4`, rec.Revision, string(data), string(listing), c.ID)
		return rec, err
	}
	var conflict bool
	var count int
	if err = tx.QueryRow(`SELECT count(*),coalesce(max((name=?1 OR published_name=?1) AND id<>?2),0) FROM tree_templates WHERE space_id IS nullif(?3,0)`, rec.Draft.Name, c.ID, space).Scan(&count, &conflict); err != nil {
		return rec, err
	}
	if conflict {
		return rec, problem{409, "模板库已有同名模板"}
	}
	data, err := json.Marshal(rec.Draft)
	if err != nil {
		return rec, err
	}
	if c.ID == 0 {
		if count >= 100 {
			return rec, problem{400, "每个模板库最多可保存 100 个模板"}
		}
		err = tx.QueryRow(`INSERT INTO tree_templates(space_id,revision,name,draft) VALUES(nullif(?,0),1,?,?) RETURNING id`, space, rec.Draft.Name, string(data)).Scan(&rec.ID)
	} else {
		_, err = tx.Exec("UPDATE tree_templates SET revision=?,name=?,draft=? WHERE id=?", rec.Revision, rec.Draft.Name, string(data), c.ID)
	}
	return rec, err
}

func (c templateCommand) treePages(tx *sql.Tx, u User, date, space string, plan *templatePlan) ([]templateNode, error) {
	_, raw, _ := strings.Cut(c.Template, ":")
	var data string
	err := tx.QueryRow("SELECT published FROM tree_templates WHERE space_id IS nullif(?,0) AND id=? AND version=?", c.Space, parseID(raw), c.Version).Scan(&data)
	if err == sql.ErrNoRows {
		return nil, staleTemplate
	}
	if err != nil {
		return nil, err
	}
	var d treeDraft
	if err = json.Unmarshal([]byte(data), &d); err != nil {
		return nil, err
	}
	plan.addStarters(d.starterTemplates)
	pages, err := d.render(u.Name, space, date, c, false)
	if err != nil {
		return nil, err
	}
	if c.Space != 0 {
		for _, p := range pages {
			if p.Tags != "" {
				// Creation was already authorized for this destination. A
				// selection that writes tags has a separate requirement.
				ops, _, err := memberAbilities(tx, u, c.Parent, c.Space)
				if err != nil {
					return nil, err
				}
				if !ops.Has("properties") {
					return nil, problem{400, "创建带标签的页面需要“修改标题和标签”权限。请取消带标签的可选分支或改选模板。"}
				}
				break
			}
		}
	}
	return pages, nil
}
