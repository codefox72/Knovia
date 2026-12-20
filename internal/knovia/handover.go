package knovia

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"time"
)

const handoverSchema = `
CREATE TABLE IF NOT EXISTS verification_transfers(
 page_id INTEGER NOT NULL, sequence INTEGER NOT NULL,
 batch_id TEXT NOT NULL, previous_owner_id INTEGER REFERENCES users ON DELETE SET NULL,
 alert_id INTEGER REFERENCES activity_alerts ON DELETE SET NULL, status TEXT NOT NULL,
 PRIMARY KEY(page_id,sequence),
 FOREIGN KEY(page_id,sequence) REFERENCES verification_log ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS transfer_by_alert ON verification_transfers(alert_id);
CREATE INDEX IF NOT EXISTS transfer_by_batch ON verification_transfers(batch_id);
CREATE TRIGGER IF NOT EXISTS remove_empty_handover AFTER DELETE ON verification_transfers
 WHEN OLD.alert_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM verification_transfers WHERE alert_id=OLD.alert_id) BEGIN
 DELETE FROM activity_alerts WHERE id=OLD.alert_id AND kind='pageVerification' AND detail='batch';
END;
`

var handoverConflict = problem{409, "页面、负责人或权限已变化，或预览已过期。请重新预览"}

type handoverRequest struct {
	UserID, OwnerID, Expires int64
	PageIDs                  []int64
	Preview                  string
}

func readHandover(w http.ResponseWriter, r *http.Request, u User) (handoverRequest, error) {
	var in handoverRequest
	w.Header().Set("Cache-Control", "private, no-store")
	r.Body = maxRequestBody(w, r.Body, 8<<10)
	if err := read(w, r, &in); err != nil {
		return in, err
	}
	if pageID(r) <= 0 || in.UserID != u.ID {
		return in, sql.ErrNoRows
	}
	slices.Sort(in.PageIDs)
	in.PageIDs = slices.Compact(in.PageIDs)
	if len(in.PageIDs) == 0 || len(in.PageIDs) > 100 || in.PageIDs[0] <= 0 {
		return in, problem{400, "请分批选择，每批 1 至 100 页"}
	}
	return in, nil
}

func (s *Server) handoverCandidates(w http.ResponseWriter, r *http.Request, u User) error {
	in, err := readHandover(w, r, u)
	if err != nil {
		return err
	}
	space := pageID(r)
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	people, err := eligibleHandoverOwners(tx, space, in.PageIDs)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = s.recheckManagementScope(r, u, space); err != nil {
		return err
	}
	write(w, 200, people)
	return nil
}

type handoverItem struct {
	Feedback int64  `json:"feedback,omitempty"`
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	OwnerID  int64  `json:"ownerId"`
	Owner    string `json:"owner"`
	DueAt    int64  `json:"dueAt"`
	Date     string `json:"date"`
	Status   string `json:"status"`
	Draft    bool   `json:"draft"`
	plan     pageVerification
}

type handoverImpact struct {
	Items   []handoverItem `json:"items"`
	Target  string         `json:"target"`
	Preview string         `json:"preview"`
	Expires int64          `json:"expires"`
}

