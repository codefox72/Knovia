package knovia

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// A disabled plan keeps its revision so stale dialogs cannot re-enable it.
// Only the latest confirmation holds a snapshot. Older log entries retain
// the version facts without defeating the workspace's history retention.
const verificationSchema = `
CREATE TABLE IF NOT EXISTS page_owners(
 page_id INTEGER PRIMARY KEY REFERENCES pages ON DELETE CASCADE,
 owner_id INTEGER REFERENCES users ON DELETE SET NULL,
 enabled INTEGER NOT NULL, revision INTEGER NOT NULL,
 days INTEGER NOT NULL, fixed_date TEXT NOT NULL, due_at INTEGER NOT NULL,
 confirmed INTEGER NOT NULL, matches INTEGER NOT NULL, renewal_required INTEGER NOT NULL, remind_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS owner_reminders ON page_owners(remind_at) WHERE remind_at>0;
CREATE INDEX IF NOT EXISTS active_page_owners ON page_owners(owner_id,page_id) WHERE enabled=1;
CREATE TABLE IF NOT EXISTS verification_log(
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 sequence INTEGER NOT NULL, action TEXT NOT NULL,
 actor_id INTEGER REFERENCES users ON DELETE SET NULL, owner_id INTEGER REFERENCES users ON DELETE SET NULL,
 created INTEGER NOT NULL, revision INTEGER NOT NULL, history_id INTEGER REFERENCES history ON DELETE SET NULL,
 identity BLOB, days INTEGER NOT NULL, fixed_date TEXT NOT NULL, due_at INTEGER NOT NULL,
 PRIMARY KEY(page_id,sequence)
);
CREATE INDEX IF NOT EXISTS verification_history ON verification_log(history_id) WHERE history_id IS NOT NULL;
CREATE TRIGGER IF NOT EXISTS cancel_verification_mail AFTER DELETE ON activity_alerts WHEN OLD.kind='pageVerification' BEGIN
 DELETE FROM notification_outbox WHERE user_id=OLD.user_id AND kind=OLD.kind AND alert_id=OLD.id;
END;
-- Keep the timed alert itself as a receipt while the page is hidden.
-- Deleting and recreating it would send mail again and clear the seen flag.
DROP TRIGGER IF EXISTS trash_verifications;
CREATE TRIGGER IF NOT EXISTS pause_page_verifications AFTER UPDATE OF deleted ON pages WHEN NEW.deleted=1 BEGIN
 DELETE FROM notification_outbox WHERE (user_id,kind,alert_id) IN
  (SELECT user_id,kind,id FROM activity_alerts WHERE page_id=NEW.id AND kind='pageVerification');
 DELETE FROM activity_alerts WHERE page_id=NEW.id AND kind='pageVerification' AND detail NOT IN ('soon','expired');
 UPDATE page_owners SET remind_at=0 WHERE page_id=NEW.id;
END;
DROP TRIGGER IF EXISTS trash_space_verifications;
CREATE TRIGGER IF NOT EXISTS pause_space_verifications AFTER INSERT ON space_trash BEGIN
 DELETE FROM notification_outbox WHERE (user_id,kind,alert_id) IN
  (SELECT user_id,kind,id FROM activity_alerts WHERE kind='pageVerification' AND page_id IN (SELECT id FROM pages WHERE space_id=NEW.space_id));
 DELETE FROM activity_alerts WHERE kind='pageVerification' AND detail NOT IN ('soon','expired')
  AND page_id IN (SELECT id FROM pages WHERE space_id=NEW.space_id);
 UPDATE page_owners SET remind_at=0 WHERE page_id IN (SELECT id FROM pages WHERE space_id=NEW.space_id);
END;
`

type pageVerification struct {
	Status            string         `json:"status"`
	Current           int64          `json:"current"`
	Revision          int64          `json:"revision"`
	OwnerID           int64          `json:"ownerId,omitempty"`
	OwnerName         string         `json:"ownerName,omitempty"`
	Days              int64          `json:"days"`
	Date              string         `json:"date,omitempty"`
	DueAt             int64          `json:"dueAt,omitempty"`
	ConfirmedAt       int64          `json:"confirmedAt,omitempty"`
	ConfirmedBy       string         `json:"confirmedBy,omitempty"`
	ConfirmedRevision int64          `json:"confirmedRevision"`
	HistoryID         int64          `json:"historyId,omitempty"`
	CanManage         bool           `json:"canManage,omitempty"`
	CanConfirm        bool           `json:"canConfirm,omitempty"`
	Candidates        []reviewPerson `json:"candidates,omitempty"`
	confirmed         int64
	matches           bool
	renewalRequired   bool
}

