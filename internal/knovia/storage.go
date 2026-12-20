package knovia

import (
	"database/sql"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

//go:embed storage.sql
var storageSchema string

const minDiskFree int64 = 512 << 20
const maxStaging int64 = 512 << 20

type storageSettings struct {
	Workspace   int64 `json:"workspace"`
	Space       int64 `json:"space"`
	User        int64 `json:"user"`
	Member      int64 `json:"member"`
	File        int64 `json:"file"`
	Warning     int   `json:"warning"`
	HistoryDays int   `json:"historyDays"`
}

func loadStorageSettings(q reader) (c storageSettings, err error) {
	err = q.QueryRow("SELECT workspace_bytes,space_bytes,user_bytes,(SELECT bytes FROM storage_member_policy),file_bytes,warning_percent,history_days FROM storage_settings").Scan(&c.Workspace, &c.Space, &c.User, &c.Member, &c.File, &c.Warning, &c.HistoryDays)
	return
}

func (s *Server) databaseSize() (int64, error) {
	var total int64
	for _, name := range []string{s.database, s.database + "-wal"} {
		info, err := os.Stat(name)
		if errors.Is(err, os.ErrNotExist) && name != s.database {
			continue
		}
		if err != nil {
			return 0, err
		}
		total += info.Size()
	}
	return total, nil
}

func (s *Server) diskRoom(extra int64) error {
	free, err := availableDisk(s.uploads)
	if err != nil {
		return err
	}
	if free < minDiskFree+extra {
		return problem{507, "服务器磁盘剩余空间不足"}
	}
	return nil
}

func scopeUsage(q reader, scope string, id, def int64) (used, limit int64, err error) {
	column := "space_id"
	if scope == "user" {
		column = "user_id"
	}
	err = q.QueryRow("SELECT coalesce(sum(bytes),0),coalesce((SELECT bytes FROM storage_limits WHERE scope=? AND id=?),?) FROM storage_objects WHERE "+column+"=?", scope, id, def, id).Scan(&used, &limit)
	return
}

// Call after applying a positive delta in the same write transaction. Pending
// uploads already occupy their share. Zero scope IDs skip unaffected limits.
// dbGrowth covers new BLOB/text payloads not yet visible in the WAL on disk.
func (s *Server) checkStorage(tx *sql.Tx, space, user, dbGrowth int64, committing bool) error {
	c, err := loadStorageSettings(tx)
	if err != nil {
		return err
	}
	if user != 0 {
		used, limit, err := scopeUsage(tx, "user", user, c.User)
		if err != nil {
			return err
		}
		if limit > 0 && used > limit {
			return problem{413, "个人存储配额不足"}
		}
		if committing {
			if err := storageWarning(tx, "personalQuota", 0, user, used, limit, c.Warning); err != nil {
				return err
			}
		}
	}
	if space != 0 && user != 0 {
		usage, err := memberStorage(tx, space, user, c.Member)
		if err != nil {
			return err
		}
		if usage.Limit > 0 && usage.Used > usage.Limit {
			return problem{413, "本空间成员额度不足，请联系空间管理员"}
		}
		if committing {
			if err := storageWarning(tx, "memberQuota", space, user, usage.Used, usage.Limit, c.Warning); err != nil {
				return err
			}
		}
	}
	if space != 0 {
		used, limit, err := scopeUsage(tx, "space", space, c.Space)
		if err != nil {
			return err
		}
		if limit > 0 && used > limit {
			return problem{413, "空间存储配额不足"}
		}
		if committing {
			if err := storageWarning(tx, "spaceQuota", space, 0, used, limit, c.Warning); err != nil {
				return err
			}
		}
	}
	if c.Workspace > 0 {
		var used int64
		if err = tx.QueryRow("SELECT bytes FROM storage_total").Scan(&used); err != nil {
			return err
		}
		db, err := s.databaseSize()
		if err != nil {
			return err
		}
		if used+db+dbGrowth > c.Workspace {
			return problem{413, "工作区存储配额不足"}
		}
	}
	return s.diskRoom(dbGrowth)
}

func putObject(tx *sql.Tx, kind, id string, page, space, user, n int64) error {
	_, err := tx.Exec(`INSERT INTO storage_objects(kind,oid,page_id,space_id,user_id,bytes) VALUES(?,?,?,?,?,?)
 ON CONFLICT(kind,oid) DO UPDATE SET page_id=excluded.page_id,space_id=excluded.space_id,user_id=excluded.user_id,bytes=excluded.bytes`, kind, id, page, space, user, n)
	return err
}

func (s *Server) documentSize(page int64, version string) (int64, error) {
	if page <= 0 || !documentVersion.MatchString(version) {
		return 0, errors.New("invalid document path")
	}
	var size int64
	for _, name := range []string{"state.json", "page.md"} {
		info, err := os.Stat(filepath.Join(s.documents, strconv.FormatInt(page, 10), version, name))
		if err != nil {
			return 0, err
		}
		size += info.Size()
	}
	return size, nil
}

func (s *Server) publishDocument(tx *sql.Tx, page int64, version string, refs []string) error {
	var space, previous int64
	// Only an unpinned previous version frees space when the pointer moves.
	err := tx.QueryRow(`SELECT p.space_id,coalesce(o.bytes,0) FROM pages p LEFT JOIN page_documents d ON d.page_id=p.id
 LEFT JOIN storage_objects o ON o.oid=d.version AND o.kind='document'
 AND NOT EXISTS(SELECT 1 FROM history_documents WHERE version=d.version) WHERE p.id=?`, page).Scan(&space, &previous)
	if err != nil {
		return err
	}
	n, err := s.documentSize(page, version)
	if err != nil {
		return err
	}
	if err = pointIndexedDocument(tx, page, version, refs); err != nil {
		return err
	}
	if err = putObject(tx, "document", version, page, space, 0, n); err != nil {
		return err
	}
	if n <= previous {
		// No growth in the space. The replaced version still occupies disk
		// until the next sweep, so the workspace guard remains in effect.
		space = 0
	}
	return s.checkStorage(tx, space, 0, 0, true)
}

func (s *Server) storeInline(tx *sql.Tx, kind string, id, page, space, user, n int64) error {
	if kind == "draft" {
		var size int64
		if err := tx.QueryRow("SELECT coalesce((SELECT length(CAST(plans AS BLOB)) FROM draft_tasks WHERE draft_id=?),0)", id).Scan(&size); err != nil {
			return err
		}
		n += size
	}
	key := strconv.FormatInt(id, 10)
	var previous int64
	if err := tx.QueryRow("SELECT coalesce((SELECT bytes FROM storage_objects WHERE kind=? AND oid=?),0)", kind, key).Scan(&previous); err != nil {
		return err
	}
	if err := putObject(tx, kind, key, page, space, user, n); err != nil {
		return err
	}
	if n <= previous {
		return nil
	}
	return s.checkStorage(tx, space, user, n-previous, true)
}

// Report durable usage only. Concurrent reservations count for admission but
// must not send notifications for transfers which might still be cancelled.
func storageWarning(tx *sql.Tx, kind string, space, user, used, limit int64, warning int) error {
	if limit == 0 || used*100 < limit*int64(warning) {
		return nil
	}
	var pending int64
	if err := tx.QueryRow(`SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE kind='reserved'
 AND (?1=0 OR space_id=?1) AND (?2=0 OR user_id=?2)`, space, user).Scan(&pending); err != nil {
		return err
	}
	used -= pending
	if used*100 < limit*int64(warning) {
		return nil
	}
	detail := "接近配额"
	if used >= limit {
		detail = "已达配额"
	} else if used*100 >= limit*90 {
		detail = "存储空间即将用尽"
	}
	// At most one notice per level and recipient per day. A space-level
	// warning contains no member information or cross-space personal limit.
	_, err := tx.Exec(`WITH recipients AS (
 SELECT ?1 AS id WHERE ?1<>0
 UNION ALL SELECT user_id FROM active_managers WHERE space_id=?2 AND ?1=0
 )
 INSERT INTO activity_alerts(user_id,space_id,kind,title,detail)
 SELECT r.id,?2,?3,coalesce((SELECT name FROM active_spaces WHERE id=?2),''),?4
 FROM recipients r WHERE NOT EXISTS(
 SELECT 1 FROM activity_alerts a WHERE a.user_id=r.id AND a.space_id=?2 AND a.kind=?3
 AND a.kind IN ('personalQuota','spaceQuota','memberQuota') AND a.detail=?4 AND a.created>unixepoch()-86400)`, user, space, kind, detail)
	return err
}
