package knovia

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Workspace snapshots remain independent even after the source is purged.
// Source and actor are private receipt keys, never returned to reviewers.
const templateSubmissionSchema = `
 CREATE TABLE IF NOT EXISTS template_submissions(
   id INTEGER PRIMARY KEY AUTOINCREMENT, space_id INTEGER REFERENCES spaces ON DELETE SET NULL,
   actor_id INTEGER NOT NULL, request_hash TEXT UNIQUE NOT NULL,
   kind TEXT NOT NULL CHECK(kind IN ('page','directory')), name TEXT NOT NULL, snapshot TEXT NOT NULL,
   status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','approved','rejected'))
 );
 CREATE INDEX IF NOT EXISTS template_submission_receipts ON template_submissions(space_id,actor_id,id);
 CREATE INDEX IF NOT EXISTS template_submission_queue ON template_submissions(status,id);`

const submissionScope = "workspace"

var staleSubmission = problem{409, "副本或审核状态已变化，请重新检查"}

type templateSubmission struct {
	replay bool
	ID     int64         `json:"id,omitempty"`
	Kind   string        `json:"kind"`
	Name   string        `json:"name"`
	Scope  string        `json:"scope"`
	Status string        `json:"status,omitempty"`
	Copy   *templateTree `json:"copy,omitempty"`
	Token  string        `json:"token,omitempty"`
}

type submissionChange struct {
	UserID    int64  `json:"userId"`
	Action    string `json:"action"`
	ID        int64  `json:"id"`
	Version   int64  `json:"version"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Scope     string `json:"scope"`
	Confirmed bool   `json:"confirmed"`
	Token     string `json:"token"`
}

// Bind the submitter's preview to the exact copy, publication, scope and
// actor. The reviewer instead signs the immutable submitted snapshot.
func (item *templateSubmission) sign(actor, space, id, version int64, token string) error {
	nonce := strconv.FormatInt(time.Now().Unix(), 10) + "-" + rand.Text()
	if token != "" {
		nonce, _, _ = strings.Cut(token, ".")
		stamp, _, _ := strings.Cut(nonce, "-")
		unix, err := strconv.ParseInt(stamp, 10, 64)
		elapsed := time.Since(time.Unix(unix, 0))
		if err != nil || elapsed < 0 || elapsed > 30*time.Minute {
			return staleSubmission
		}
	}
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	if err := json.NewEncoder(mac).Encode([]any{"templateSubmission.v1", actor, space, id, version, nonce, item}); err != nil {
		return err
	}
	item.Token = nonce + "." + hex.EncodeToString(mac.Sum(nil))
	if token != "" && !hmac.Equal([]byte(item.Token), []byte(token)) {
		return staleSubmission
	}
	return nil
}

func submissionDetail(tx *sql.Tx, id int64, approved bool) (templateSubmission, error) {
	var data string
	item := templateSubmission{ID: id, Scope: submissionScope}
	err := tx.QueryRow("SELECT kind,name,status,snapshot FROM template_submissions WHERE id=? AND (?=0 OR status='approved')", id, approved).Scan(&item.Kind, &item.Name, &item.Status, &data)
	if err != nil {
		return item, err
	}
	err = json.Unmarshal([]byte(data), &item.Copy)
	return item, err
}

func (s *Server) getTemplateSubmissions(w http.ResponseWriter, r *http.Request, u User) error {
	w.Header().Set("Cache-Control", "private, no-store")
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
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	var out any
	if r.Method == http.MethodHead {
		// Revalidate the publication as well as the manager when its text is open.
		if space != 0 && q.Has("id") {
			if _, err = s.publishedSubmission(tx, r, u, space, q.Get("kind"), parseID(q.Get("id")), parseID(q.Get("version"))); err != nil {
				return sql.ErrNoRows
			}
		}
	} else if q.Has("id") {
		if space != 0 {
			return sql.ErrNoRows
		}
		item, err := submissionDetail(tx, parseID(q.Get("id")), q.Has("accepted"))
		if err != nil {
			return err
		}
		if item.Status == "pending" {
			if err = item.sign(u.ID, 0, item.ID, 0, ""); err != nil {
				return err
			}
		}
		out = item
	} else {
		items := []templateSubmission{}
		before := parseID(q.Get("before"))
		rows, err := tx.Query(`SELECT id,kind,name,status FROM template_submissions
     WHERE (?1=0 OR (space_id=?1 AND actor_id=?2)) AND (?3=0 OR status='approved')
     AND (?4='' OR kind=?4) AND (?5=0 OR id<?5) ORDER BY id DESC LIMIT 50`, space, u.ID, q.Has("accepted"), q.Get("kind"), before)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			item := templateSubmission{Scope: submissionScope}
			if err = rows.Scan(&item.ID, &item.Kind, &item.Name, &item.Status); err != nil {
				return err
			}
			items = append(items, item)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		out = items
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = s.recheckManagementScope(r, u, space); err != nil {
		return err
	}
	write(w, 200, out)
	return nil
}

func (s *Server) updateTemplateSubmission(w http.ResponseWriter, r *http.Request, u User) error {
	w.Header().Set("Cache-Control", "private, no-store")
	var c submissionChange
	r.Body = maxRequestBody(w, r.Body, 4096)
	if err := read(w, r, &c); err != nil {
		return err
	}
	space, err := treeScope(r)
	if err != nil || c.UserID != u.ID {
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
	var item templateSubmission
	if space == 0 {
		if c.Action != "approve" && c.Action != "reject" {
			return invalidTemplate
		}
		item, err = c.review(tx)
	} else {
		if c.Action != "preview" && c.Action != "submit" {
			return invalidTemplate
		}
		item, err = s.submitCopy(tx, r, u, space, c)
	}
	action := "templateSubmission." + c.Action
	if err != nil {
		if _, ok := err.(problem); ok && c.Action != "preview" {
			finish()
			auditObjectRejection(r.Context(), s.db, u.ID, space, "templateSubmission", item.ID, action, "template,status")
		}
		return err
	}
	if c.Action != "preview" && !item.replay {
		if _, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
    VALUES(?,?,?,'web','templateSubmission',?,?,'success',?,'template,status')`, rand.Text(), space, u.ID, item.ID, action, rand.Text()); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if c.Action != "preview" {
		item.Token = ""
	}
	write(w, 200, item)
	return nil
}

