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

// Drafts are private to the space managers. A published copy remains stable
// across draft edits. Versions use a monotonic revision even after disabling.
const pageTemplateSchema = `
 CREATE TABLE IF NOT EXISTS page_templates(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
  revision INTEGER NOT NULL,
  name TEXT NOT NULL,
  version INTEGER NOT NULL DEFAULT 0,
  disabled INTEGER NOT NULL DEFAULT 0,
  published_name TEXT NOT NULL DEFAULT '',
  fields TEXT NOT NULL DEFAULT '[]',
  draft TEXT NOT NULL,
  published TEXT
 );
 CREATE UNIQUE INDEX IF NOT EXISTS page_template_names ON page_templates(space_id,name);`

type pageTemplateRecord struct {
	FileCount int              `json:"fileCount,omitempty"`
	FileBytes int64            `json:"fileBytes,omitempty"`
	Disabled  bool             `json:"disabled,omitempty"`
	ID        int64            `json:"id"`
	Revision  int64            `json:"revision"`
	Version   int64            `json:"version"`
	Draft     pageTemplateText `json:"draft"`
	Preview   templateNode     `json:"preview"`
}

type pageTemplateSummary struct {
	hasFiles bool
	Disabled bool                `json:"disabled,omitempty"`
	ID       int64               `json:"id"`
	Name     string              `json:"name"`
	Version  int64               `json:"version"`
	Revision int64               `json:"revision,omitempty"`
	Fields   []pageTemplateField `json:"fields,omitempty"`
}

func (s *Server) listPageTemplates(tx *sql.Tx, u User, space int64, manage bool) ([]pageTemplateSummary, error) {
	query := `SELECT id,published_name,version,0,0,fields,published FROM page_templates WHERE space_id=? AND version>0 ORDER BY published_name`
	if manage {
		query = `SELECT id,name,version,revision,disabled,'[]',draft FROM page_templates WHERE space_id=? ORDER BY name`
	}
	rows, err := tx.Query(query, space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []pageTemplateSummary{}
	for rows.Next() {
		var row pageTemplateSummary
		var fields, data string
		if err = rows.Scan(&row.ID, &row.Name, &row.Version, &row.Revision, &row.Disabled, &fields, &data); err != nil {
			return nil, err
		}
		var page pageTemplateText
		if err = json.Unmarshal([]byte(data), &page); err != nil {
			return nil, err
		}
		if err = s.checkTreeSources(tx, u, space, []treeNode{{Source: page.Source, Body: page.Body}}); err == sql.ErrNoRows {
			continue
		} else if err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(fields), &row.Fields); err != nil {
			return nil, err
		}
		row.hasFiles = page.Rich && strings.Contains(page.Body, "/files/")
		list = append(list, row)
	}
	return list, rows.Err()
}

func readPageTemplate(tx *sql.Tx, space, id int64) (pageTemplateRecord, error) {
	var r pageTemplateRecord
	var data string
	err := tx.QueryRow("SELECT id,revision,version,disabled,draft FROM page_templates WHERE space_id=? AND id=?", space, id).Scan(&r.ID, &r.Revision, &r.Version, &r.Disabled, &data)
	if err == nil {
		err = json.Unmarshal([]byte(data), &r.Draft)
	}
	return r, err
}