const verificationWarning = 7 * 86400

// Missing membership is an ordinary loss of eligibility. A current member
// referencing a missing role is a failed lookup, not permission to drop mail.
func verificationEligible(q reader, u User, page, space int64) (bool, error) {
	ops, _, err := memberAbilities(q, u, page, space)
	if err == sql.ErrNoRows {
		_, _, err = spaceAccess(q, u, space)
		if err == sql.ErrNoRows {
			return false, nil
		}
		if err == nil {
			return false, errors.New("verification: missing permission definition")
		}
	}
	return ops.Has("read") && ops.Has("edit"), err
}

// Legacy fingerprints omitted Yjs and sometimes the search text. Trust
// those confirmations only while the exact pinned document is still live.
func readVerification(q reader, p Page, user int64, now int64) (pageVerification, error) {
	v := pageVerification{Status: "off", Current: p.Revision, CanManage: p.ManagePermissions}
	var enabled bool
	err := q.QueryRow(`SELECT o.enabled,o.revision,coalesce(o.owner_id,0),coalesce(u.name,''),o.days,o.fixed_date,o.due_at,
 o.confirmed,
 CASE WHEN length(l.identity)=33 THEN o.matches
      WHEN length(l.identity)=32 AND o.matches THEN EXISTS(
        SELECT 1 FROM history_documents hd JOIN page_documents pd ON pd.version=hd.version
        WHERE hd.history_id=l.history_id AND pd.page_id=o.page_id)
      ELSE 0 END,
 o.renewal_required,coalesce(l.created,0),coalesce(a.name,''),coalesce(l.revision,0),coalesce(l.history_id,0)
 FROM page_owners o LEFT JOIN users u ON u.id=o.owner_id
 LEFT JOIN verification_log l ON l.page_id=o.page_id AND l.sequence=o.confirmed LEFT JOIN users a ON a.id=l.actor_id
 WHERE o.page_id=?`, p.ID).Scan(&enabled, &v.Revision, &v.OwnerID, &v.OwnerName, &v.Days, &v.Date, &v.DueAt,
		&v.confirmed, &v.matches, &v.renewalRequired, &v.ConfirmedAt, &v.ConfirmedBy, &v.ConfirmedRevision, &v.HistoryID)
	if err == sql.ErrNoRows {
		return v, nil
	}
	if err != nil || !enabled {
		return v, err
	}
	if !p.Abilities.Has("history") {
		v.HistoryID = 0
	}
	eligible, err := verificationEligible(q, User{ID: v.OwnerID}, p.ID, p.Space)
	if err != nil {
		return v, err
	}
	if !eligible {
		v.Status = "handover"
		return v, nil
	}
	v.Status = v.contentStatus(now)
	// A fixed date cannot be extended by verifying identical content again.
	v.CanConfirm = user == v.OwnerID && (v.Date == "" || v.Status == "pending" && v.DueAt > now)
	return v, nil
}

// A handover restores eligibility without changing the document or deadline.
func (v pageVerification) contentStatus(now int64) string {
	switch {
	case !v.matches || v.renewalRequired:
		return "pending"
	case v.DueAt > 0 && v.DueAt <= now:
		return "expired"
	case v.DueAt > 0 && v.DueAt <= now+verificationWarning:
		return "soon"
	default:
		return "valid"
	}
}

// Readers consume Yjs, HTML (including immutable attachment identifiers)
// and the searchable plaintext independently. Even a state-only change
// needs review because the server cannot prove the same rendered result.
func verificationIdentity(p Page) []byte {
	h := sha256.New()
	for _, value := range []string{p.Title, p.HTML, p.Body, p.State} {
		fmt.Fprintf(h, "%d:", len(value))
		io.WriteString(h, value)
	}
	return h.Sum([]byte{2})
}

func loadPageVerification(q reader, p *Page, user int64) error {
	// Keep reads of unconfigured pages to a single primary-key probe.
	var enabled bool
	if err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM page_owners WHERE page_id=? AND enabled=1)", p.ID).Scan(&enabled); err != nil || !enabled {
		return err
	}
	v, err := readVerification(q, *p, user, time.Now().Unix())
	if err == nil && v.Status != "off" {
		p.Verification = &v
	}
	return err
}

