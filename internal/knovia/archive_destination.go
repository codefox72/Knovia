package knovia

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"
)

var restoreDestinationConflict = problem{409, "原上级已删除或恢复范围已变化，请重新选择位置并预览权限"}

type restoreDestinationPage struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Archived bool   `json:"archived"`
}

type restoreDestinationGrant struct {
	PageID         int64     `json:"pageId"`
	UserID         int64     `json:"userId"`
	UserName       string    `json:"userName"`
	Role           string    `json:"role"`
	Abilities      abilities `json:"abilities"`
	Source         string    `json:"source,omitempty"`
	AfterUnarchive abilities `json:"afterUnarchive,omitempty"`
}

type restoreDestinationPlan struct {
	implicitSharePlan
	Parent      int64                     `json:"parent"`
	Title       string                    `json:"title"`
	Items       []restoreDestinationPage  `json:"items"`
	Permissions []restoreDestinationGrant `json:"permissions"`
	Expires     int64                     `json:"expires"`
	Preview     string                    `json:"preview"`
}

func (s *Server) previewArchiveDestination(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		UserID int64
		Parent *int64
	}
	w.Header().Set("Cache-Control", "private, no-store")
	r.Body = maxRequestBody(w, r.Body, 4096)
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.UserID != u.ID {
		return sql.ErrNoRows
	}
	if in.Parent == nil || *in.Parent < 0 {
		return problem{400, "请选择恢复位置"}
	}
	tx, finish, err := s.timedWrite(r)
	if err != nil {
		return err
	}
	defer finish()
	p, err := s.access(tx, u, pageID(r), false)
	if err != nil {
		return err
	}
	if !p.RequiresRestoreDestination || !p.Deleted || !p.ManagePermissions {
		return sql.ErrNoRows
	}
	if err = verifyManagementScope(tx, r, u, p.Space); err != nil {
		return err
	}
	deleted := false
	_, parent, err := s.pageMoveDestination(tx, u, p, pageChange{Deleted: &deleted, Parent: in.Parent})
	if err != nil {
		return err
	}
	out, err := previewRestoreAt(tx, u, p, parent, time.Now().Unix()+300)
	if err != nil {
		return err
	}
	finish()
	if err = s.recheckManagementScope(r, u, p.Space); err != nil {
		return err
	}
	write(w, 200, out)
	return nil
}

// Simulate the new parent in the caller's transaction while every affected
// page remains in trash. The preview always rolls back. The write commits
// only after the same projection is signed again and confirmed.
func previewRestoreAt(tx *sql.Tx, actor User, p Page, parent, expires int64) (restoreDestinationPlan, error) {
	out := restoreDestinationPlan{Parent: parent, Expires: expires}
	mac := hmac.New(sha256.New, permissionPreviewKey[:])
	enc := json.NewEncoder(mac)
	var base string
	if err := tx.QueryRow("SELECT name,default_role FROM spaces WHERE id=?", p.Space).Scan(&out.Title, &base); err != nil {
		return out, err
	}
	if parent != 0 {
		target, err := readBatchPage(tx, p.Space, parent, actor.ID)
		if err != nil {
			return out, err
		}
		if !allowed(tx, actor, parent, p.Space, "create") {
			return out, sql.ErrNoRows
		}
		out.Title = target.Title
		if err = enc.Encode(target); err != nil {
			return out, err
		}
	}
	if err := enc.Encode([]any{"archive.restore.destination", p.Space, actor.ID, p.ID, p.Parent, p.TrashRoot, p.DeletedAt, base}); err != nil {
		return out, err
	}
	if _, err := tx.Exec("UPDATE pages SET parent_id=nullif(?,0) WHERE id=?", parent, p.ID); err != nil {
		return out, err
	}
	rows, err := tx.Query(restoreBranch+`SELECT p.id,p.title,a.page_id IS NOT NULL FROM tree JOIN pages p USING(id)
 LEFT JOIN page_archives a ON a.page_id=p.id WHERE p.deleted=1 AND p.space_id=? ORDER BY p.id`, p.ID, p.Space)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item restoreDestinationPage
		if err = rows.Scan(&item.ID, &item.Title, &item.Archived); err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if len(out.Items) == 0 {
		return out, sql.ErrNoRows
	}
	users, _, err := previewMembers(tx, permissionScope{Space: p.Space})
	if err != nil {
		return out, err
	}
	active := users[:0]
	for _, user := range users {
		if _, _, err = spaceAccess(tx, User{ID: user.ID}, p.Space); err == sql.ErrNoRows {
			continue
		} else if err != nil {
			return out, err
		}
		active = append(active, user)
	}
	ids := make([]int64, 0, len(out.Items))
	for _, item := range out.Items {
		ids = append(ids, item.ID)
		state, err := readBatchPageState(tx, p.Space, item.ID, actor.ID, true)
		if err != nil {
			return out, err
		}
		if err = enc.Encode(state); err != nil {
			return out, err
		}
		for _, user := range active {
			grant := restoreDestinationGrant{PageID: item.ID, UserID: user.ID, UserName: user.Name, Role: "manager", Abilities: editAbilities}
			if !user.Manager {
				source, err := effectivePagePermission(tx, user.ID, item.ID, base)
				if err != nil {
					return out, err
				}
				grant.Role, grant.Source = source.Role, source.SourceTitle
				grant.Abilities, err = roleAbilities(tx, p.Space, source.Role)
				if err != nil {
					return out, err
				}
			}
			underlying := grant.Abilities
			grant.Abilities = limitFrozenAbilities(underlying, item.Archived)
			if !user.Manager && len(grant.Abilities) != len(underlying) {
				grant.AfterUnarchive = underlying
			}
			out.Permissions = append(out.Permissions, grant)
		}
	}
	// All pages in this exact trash batch can regain a path under a
	// personal link, including active children restored on their own.
	if err = out.planExclusions(newArchivePageSnapshot(tx), p.Space, ids, enc); err != nil {
		return out, err
	}
	if err = enc.Encode(out); err != nil {
		return out, err
	}
	out.Preview = hex.EncodeToString(mac.Sum(nil))
	return out, nil
}

func (plan restoreDestinationPlan) confirm(tx *sql.Tx, actor User, p Page, token string) error {
	if !hmac.Equal([]byte(token), []byte(plan.Preview)) || plan.Expires <= time.Now().Unix() {
		return restoreDestinationConflict
	}
	request := rand.Text()
	if err := plan.excludeImplicitChapters(tx, actor.ID, p.Space, request); err != nil {
		return err
	}
	return recordWebAudit(tx, actor.ID, p.Space, p.ID, "page", "page.archive.relocate", "parent,deleted", request)
}