func (s *Server) submitCopy(tx *sql.Tx, r *http.Request, u User, space int64, c submissionChange) (templateSubmission, error) {
	item := templateSubmission{Kind: c.Kind, Name: strings.TrimSpace(c.Name), Scope: submissionScope}
	if c.Scope != submissionScope || item.Name == "" || !templateLine(item.Name, 80) || c.Version <= 0 || c.ID <= 0 {
		return item, invalidTemplate
	}
	if c.Action == "submit" && (!c.Confirmed || c.Token == "") || c.Action == "preview" && (c.Confirmed || c.Token != "") {
		return item, invalidTemplate
	}
	tree, err := s.publishedSubmission(tx, r, u, space, c.Kind, c.ID, c.Version)
	if err != nil {
		return item, err
	}
	snapshot, err := tree.submissionCopy(tx, u, space, item.Name)
	if err != nil {
		return item, err
	}
	item.Copy = &snapshot
	if err = item.sign(u.ID, space, c.ID, c.Version, c.Token); err != nil || c.Action == "preview" {
		return item, err
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return item, err
	}
	item.Copy = nil
	hash := digest(c.Token)
	err = tx.QueryRow("SELECT id,status FROM template_submissions WHERE request_hash=?", hash).Scan(&item.ID, &item.Status)
	if err != sql.ErrNoRows {
		item.replay = err == nil
		return item, err
	}
	err = tx.QueryRow(`INSERT INTO template_submissions(space_id,actor_id,request_hash,kind,name,snapshot)
   VALUES(?,?,?,?,?,?) RETURNING id,status`, space, u.ID, hash, item.Kind, item.Name, string(data)).Scan(&item.ID, &item.Status)
	return item, err
}

func (c submissionChange) review(tx *sql.Tx) (templateSubmission, error) {
	item, err := submissionDetail(tx, c.ID, false)
	if err != nil {
		return item, err
	}
	if item.Status != "pending" || c.Token == "" {
		return item, staleSubmission
	}
	if err = item.sign(c.UserID, 0, c.ID, 0, c.Token); err != nil {
		return item, err
	}
	item.Status = "approved"
	if c.Action == "reject" {
		item.Status = "rejected"
	}
	item.Copy = nil
	err = tx.QueryRow("UPDATE template_submissions SET status=? WHERE id=? AND status='pending' RETURNING id", item.Status, c.ID).Scan(&item.ID)
	return item, err
}