func (s *Server) samplePage(record *pageTemplateRecord, tx *sql.Tx, r *http.Request, u User, space int64, required bool) error {
	var name string
	if err := tx.QueryRow("SELECT name FROM active_spaces WHERE id=?", space).Scan(&name); err != nil {
		return err
	}
	page, err := record.Draft.render(u.Name, name, templateDate(time.Now()), nil, true)
	// Longer automatic names or stricter validation can invalidate saved
	// drafts. Managers must still be able to edit or disable them.
	if !required && (err == invalidTemplateText || err == invalidTemplateField) {
		return nil
	}
	if err != nil {
		return err
	}
	plan := templatePlan{Pages: []templateNode{page}}
	if err = s.prepareTemplate(tx, r, u, space, &plan); err != nil {
		// The edit handler has already authorized every source. A manager
		// must be able to remove a broken reference from a saved draft.
		if !required && (err == missingTemplateFile || err == sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if err = plan.previewContent(); err != nil {
		return err
	}
	record.Preview = plan.Pages[0]
	record.FileCount, record.FileBytes = plan.FileCount, plan.FileBytes
	return nil
}

func (s *Server) templateSource(tx *sql.Tx, u User, space, source int64) (Page, error) {
	p, err := s.live(tx, u, source, false)
	if err != nil {
		return Page{}, err
	}
	if p.Space != space || p.Restricted || !p.Abilities.Has("copy") {
		return Page{}, sql.ErrNoRows
	}
	return p, nil
}

func (s *Server) getPageTemplates(w http.ResponseWriter, r *http.Request, u User) error {
	space, q := pageID(r), r.URL.Query()
	if q.Get("userId") != strconv.FormatInt(u.ID, 10) {
		return sql.ErrNoRows
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	manage := q.Has("manage") || q.Has("edit") || q.Has("source")
	if manage {
		err = requireSpaceManagement(tx, u, space)
	} else {
		err = s.templateDestination(tx, r, u, space)
	}
	if err != nil {
		return err
	}
	if r.Method == http.MethodHead && !q.Has("selection") && !q.Has("edit") && !q.Has("source") {
		write(w, 200, nil)
		return nil
	}
	if q.Has("source") {
		if q.Has("rich") {
			d, plan, err := s.captureTemplate(tx, r, u, space, parseID(q.Get("source")), false)
			if err != nil {
				return err
			}
			n := d.Nodes[0]
			if q.Get("rich") == "auto" && plainTemplateParagraph.MatchString(n.Body) {
				n.Body, err = templateSourceText(n.Body)
				if err != nil {
					return err
				}
				n.Rich = false
			}
			write(w, 200, pageTemplateRecord{Draft: pageTemplateText{Source: n.Source, Name: n.Title, Title: n.Title, Rich: n.Rich, Body: n.Body}, FileCount: plan.FileCount, FileBytes: plan.FileBytes})
			return nil
		}
		page, err := s.templateSource(tx, u, space, parseID(q.Get("source")))
		if err != nil {
			return err
		}
		if err = s.loadPage(&page); err != nil {
			return err
		}
		if attachmentPath.MatchString(page.Title) {
			return invalidTemplateText
		}
		text, err := templateSourceText(page.HTML)
		if err != nil {
			return err
		}
		write(w, 200, pageTemplateRecord{Draft: pageTemplateText{Source: page.ID, Name: page.Title, Title: page.Title, Body: text}})
		return nil
	}
	if q.Has("edit") {
		record, err := readPageTemplate(tx, space, parseID(q.Get("edit")))
		if err != nil {
			return err
		}
		if q.Has("revision") && q.Get("revision") != strconv.FormatInt(record.Revision, 10) {
			return sql.ErrNoRows
		}
		if err = s.checkTreeSources(tx, u, space, []treeNode{{Source: record.Draft.Source, Body: record.Draft.Body}}); err != nil {
			return err
		}
		if err = s.samplePage(&record, tx, r, u, space, false); err != nil {
			return err
		}
		write(w, 200, record)
		return nil
	}
	list, err := s.listPageTemplates(tx, u, space, manage)
	if err != nil {
		return err
	}
	if q.Has("selection") {
		for _, item := range list {
			if checkTemplateSelection(tx, r, u, space, item.ID, item.Version, item.hasFiles) {
				write(w, 200, nil)
				return nil
			}
		}
		return sql.ErrNoRows
	}
	write(w, 200, list)
	return nil
}

type templateChange struct {
	UserID   int64             `json:"userId"`
	Action   string            `json:"action"`
	ID       int64             `json:"id"`
	Revision int64             `json:"revision"`
	Draft    *pageTemplateText `json:"draft"`
}

var staleTemplateDraft = problem{409, "模板草稿已变化，请重新打开后再保存"}

func (s *Server) updatePageTemplate(w http.ResponseWriter, r *http.Request, u User) error {
	var c templateChange
	r.Body = maxRequestBody(w, r.Body, 256<<10)
	if err := read(w, r, &c); err != nil {
		return err
	}
	if c.UserID != u.ID {
		return sql.ErrNoRows
	}
	switch c.Action {
	case "draft", "publish", "disable":
	default:
		return invalidTemplate
	}
	space := pageID(r)
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	if err = requireSpaceManagement(tx, u, space); err != nil {
		return err
	}
	action := "space.templates." + c.Action
	record, err := s.changePageTemplate(tx, r, u, space, c)
	if err != nil {
		if _, ok := err.(problem); ok {
			finish()
			auditSpaceRejection(r.Context(), s.db, u.ID, space, action, "template,version")
		}
		return err
	}
	if _, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
 VALUES(?,?,?,'web','template',?,?,'success',?,'template,version')`, rand.Text(), space, u.ID, record.ID, action, rand.Text()); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, record)
	return nil
}

func (s *Server) changePageTemplate(tx *sql.Tx, r *http.Request, u User, space int64, c templateChange) (pageTemplateRecord, error) {
	var record pageTemplateRecord
	var err error
	if c.ID != 0 {
		record, err = readPageTemplate(tx, space, c.ID)
		if err != nil {
			return record, err
		}
	} else if c.Action != "draft" {
		return record, invalidTemplate
	}
	if c.Revision != record.Revision {
		return record, staleTemplateDraft
	}
	if (c.Action == "draft") != (c.Draft != nil) {
		return record, invalidTemplate
	}
	if c.Draft != nil {
		if c.ID != 0 && record.Draft.Source != c.Draft.Source {
			return record, invalidTemplate
		}
		record.Draft = *c.Draft
		if record.Draft.Rich {
			record.Draft.Body, err = richTemplateHTML(record.Draft.Body, pageLinkSite{}, nil)
			if err != nil {
				return record, err
			}
		}
		record.Draft.Name = strings.TrimSpace(record.Draft.Name)
		record.Draft.Title = strings.TrimSpace(record.Draft.Title)
	}
	if c.Action == "disable" {
		if err = s.checkTreeSources(tx, u, space, []treeNode{{Source: record.Draft.Source, Body: record.Draft.Body}}); err != nil {
			return record, err
		}
	} else if err = s.samplePage(&record, tx, r, u, space, true); err != nil {
		return record, err
	}
	record.Revision++
	switch c.Action {
	case "draft":
		var conflict bool
		var count int
		if err = tx.QueryRow(`SELECT count(*),coalesce(max((name=?1 OR published_name=?1) AND id<>?2),0) FROM page_templates WHERE space_id=?3`, record.Draft.Name, c.ID, space).Scan(&count, &conflict); err != nil {
			return record, err
		}
		if conflict {
			return record, problem{409, "该空间已有同名页面模板"}
		}
		body, err := json.Marshal(record.Draft)
		if err != nil {
			return record, err
		}
		if c.ID == 0 {
			if count >= 100 {
				return record, problem{400, "每个空间最多可保存 100 个页面模板"}
			}
			err = tx.QueryRow(`INSERT INTO page_templates(space_id,revision,name,draft) VALUES(?,1,?,?) RETURNING id`, space, record.Draft.Name, string(body)).Scan(&record.ID)
		} else {
			_, err = tx.Exec("UPDATE page_templates SET revision=?,name=?,draft=? WHERE space_id=? AND id=?", record.Revision, record.Draft.Name, string(body), space, c.ID)
		}
		return record, err
	case "publish":
		record.Disabled = false
		record.Version = record.Revision
		_, err = tx.Exec(`UPDATE page_templates SET revision=?1,version=?1,disabled=0,published=draft,published_name=name,fields=coalesce(json_extract(draft,'$.fields'),'[]') WHERE space_id=?2 AND id=?3`, record.Revision, space, c.ID)
	case "disable":
		if record.Version == 0 {
			return record, staleTemplateDraft
		}
		record.Disabled = true
		record.Version = 0
		_, err = tx.Exec(`UPDATE page_templates SET revision=?,version=0,disabled=1,published=NULL,published_name='',fields='[]' WHERE space_id=? AND id=?`, record.Revision, space, c.ID)
	}
	return record, err
}

func (s *Server) templatePages(tx *sql.Tx, u User, c templateCommand, date, space string) ([]templateNode, error) {
	if c.Version == 0 {
		return c.builtin(u, date, space)
	}
	var data string
	err := tx.QueryRow("SELECT published FROM page_templates WHERE space_id=? AND id=? AND version=?", c.library(), parseID(strings.TrimPrefix(c.Template, "custom:")), c.Version).Scan(&data)
	if err == sql.ErrNoRows {
		return nil, staleTemplate
	}
	if err != nil {
		return nil, err
	}
	var d pageTemplateText
	if err = json.Unmarshal([]byte(data), &d); err != nil {
		return nil, err
	}
	if err = s.checkTreeSources(tx, u, c.library(), []treeNode{{Source: d.Source, Body: d.Body}}); err != nil {
		return nil, err
	}
	page, err := d.render(u.Name, space, date, c.Values, false)
	if err != nil {
		return nil, err
	}
	return []templateNode{page}, nil
}
