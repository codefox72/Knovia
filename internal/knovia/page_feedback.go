package knovia

import (
	"crypto/rand"
	"database/sql"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Retain a reference to the published document, never its body or a history
// hold. Space and handler are list indexes, not authorization. A zero handler
// routes the work to current space managers.
const feedbackSchema = `
CREATE TABLE IF NOT EXISTS page_feedback(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 reader_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 space_id INTEGER NOT NULL, handler INTEGER NOT NULL, summarized INTEGER NOT NULL DEFAULT 0,
 source INTEGER NOT NULL, document TEXT NOT NULL, block TEXT NOT NULL,
 kind TEXT NOT NULL, note TEXT NOT NULL, status TEXT NOT NULL,
 revision INTEGER NOT NULL DEFAULT 1, result TEXT NOT NULL DEFAULT '', published INTEGER,
 created INTEGER NOT NULL DEFAULT(unixepoch()),
 UNIQUE(page_id,reader_id,source,block)
);
CREATE INDEX IF NOT EXISTS feedback_in_space ON page_feedback(space_id,handler,status,id);
CREATE INDEX IF NOT EXISTS feedback_on_page ON page_feedback(page_id,id);
CREATE INDEX IF NOT EXISTS feedback_by_reader ON page_feedback(reader_id,page_id,id);
CREATE INDEX IF NOT EXISTS feedback_work ON page_feedback(page_id,id) WHERE status IN ('pending','processing');
CREATE TRIGGER IF NOT EXISTS cancel_feedback_mail AFTER DELETE ON activity_alerts WHEN OLD.kind='pageFeedback' BEGIN
 DELETE FROM notification_outbox WHERE user_id=OLD.user_id AND kind=OLD.kind AND alert_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS trash_page_feedback AFTER UPDATE OF deleted ON pages WHEN NEW.deleted=1 BEGIN
 DELETE FROM activity_alerts WHERE page_id=NEW.id AND kind='pageFeedback';
END;
CREATE TRIGGER IF NOT EXISTS trash_space_feedback AFTER INSERT ON space_trash BEGIN
 DELETE FROM activity_alerts WHERE page_id IN (SELECT id FROM pages WHERE space_id=NEW.space_id) AND kind='pageFeedback';
END;
`

type feedbackItem struct {
	ID        int64  `json:"id"`
	Page      int64  `json:"page"`
	Title     string `json:"title"`
	Source    int64  `json:"source"`
	Block     string `json:"block,omitempty"`
	Kind      string `json:"kind"`
	Note      string `json:"note,omitempty"`
	Status    string `json:"status"`
	Revision  int64  `json:"revision"`
	Result    string `json:"result,omitempty"`
	Published *int64 `json:"published,omitempty"`
	Created   int64  `json:"created"`
	HistoryID int64  `json:"historyId,omitempty"`
	Changed   bool   `json:"changed,omitempty"`
	CanHandle bool   `json:"canHandle,omitempty"`
	Mine      bool   `json:"mine,omitempty"`
	reader    int64
	document  string
}

const feedbackFields = `f.id,f.page_id,f.reader_id,f.source,f.document,f.block,f.kind,f.note,f.status,f.revision,f.result,f.published,f.created`

func (f *feedbackItem) scan(row scanner) error {
	return row.Scan(&f.ID, &f.Page, &f.reader, &f.Source, &f.document, &f.Block, &f.Kind, &f.Note, &f.Status, &f.Revision, &f.Result, &f.Published, &f.Created)
}

func (f *feedbackItem) project(tx *sql.Tx, p Page, user int64, handler bool) error {
	f.Title = p.Title
	f.Mine = f.reader == user
	f.CanHandle = p.ArchivedAt == 0 && handler && (f.Status == "pending" || f.Status == "processing")
	f.Changed = p.Revision != f.Source || p.document != f.document
	if f.Changed && p.Abilities.Has("history") {
		return tx.QueryRow(`SELECT coalesce((SELECT h.id FROM history h JOIN history_documents d ON d.history_id=h.id
  WHERE h.page_id=? AND h.revision=? AND d.version=? ORDER BY h.id DESC LIMIT 1),0)`, p.ID, f.Source, f.document).Scan(&f.HistoryID)
	}
	return nil
}

type feedbackChange struct {
	UserID, ID                        int64
	Current, Epoch, Revision          *int64
	Kind, Note, Block, Status, Result string
	Link                              bool
}

var feedbackConflict = problem{409, "正式版本或反馈已变化，请重新核对"}
var invalidFeedback = problem{400, "请检查反馈类型、段落和说明（最多 500 字）"}

func feedbackText(value string) bool {
	return utf8.RuneCountInString(value) <= 500 && strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) < 0
}

func (in feedbackChange) current(p Page) bool {
	return in.Current != nil && *in.Current == p.Revision && in.Epoch != nil && *in.Epoch == p.Epoch && documentVersion.MatchString(p.document)
}

// Resolve primary IDs (including legacy paragraphs) against the immutable
// published source before taking the writer. Never accept a client excerpt.
func (s *Server) feedbackBlock(r *http.Request, u User, in feedbackChange) (string, error) {
	if !blockID.MatchString(in.Block) {
		return "", invalidFeedback
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return "", err
	}
	p, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return "", err
	}
	if !in.current(p) {
		return "", feedbackConflict
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if err = s.loadPage(&p); err != nil {
		return "", err
	}
	count := 0
	_, err = visitPageBlocks(p, func(root *html.Node) {
		for n := range root.Descendants() {
			if n.Type == html.ElementNode && shareAttr(n, "data-knovia-block") == in.Block {
				count++
			}
		}
	})
	if err != nil {
		return "", err
	}
	if count != 1 {
		return "", feedbackConflict
	}
	return p.document, nil
}

