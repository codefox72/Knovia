package knovia

import (
	"database/sql"
	"net/http"
	"strconv"
)

type storageEntry struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Email     string `json:"email,omitempty"`
	Suspended bool   `json:"suspended,omitempty"`
	Used      int64  `json:"used"`
	Reserved  int64  `json:"reserved"`
	Limit     int64  `json:"limit"`
	Custom    bool   `json:"custom"`
}

type storageReport struct {
	Revision  int64           `json:"revision"`
	Settings  storageSettings `json:"settings"`
	Used      int64           `json:"used"`
	Reserved  int64           `json:"reserved"`
	Database  int64           `json:"database"`
	Uploads   int64           `json:"uploads"`
	Unknown   int64           `json:"unknown"`
	Documents int64           `json:"documents"`
	Retired   int64           `json:"retired"`
	History   int64           `json:"history"`
	Trash     int64           `json:"trash"`
	Free      int64           `json:"free"`
	Reserve   int64           `json:"reserve"`
	Users     []storageEntry  `json:"users"`
	Spaces    []storageEntry  `json:"spaces"`
}

func storageRanking(tx *sql.Tx, scope string, def int64) ([]storageEntry, error) {
	table, column, email, suspended := "spaces", "space_id", "''", "0"
	if scope == "user" {
		table, column, email = "users", "user_id", "p.email"
		suspended = "p.id IN (SELECT user_id FROM suspended_users)"
	}
	rows, err := tx.Query(`SELECT p.id,p.name,`+email+`,coalesce(sum(o.bytes),0),
 coalesce(sum(o.bytes) FILTER (WHERE o.kind='reserved'),0),coalesce(l.bytes,?),l.bytes IS NOT NULL,`+suspended+`
 FROM `+table+` p LEFT JOIN storage_objects o ON o.`+column+`=p.id
 LEFT JOIN storage_limits l ON l.scope=? AND l.id=p.id
 GROUP BY p.id ORDER BY 4 DESC,p.id`, def, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []storageEntry{}
	for rows.Next() {
		var item storageEntry
		if err = rows.Scan(&item.ID, &item.Name, &item.Email, &item.Used, &item.Reserved, &item.Limit, &item.Custom, &item.Suspended); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func (s *Server) storageReport(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	result := storageReport{Reserve: minDiskFree}
	if result.Revision, err = storageRevision(tx, 0); err != nil {
		return err
	}
	if result.Settings, err = loadStorageSettings(tx); err != nil {
		return err
	}
	if result.Database, err = s.databaseSize(); err != nil {
		return err
	}
	if result.Free, err = availableDisk(s.uploads); err != nil {
		return err
	}
	err = tx.QueryRow(`SELECT
 coalesce(sum(o.bytes) FILTER(WHERE kind='upload'),0),
 coalesce(sum(o.bytes) FILTER(WHERE kind='upload' AND user_id=0),0),
 coalesce(sum(o.bytes) FILTER(WHERE kind='document' AND d.version IS NOT NULL),0),
 coalesce(sum(o.bytes) FILTER(WHERE kind='document' AND d.version IS NULL),0),
 coalesce(sum(o.bytes) FILTER(WHERE kind='retired'),0),
 coalesce(sum(o.bytes) FILTER(WHERE kind='reserved'),0),
 coalesce(sum(o.bytes) FILTER(WHERE kind<>'retired' AND (p.deleted=1 OR t.space_id IS NOT NULL)),0)
 FROM storage_objects o LEFT JOIN page_documents d ON d.page_id=o.page_id AND d.version=o.oid
 LEFT JOIN pages p ON p.id=o.page_id LEFT JOIN space_trash t ON t.space_id=o.space_id`).Scan(&result.Uploads, &result.Unknown, &result.Documents, &result.History, &result.Retired, &result.Reserved, &result.Trash)
	if err != nil {
		return err
	}
	result.Used = result.Database + result.Uploads + result.Documents + result.History + result.Retired + result.Reserved
	if result.Users, err = storageRanking(tx, "user", result.Settings.User); err != nil {
		return err
	}
	if result.Spaces, err = storageRanking(tx, "space", result.Settings.Space); err != nil {
		return err
	}
	write(w, 200, result)
	return nil
}

type personalSpaceStorage struct {
	memberUsage
	Space int64  `json:"space"`
	Name  string `json:"name"`
}

// Start with current memberships so empty spaces appear, but files retained
// after leaving a space only contribute to the user's overall balance.
func personalStorageBySpace(tx *sql.Tx, user, system int64) ([]personalSpaceStorage, error) {
	rows, err := tx.Query(`WITH usage AS (
 SELECT space_id,sum(bytes) AS used,coalesce(sum(bytes) FILTER(WHERE kind='reserved'),0) AS reserved
 FROM storage_objects WHERE user_id=?1 AND space_id>0 GROUP BY space_id
)
 SELECT s.id,s.name,coalesce(u.used,0),coalesce(u.reserved,0),coalesce(l.bytes,d.bytes,?2),
 CASE WHEN l.bytes IS NOT NULL THEN 'member' WHEN d.bytes IS NOT NULL THEN 'space' ELSE 'system' END
 FROM space_memberships m JOIN active_spaces s ON s.id=m.space_id
 LEFT JOIN usage u ON u.space_id=m.space_id
 LEFT JOIN storage_member_defaults d ON d.space_id=m.space_id
 LEFT JOIN storage_member_limits l ON l.space_id=m.space_id AND l.user_id=m.user_id
 WHERE m.user_id=?1 AND NOT EXISTS(SELECT 1 FROM space_bans b WHERE b.space_id=m.space_id AND b.user_id=m.user_id)
 ORDER BY s.name,s.id`, user, system)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []personalSpaceStorage{}
	for rows.Next() {
		var item personalSpaceStorage
		if err = rows.Scan(&item.Space, &item.Name, &item.Used, &item.Reserved, &item.Limit, &item.Source); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Server) accountStorage(w http.ResponseWriter, r *http.Request, u User) error {
	w.Header().Set("Cache-Control", "no-store")
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := loadStorageSettings(tx)
	if err != nil {
		return err
	}
	used, limit, err := scopeUsage(tx, "user", u.ID, c.User)
	if err != nil {
		return err
	}
	var reserved int64
	if err = tx.QueryRow("SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE kind='reserved' AND user_id=?", u.ID).Scan(&reserved); err != nil {
		return err
	}
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	info := map[string]any{"used": used, "reserved": reserved, "limit": limit, "warning": c.Warning, "file": c.File}
	if id := r.URL.Query().Get("space"); id != "" {
		space, e := strconv.ParseInt(id, 10, 64)
		if e != nil || !canEnterSpace(tx, u, space) {
			return sql.ErrNoRows
		}
		local, e := memberStorage(tx, space, u.ID, c.Member)
		if e != nil {
			return e
		}
		info["member"] = local
	} else if r.URL.Query().Get("view") == "spaces" {
		info["spaces"], err = personalStorageBySpace(tx, u.ID, c.Member)
		if err != nil {
			return err
		}
	}
	write(w, 200, info)
	return nil
}

func (s *Server) updateStorage(w http.ResponseWriter, r *http.Request, u User) (failure error) {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	var change struct {
		Settings *storageSettings `json:"settings"`
		Scope    string           `json:"scope"`
		ID       int64            `json:"id"`
		Limit    *int64           `json:"limit"`
		Revision *int64           `json:"revision"`
		Preview  bool             `json:"preview"`
		Token    string           `json:"token"`
	}
	r.Body = maxRequestBody(w, r.Body, 8192)
	if err := read(w, r, &change); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	if !change.Preview {
		defer s.auditRejectedChange(r, tx, &failure, u.ID, 0, 1, "workspace", "quota.update", "limit")
	}
	invalid := problem{400, "存储设置无效"}
	rev, err := storageRevision(tx, 0)
	if err != nil {
		return err
	}
	if change.Revision != nil && *change.Revision != rev {
		return quotaConflict()
	}
	old, err := loadStorageSettings(tx)
	if err != nil {
		return err
	}
	var impact quotaImpact
	var before, after any
	scope := change.Scope
	if c := change.Settings; c != nil {
		if change.Scope != "" || change.ID != 0 || change.Limit != nil || min(c.Workspace, c.Space, c.User, c.Member) < 0 || max(c.Workspace, c.Space, c.User, c.Member) > maxQuota || c.File < 1 || c.File > maxFile || c.Warning < 1 || c.Warning > 90 || c.HistoryDays < 0 || c.HistoryDays > 36500 {
			return invalid
		}
		scope, before, after = "settings", old, *c
		if impact, err = defaultQuotaImpact(tx, old, *c); err != nil {
			return err
		}
		if c.Workspace != old.Workspace {
			var used int64
			if err = tx.QueryRow("SELECT bytes FROM storage_total").Scan(&used); err != nil {
				return err
			}
			db, e := s.databaseSize()
			if e != nil {
				return e
			}
			impact.Affected++
			if c.Workspace > 0 && db+used > c.Workspace {
				impact.Over++
			}
		}
		if _, err = tx.Exec("UPDATE storage_member_policy SET bytes=?", c.Member); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE storage_settings SET workspace_bytes=?,space_bytes=?,user_bytes=?,file_bytes=?,warning_percent=?,history_days=?`, c.Workspace, c.Space, c.User, c.File, c.Warning, c.HistoryDays)
	} else {
		if change.Scope != "user" && change.Scope != "space" || change.ID < 1 || change.Limit == nil || *change.Limit < -1 || *change.Limit > maxQuota {
			return invalid
		}
		table := "users"
		if change.Scope == "space" {
			table = "spaces"
		}
		var exists bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM "+table+" WHERE id=?)", change.ID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return sql.ErrNoRows
		}
		var previous int64
		if err = tx.QueryRow("SELECT coalesce(max(bytes),-1) FROM storage_limits WHERE scope=? AND id=?", scope, change.ID).Scan(&previous); err != nil {
			return err
		}
		before, after = previous, *change.Limit
		effective := *change.Limit
		if effective == -1 {
			effective = old.User
			if scope == "space" {
				effective = old.Space
			}
		}
		used, _, e := scopeUsage(tx, scope, change.ID, effective)
		if e != nil {
			return e
		}
		impact.Affected = 1
		if effective > 0 && used > effective {
			impact.Over = 1
		}
		if *change.Limit == -1 {
			_, err = tx.Exec("DELETE FROM storage_limits WHERE scope=? AND id=?", change.Scope, change.ID)
		} else {
			_, err = tx.Exec("INSERT INTO storage_limits VALUES(?,?,?) ON CONFLICT(scope,id) DO UPDATE SET bytes=excluded.bytes", change.Scope, change.ID, *change.Limit)
		}
	}
	if err != nil {
		return err
	}
	impact.Token = impactToken(u.ID, rev, scope, change.ID, before, after, impact)
	if change.Preview {
		write(w, 200, impact)
		return nil
	}
	if change.Token != impact.Token || change.Revision == nil {
		return quotaConflict()
	}
	if err = recordQuota(tx, u.ID, 0, scope, change.ID, before, after); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]bool{"saved": true})
	return nil
}

func defaultQuotaImpact(tx *sql.Tx, old, next storageSettings) (out quotaImpact, err error) {
	// Count inherited rules only. Keep the result aggregate even for system admins.
	for _, item := range []struct {
		old, next int64
		query     string
	}{
		{old.User, next.User, `SELECT (SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE user_id=u.id) AS used
   FROM users u WHERE NOT EXISTS(SELECT 1 FROM storage_limits WHERE scope='user' AND id=u.id)`},
		{old.Space, next.Space, `SELECT (SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE space_id=s.id) AS used
   FROM spaces s WHERE NOT EXISTS(SELECT 1 FROM storage_limits WHERE scope='space' AND id=s.id)`},
		{old.Member, next.Member, `SELECT (SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE space_id=m.space_id AND user_id=m.user_id) AS used
   FROM (SELECT space_id,user_id FROM space_memberships UNION SELECT space_id,user_id FROM storage_objects WHERE space_id>0 AND user_id>0 AND bytes>0) m
   WHERE NOT EXISTS(SELECT 1 FROM storage_member_defaults WHERE space_id=m.space_id)
   AND NOT EXISTS(SELECT 1 FROM storage_member_limits WHERE space_id=m.space_id AND user_id=m.user_id)`},
	} {
		if item.old == item.next {
			continue
		}
		var count, over int
		err = tx.QueryRow("SELECT count(*),count(*) FILTER(WHERE ?1>0 AND used>?1) FROM ("+item.query+")", item.next).Scan(&count, &over)
		if err != nil {
			return out, err
		}
		out.Affected += count
		out.Over += over
	}
	return out, nil
}