func (s *Server) getVerification(w http.ResponseWriter, r *http.Request, u User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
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
	v, err := readVerification(tx, p, u.ID, time.Now().Unix())
	if err != nil {
		return err
	}
	if r.URL.Query().Has("userId") && parseID(r.URL.Query().Get("userId")) != u.ID {
		return sql.ErrNoRows
	}
	if r.URL.Query().Has("candidates") {
		if !p.ManagePermissions {
			return sql.ErrNoRows
		}
		rows, err := tx.Query(`SELECT u.id,u.name FROM space_memberships m JOIN users u ON u.id=m.user_id WHERE m.space_id=? ORDER BY u.name,u.id`, p.Space)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var person reviewPerson
			if err = rows.Scan(&person.ID, &person.Name); err != nil {
				return err
			}
			read, edit, err := checkedPageRights(tx, User{ID: person.ID}, p.ID, p.Space)
			if err != nil {
				return err
			}
			if read && edit {
				v.Candidates = append(v.Candidates, person)
			}
		}
		if err = rows.Err(); err != nil {
			return err
		}
	}
	write(w, 200, v)
	return nil
}

type verificationChange struct {
	UserID, OwnerID, Days int64
	Revision, Current     *int64
	Action, Date          string
}

func (v *pageVerification) assign(tx *sql.Tx, p Page, in verificationChange, now int64) error {
	read, edit, err := checkedPageRights(tx, User{ID: in.OwnerID}, p.ID, p.Space)
	if err != nil {
		return err
	}
	if !read || !edit {
		return problem{400, "请选择能阅读和编辑本页的空间成员"}
	}
	invalid := problem{400, "请选择复核周期或未来的指定日期"}
	switch in.Days {
	case 0, 30, 90, 180, 365:
	default:
		return invalid
	}
	due := int64(0)
	if in.Date != "" {
		date, err := time.ParseInLocation(time.DateOnly, in.Date, time.Local)
		if in.Days != 0 || err != nil || date.Unix() <= now && in.Date != v.Date {
			return invalid
		}
		due = date.Unix()
	} else if in.Days > 0 && v.confirmed != 0 {
		due = v.ConfirmedAt + in.Days*86400
	}
	// An administrator cannot renew an expired confirmation by rescheduling.
	if v.DueAt > 0 && v.DueAt <= now && due != v.DueAt {
		v.renewalRequired = true
	}
	v.OwnerID, v.Days, v.Date, v.DueAt = in.OwnerID, in.Days, in.Date, due
	return nil
}

const verificationConflict = "正式版本或复核计划已变化，请重新核对"

// Read the immutable document outside the writer. The transaction below
// checks the session, owner, official revision and pointer again.
func (s *Server) verificationSnapshot(r *http.Request, u User, in verificationChange) (Page, error) {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Page{}, err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return Page{}, err
	}
	p, err := s.live(tx, u, pageID(r), true)
	if err != nil {
		return p, err
	}
	var owner bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM page_owners WHERE page_id=? AND enabled=1 AND owner_id=?)", p.ID, u.ID).Scan(&owner); err != nil {
		return p, err
	}
	if !owner {
		return p, sql.ErrNoRows
	}
	if in.Current == nil || *in.Current != p.Revision || !documentVersion.MatchString(p.document) {
		return p, problem{409, verificationConflict}
	}
	if err = tx.Commit(); err != nil {
		return p, err
	}
	err = s.loadPage(&p)
	return p, err
}