func (s *Server) changeFeedback(w http.ResponseWriter, r *http.Request, u User) error {
	var in feedbackChange
	r.Body = maxRequestBody(w, r.Body, 8<<10)
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.UserID != u.ID {
		return sql.ErrNoRows
	}
	var doc string
	var err error
	if r.Method == http.MethodPost && in.Block != "" {
		s.documentWrites.RLock()
		defer s.documentWrites.RUnlock()
		doc, err = s.feedbackBlock(r, u, in)
		if err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	p, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	if p.ArchivedAt != 0 || !spaceHasManager(tx, p.Space) {
		return sql.ErrNoRows
	}
	handler, err := feedbackOwner(tx, p)
	if err != nil {
		return err
	}
	canHandle := handler == u.ID || handler == 0 && p.ManagePermissions
	if r.Method == http.MethodPut && !canHandle {
		return sql.ErrNoRows
	}
	if !in.current(p) || doc != "" && p.document != doc {
		return feedbackConflict
	}
	var item feedbackItem
	if r.Method == http.MethodPost {
		item, err = in.submit(tx, p, handler)
	} else {
		item, err = in.handle(tx, p)
	}
	if err != nil {
		return err
	}
	if err = item.project(tx, p, u.ID, canHandle); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-store")
	write(w, http.StatusOK, item)
	return nil
}

func (in feedbackChange) submit(tx *sql.Tx, p Page, handler int64) (feedbackItem, error) {
	var item feedbackItem
	in.Note = strings.TrimSpace(in.Note)
	if !feedbackText(in.Note) || in.Status != "" || in.Result != "" || in.Link {
		return item, invalidFeedback
	}
	status := "pending"
	switch in.Kind {
	case "helpful":
		if in.Block != "" || in.Note != "" {
			return item, invalidFeedback
		}
		status = "helpful"
	case "incorrect", "unclear", "outdated":
	default:
		return item, invalidFeedback
	}
	// Exact retries are idempotent even after resolution. A stale tab cannot
	// replace a report that a handler may already have acted on.
	err := item.scan(tx.QueryRow(`SELECT `+feedbackFields+` FROM page_feedback f WHERE page_id=? AND reader_id=? AND source=? AND block=?`, p.ID, in.UserID, p.Revision, in.Block))
	if err == nil {
		if item.Kind != in.Kind || item.Note != in.Note || item.document != p.document {
			return item, feedbackConflict
		}
		return item, nil
	}
	if err != sql.ErrNoRows {
		return item, err
	}
	res, err := tx.Exec(`INSERT INTO page_feedback(page_id,reader_id,space_id,handler,source,document,block,kind,note,status)
 VALUES(?,?,?,?,?,?,?,?,?,?)`, p.ID, in.UserID, p.Space, handler, p.Revision, p.document, in.Block, in.Kind, in.Note, status)
	if err != nil {
		return item, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return item, err
	}
	if err = item.scan(tx.QueryRow("SELECT "+feedbackFields+" FROM page_feedback f WHERE id=?", id)); err != nil {
		return item, err
	}
	if status == "pending" {
		err = queueFeedback(tx, p, handler, id)
	}
	return item, err
}

func (in feedbackChange) handle(tx *sql.Tx, p Page) (feedbackItem, error) {
	var item feedbackItem
	if err := item.scan(tx.QueryRow("SELECT "+feedbackFields+" FROM page_feedback f WHERE id=? AND page_id=?", in.ID, p.ID)); err != nil {
		return item, err
	}
	if in.Revision == nil || *in.Revision != item.Revision || item.Status != "pending" && item.Status != "processing" {
		return item, feedbackConflict
	}
	in.Result = strings.TrimSpace(in.Result)
	if !feedbackText(in.Result) || in.Kind != "" || in.Note != "" || in.Block != "" {
		return item, invalidFeedback
	}
	switch in.Status {
	case "processing":
		if in.Link || item.Status != "pending" {
			return item, invalidFeedback
		}
	case "fixed", "declined":
		if in.Link {
			item.Published = &p.Revision
		}
		if _, err := tx.Exec("DELETE FROM activity_alerts WHERE kind='pageFeedback' AND request_id=?", item.ID); err != nil {
			return item, err
		}
		read, _, err := checkedPageRights(tx, User{ID: item.reader}, p.ID, p.Space)
		if err != nil {
			return item, err
		}
		if read {
			if err = addActivity(tx, activityAlert{User: item.reader, Page: p.ID, Kind: "pageFeedback", Request: item.ID, Detail: in.Status}); err != nil {
				return item, err
			}
		}
	default:
		return item, invalidFeedback
	}
	item.Status, item.Result = in.Status, in.Result
	item.Revision++
	if _, err := tx.Exec("UPDATE page_feedback SET status=?,revision=?,result=?,published=? WHERE id=?", item.Status, item.Revision, item.Result, item.Published, item.ID); err != nil {
		return item, err
	}
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
 VALUES(?,?,?,'web','page',?,'feedback.handle','success',?,'status,revision')`, rand.Text(), p.Space, in.UserID, p.ID, rand.Text())
	return item, err
}
