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
	"strings"
	"time"
)

type batchTagRequest struct {
	UserID, Expires int64
	PageIDs         []int64
	Preview, Name   string
	Remove          bool
}

type batchTagItem struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Changed bool   `json:"changed"`
	tags    string
}

type batchTagPlan struct {
	Name    string         `json:"name"`
	Expires int64          `json:"expires"`
	Preview string         `json:"preview"`
	Count   int            `json:"count"`
	Items   []batchTagItem `json:"items"`
}

func readBatchTags(w http.ResponseWriter, r *http.Request, u User) (batchTagRequest, error) {
	var in batchTagRequest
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
	var err error
	in.Name, err = checkedPageTag(in.Name, in.Remove)
	return in, err
}

// Signing the complete selection (including unchanged rows) prevents a
// concurrent edit from silently changing which pages the manager updates.
func previewTagsForPages(tx *sql.Tx, space int64, in batchTagRequest) (batchTagPlan, error) {
	out := batchTagPlan{Name: in.Name, Expires: in.Expires}
	// Distinguish a deliberate second preview after undo from a retry.
	nonce, _, _ := strings.Cut(in.Preview, ".")
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	enc := json.NewEncoder(mac)
	if err := enc.Encode([]any{"page.tags", space, in.UserID, in.Name, in.Remove, in.Expires, nonce}); err != nil {
		return out, err
	}
	for _, id := range in.PageIDs {
		p, err := readBatchPage(tx, space, id, in.UserID)
		if err == sql.ErrNoRows {
			return out, tagConflict()
		}
		if err != nil {
			return out, err
		}
		ops, _, err := memberAbilities(tx, User{ID: in.UserID}, id, space)
		if err != nil {
			return out, err
		}
		if !ops.Has("read") || !ops.Has("properties") {
			return out, tagConflict()
		}
		if err := enc.Encode(p); err != nil {
			return out, err
		}
		tags, changed := updatePageTags(p.Tags, in.Name, in.Remove)
		if changed {
			out.Count++
		}
		out.Items = append(out.Items, batchTagItem{ID: id, Title: p.Title, Changed: changed, tags: strings.Join(tags, ", ")})
	}
	out.Preview = nonce + "." + hex.EncodeToString(mac.Sum(nil))
	return out, nil
}

func (s *Server) previewBatchTags(w http.ResponseWriter, r *http.Request, u User) error {
	in, err := readBatchTags(w, r, u)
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
	in.Expires = time.Now().Unix() + 300
	in.Preview = rand.Text()
	out, err := previewTagsForPages(tx, space, in)
	if err != nil {
		return err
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

func (s *Server) confirmBatchTags(w http.ResponseWriter, r *http.Request, u User) error {
	in, err := readBatchTags(w, r, u)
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
	action := "page.tags.add"
	if in.Remove {
		action = "page.tags.remove"
	}
	// Count the audit rows from the exact signed request on a network retry.
	data, err := json.Marshal([]any{space, action, in})
	if err != nil {
		return err
	}
	id := sha256.Sum256(data)
	receipt := hex.EncodeToString(id[:])
	var batch string
	var count int
	err = tx.QueryRow(`SELECT batch_id,count(*) FROM audit_events WHERE space_id=? AND actor_id=? AND request_id=? AND action=? GROUP BY batch_id`, space, u.ID, receipt, action).Scan(&batch, &count)
	if err == sql.ErrNoRows {
		if in.Expires <= time.Now().Unix() || in.Preview == "" {
			return tagConflict()
		}
		plan, err := previewTagsForPages(tx, space, in)
		if err != nil {
			return err
		}
		if plan.Count == 0 || !hmac.Equal([]byte(in.Preview), []byte(plan.Preview)) {
			return tagConflict()
		}
		batch, count = rand.Text(), plan.Count
		for _, item := range plan.Items {
			if !item.Changed {
				continue
			}
			if _, err = tx.Exec("UPDATE pages SET tags=? WHERE id=? AND space_id=? AND deleted=0", item.tags, item.ID, space); err != nil {
				return err
			}
			_, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,batch_id,fields)
   VALUES(?,?,?,'web','page',?,?,'success',?,?,'tags')`, rand.Text(), space, u.ID, item.ID, action, receipt, batch)
			if err != nil {
				return err
			}
		}
	} else if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]any{"count": count, "batchId": batch})
	return nil
}