func (s *Server) changeVerification(w http.ResponseWriter, r *http.Request, u User) error {
	var in verificationChange
	r.Body = maxRequestBody(w, r.Body, 8<<10)
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.UserID != u.ID {
		return sql.ErrNoRows
	}
	var snapshot Page
	var identity []byte
	if in.Action == "confirm" {
		s.documentWrites.RLock()
		defer s.documentWrites.RUnlock()
		var err error
		snapshot, err = s.verificationSnapshot(r, u, in)
		if err != nil {
			return err
		}
		identity = verificationIdentity(snapshot)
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
	now := time.Now().Unix()
	v, err := readVerification(tx, p, u.ID, now)
	if err != nil {
		return err
	}
	if in.Action != "confirm" && !p.ManagePermissions || in.Action == "confirm" && (u.ID != v.OwnerID || !p.Writable) {
		return sql.ErrNoRows
	}
	if in.Revision == nil || *in.Revision != v.Revision {
		return problem{409, verificationConflict}
	}
	previousOwner, previousDue := v.OwnerID, v.DueAt
	var history int64
	switch in.Action {
	case "assign":
		unchanged := v.OwnerID == in.OwnerID && v.Date == in.Date && v.Days == in.Days
		if err = v.assign(tx, p, in, now); err != nil {
			return err
		}
		if unchanged {
			if err = tx.Commit(); err != nil {
				return err
			}
			write(w, 200, v)
			return nil
		}
	case "disable":
		v = pageVerification{Revision: v.Revision}
	case "confirm":
		if p.Revision != snapshot.Revision || p.document != snapshot.document || p.Title != snapshot.Title || p.Body != snapshot.Body {
			return problem{409, verificationConflict}
		}
		if !v.CanConfirm {
			if v.Date != "" && v.DueAt > now {
				return problem{409, "本版本已确认，指定日期不会自动顺延"}
			}
			return problem{409, verificationConflict}
		}
		if err = s.pinHistorySnapshot(tx, snapshot, u.ID); err != nil {
			return err
		}
		if err = tx.QueryRow("SELECT ("+officialHistoryID+") FROM pages WHERE id=?", p.ID).Scan(&history); err != nil {
			return err
		}
		v.confirmed, v.matches, v.renewalRequired = v.Revision+1, true, false
		if v.Days > 0 {
			v.DueAt = now + v.Days*86400
		}
	default:
		return problem{400, "请求格式无效"}
	}
	v.Revision++
	if in.Action == "assign" && v.OwnerID == previousOwner {
		// Preserve the assignment row, including its read flag and queued mail.
		if _, err = tx.Exec(`UPDATE activity_alerts SET request_id=? WHERE page_id=? AND user_id=?
   AND kind='pageVerification' AND detail='assigned' AND request_id=?`, v.Revision, p.ID, v.OwnerID, v.Revision-1); err != nil {
			return err
		}
	}
	if v.OwnerID == previousOwner && v.DueAt != 0 && v.DueAt == previousDue {
		// Retain the same reminder ID, read state and delivery reference for
		// another confirmation by this owner with the same actual deadline.
		if _, err = tx.Exec(`UPDATE activity_alerts SET request_id=? WHERE page_id=? AND user_id=?
   AND kind='pageVerification' AND detail IN ('soon','expired') AND request_id=?`, v.Revision, p.ID, v.OwnerID, v.Revision-1); err != nil {
			return err
		}
	}
	if in.Action != "assign" {
		if _, err = tx.Exec("DELETE FROM history_holds WHERE history_id IN (SELECT id FROM history WHERE page_id=?) AND kind='verification' AND reference_id=?", p.ID, p.ID); err != nil {
			return err
		}
		if history != 0 {
			if _, err = tx.Exec("INSERT INTO history_holds VALUES(?,'verification',?)", history, p.ID); err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec(`INSERT INTO page_owners(page_id,owner_id,enabled,revision,days,fixed_date,due_at,confirmed,matches,renewal_required)
 VALUES(?,nullif(?,0),?,?,?,?,?,?,?,?) ON CONFLICT(page_id) DO UPDATE SET owner_id=excluded.owner_id,enabled=excluded.enabled,
 revision=excluded.revision,days=excluded.days,fixed_date=excluded.fixed_date,due_at=excluded.due_at,
 confirmed=excluded.confirmed,matches=excluded.matches,renewal_required=excluded.renewal_required,remind_at=0`, p.ID, v.OwnerID, in.Action != "disable", v.Revision, v.Days, v.Date, v.DueAt, v.confirmed, v.matches, v.renewalRequired)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO verification_log(page_id,sequence,action,actor_id,owner_id,created,revision,history_id,identity,days,fixed_date,due_at)
 VALUES(?,?,?,?,nullif(?,0),?,?,nullif(?,0),?,?,?,?)`, p.ID, v.Revision, in.Action, u.ID, v.OwnerID, now, p.Revision, history, identity, v.Days, v.Date, v.DueAt)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
 VALUES(?,?,?,'web','page',?,?,'success',?,'owner,period,revision,due')`, rand.Text(), p.Space, u.ID, p.ID, "verification."+in.Action, rand.Text())
	if err != nil {
		return err
	}
	v, err = readVerification(tx, p, u.ID, now)
	if err != nil {
		return err
	}
	if err = refreshVerificationNotice(tx, p, v, in.Action == "assign" && previousOwner != v.OwnerID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, v)
	return nil
}