// The signed snapshot contains no page bodies or draft text. Bind the
// selected paths and their inherited rules without expanding any subtree.
func inspectHandover(tx *sql.Tx, space int64, in handoverRequest, now int64) (handoverImpact, error) {
	out := handoverImpact{Expires: in.Expires}
	err := tx.QueryRow("SELECT name FROM users WHERE id=?", in.OwnerID).Scan(&out.Target)
	if err == sql.ErrNoRows {
		return out, handoverConflict
	}
	if err != nil {
		return out, err
	}
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	enc := json.NewEncoder(mac)
	if err = enc.Encode([]any{"verification.handover", space, in.UserID, in.OwnerID, out.Target, in.Expires}); err != nil {
		return out, err
	}
	for _, id := range in.PageIDs {
		state, err := readBatchPage(tx, space, id, in.OwnerID)
		if err == sql.ErrNoRows {
			return out, handoverConflict
		}
		if err != nil {
			return out, err
		}
		ops, manager, err := memberAbilities(tx, User{ID: in.OwnerID}, id, space)
		if err == sql.ErrNoRows {
			return out, handoverConflict
		}
		if err != nil {
			return out, err
		}
		if !ops.Has("read") || !ops.Has("edit") {
			return out, handoverConflict
		}
		item := handoverItem{ID: id, Title: state.Title, Draft: state.Draft != 0}
		v, err := readVerification(tx, Page{ID: id, Space: space, Revision: state.Revision}, in.UserID, now)
		if err != nil {
			return out, err
		}
		if v.Status == "off" || v.OwnerID == in.OwnerID {
			return out, handoverConflict
		}
		item.OwnerID, item.Owner, item.DueAt, item.Date = v.OwnerID, v.OwnerName, v.DueAt, v.Date
		item.Status, item.plan = v.contentStatus(now), v
		// A replacement report can leave the count unchanged. IDs only
		// increase and a closed report cannot reopen.
		var newest int64
		if err = tx.QueryRow("SELECT count(*),coalesce(max(id),0) FROM page_feedback WHERE page_id=? AND status IN ('pending','processing')", id).Scan(&item.Feedback, &newest); err != nil {
			return out, err
		}
		if err = enc.Encode([]any{item, newest, v, v.confirmed, v.matches, v.renewalRequired, state, ops, manager}); err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	out.Preview = hex.EncodeToString(mac.Sum(nil))
	return out, nil
}

func (s *Server) previewHandover(w http.ResponseWriter, r *http.Request, u User) error {
	in, err := readHandover(w, r, u)
	if err != nil {
		return err
	}
	space := pageID(r)
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	now := time.Now().Unix()
	in.Expires = now + 300
	out, err := inspectHandover(tx, space, in, now)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	pages := make([]maintenanceItem, len(out.Items))
	for i, item := range out.Items {
		pages[i] = maintenanceItem{ID: item.ID, Title: item.Title}
	}
	if err = s.verifyMaintenanceItems(r, u, space, pages); err != nil {
		return err
	}
	write(w, 200, out)
	return nil
}

func (s *Server) confirmHandover(w http.ResponseWriter, r *http.Request, u User) error {
	in, err := readHandover(w, r, u)
	if err != nil {
		return err
	}
	space := pageID(r)
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	// The audit event doubles as a receipt for the exact signed request.
	// A retry only returns the original count and batch ID, never titles.
	data, err := json.Marshal([]any{space, in})
	if err != nil {
		return err
	}
	digest := sha256.Sum256(data)
	receipt := hex.EncodeToString(digest[:])
	var batch string
	err = tx.QueryRow("SELECT batch_id FROM audit_events WHERE event_id=? AND action='verification.handover'", receipt).Scan(&batch)
	if err == sql.ErrNoRows {
		now := time.Now().Unix()
		if in.Expires <= now || in.Preview == "" {
			return handoverConflict
		}
		out, err := inspectHandover(tx, space, in, now)
		if err != nil {
			return err
		}
		if in.Expires <= time.Now().Unix() || !hmac.Equal([]byte(out.Preview), []byte(in.Preview)) {
			return handoverConflict
		}
		batch = rand.Text()
		if err = applyHandover(tx, space, in, out.Items, now, batch, receipt); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]any{"batchId": batch, "count": len(in.PageIDs)})
	return nil
}

func applyHandover(tx *sql.Tx, space int64, in handoverRequest, items []handoverItem, now int64, batch, receipt string) error {
	result, err := tx.Exec(`INSERT INTO activity_alerts(user_id,space_id,kind,detail) VALUES(?,?,'pageVerification','batch')`, in.OwnerID, space)
	if err != nil {
		return err
	}
	alert, err := result.LastInsertId()
	if err != nil {
		return err
	}
	for _, item := range items {
		v := item.plan
		v.Revision++
		v.OwnerID, v.Status = in.OwnerID, item.Status
		if _, err = tx.Exec("UPDATE page_owners SET owner_id=?,revision=? WHERE page_id=?", in.OwnerID, v.Revision, item.ID); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO verification_log(page_id,sequence,action,actor_id,owner_id,created,revision,days,fixed_date,due_at)
 VALUES(?,?,'handover',?,?,?,?,?,?,?)`, item.ID, v.Revision, in.UserID, in.OwnerID, now, v.Current, v.Days, v.Date, v.DueAt); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO verification_transfers(page_id,sequence,batch_id,previous_owner_id,alert_id,status) VALUES(?,?,?,nullif(?,0),?,?)`, item.ID, v.Revision, batch, item.OwnerID, alert, item.Status); err != nil {
			return err
		}
		if err = handoverFeedback(tx, item.ID, space, in.OwnerID); err != nil {
			return err
		}
		if err = refreshVerificationNotice(tx, Page{ID: item.ID, Space: space}, v, false); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,batch_id,fields)
 VALUES(?,?,?,'web','space',?,'verification.handover','success',?,?,'owner,revision')`, receipt, space, in.UserID, space, rand.Text(), batch)
	return err
}

type handoverLink struct {
	Feedback int64  `json:"feedback,omitempty"`
	ID       int64  `json:"id"`
	Title    string `json:"title"`
}

// A schedule edit advances the plan revision without ending the assignment.
// Both the transfer itself and every later action must belong to the
// current owner. Returning to an earlier owner cannot revive a transfer.
const currentTransfer = `o.enabled=1 AND t.sequence<=o.revision
 AND o.owner_id=(SELECT owner_id FROM verification_log WHERE page_id=t.page_id AND sequence=t.sequence)
 AND NOT EXISTS(
 SELECT 1 FROM verification_log l WHERE l.page_id=t.page_id AND l.sequence>t.sequence
 AND (l.action<>'assign' OR l.owner_id IS NOT o.owner_id))`

// Only the detail view needs titles. Ownership, access and the live page
// are checked in the same snapshot for inbox, unread, direct link and mail.
func handoverSummary(q reader, user User, a *notification, detail bool) error {
	rows, err := q.Query(`SELECT p.id,CASE WHEN ? THEN p.title ELSE '' END,
 (WITH RECURSIVE ancestors(id,parent_id,depth) AS (
 SELECT p.id,p.parent_id,0`+followPageAncestors+`SELECT coalesce((
 SELECT id FROM ancestors JOIN page_restrictions ON page_id=id ORDER BY depth LIMIT 1),0))
 FROM verification_transfers t JOIN page_owners o ON o.page_id=t.page_id
 JOIN pages p ON p.id=t.page_id WHERE t.alert_id=? AND o.owner_id=? AND `+currentTransfer+`
 AND p.deleted=0 AND p.id NOT IN (SELECT page_id FROM page_archives) AND p.space_id=? ORDER BY p.id`, detail, a.ID, user.ID, a.Space)
	if err != nil {
		return err
	}
	defer rows.Close()
	a.Updates = 0
	allowed := map[int64]bool{}
	for rows.Next() {
		var link handoverLink
		var boundary int64
		if err = rows.Scan(&link.ID, &link.Title, &boundary); err != nil {
			return err
		}
		ok, seen := allowed[boundary]
		if !seen {
			ok, err = verificationEligible(q, user, boundary, a.Space)
			if err != nil {
				return err
			}
			allowed[boundary] = ok
		}
		if ok {
			a.Updates++
			if detail {
				if err = q.QueryRow("SELECT count(*) FROM page_feedback WHERE page_id=? AND status IN ('pending','processing')", link.ID).Scan(&link.Feedback); err != nil {
					return err
				}
				a.Handover = append(a.Handover, link)
			}
		}
	}
	return rows.Err()
}
