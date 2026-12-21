package knovia

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const maxQuota = 1 << 50

type memberUsage struct {
	Used     int64  `json:"used"`
	Reserved int64  `json:"reserved"`
	Limit    int64  `json:"limit"`
	Source   string `json:"source"`
}

func memberStorage(q reader, space, user, system int64) (out memberUsage, err error) {
	err = q.QueryRow(`SELECT coalesce(sum(bytes),0),coalesce(sum(bytes) FILTER(WHERE kind='reserved'),0),
 coalesce((SELECT bytes FROM storage_member_limits WHERE space_id=?1 AND user_id=?2),
 (SELECT bytes FROM storage_member_defaults WHERE space_id=?1),?3),
 CASE WHEN EXISTS(SELECT 1 FROM storage_member_limits WHERE space_id=?1 AND user_id=?2) THEN 'member'
 WHEN EXISTS(SELECT 1 FROM storage_member_defaults WHERE space_id=?1) THEN 'space' ELSE 'system' END
 FROM storage_objects WHERE space_id=?1 AND user_id=?2`, space, user, system).Scan(&out.Used, &out.Reserved, &out.Limit, &out.Source)
	return
}

type localEntry struct {
	AI *memberAnswerMeter `json:"ai,omitempty"`
	memberUsage
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Left      bool   `json:"left"`
	Suspended bool   `json:"suspended,omitempty"`
}
type localReport struct {
	AI       *memberAnswerSettings `json:"ai,omitempty"`
	Used     int64                 `json:"used"`
	Limit    int64                 `json:"limit"`
	Warning  int                   `json:"warning"`
	Default  int64                 `json:"default"`
	Custom   bool                  `json:"custom"`
	System   int64                 `json:"system"`
	Revision int64                 `json:"revision"`
	Details  map[string]int64      `json:"details,omitempty"`
	Members  []localEntry          `json:"members,omitempty"`
	Shared   int64                 `json:"shared"`
	More     bool                  `json:"more"`
}

func storageRevision(q reader, space int64) (revision int64, err error) {
	err = q.QueryRow("SELECT count(*) FROM storage_events WHERE space_id=?", space).Scan(&revision)
	return
}

// Local reports only join storage objects inside the authorized space. Former
// members retain their attribution, but have no access through that attribution.
const spaceUsageByMember = `WITH usage AS (
 SELECT user_id,sum(bytes) AS used,coalesce(sum(bytes) FILTER(WHERE kind='reserved'),0) AS reserved
 FROM storage_objects WHERE space_id=?1 AND user_id>0 GROUP BY user_id
), people AS (
 SELECT user_id FROM space_memberships WHERE space_id=?1
 UNION SELECT user_id FROM usage WHERE used>0
) `

func (s *Server) spaceStorage(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	if err = requireSpaceManagement(tx, u, space); err != nil {
		return err
	}
	c, err := loadStorageSettings(tx)
	if err != nil {
		return err
	}
	result := localReport{Warning: c.Warning, System: c.Member}
	if result.Used, result.Limit, err = scopeUsage(tx, "space", space, c.Space); err != nil {
		return err
	}
	if result.Revision, err = storageRevision(tx, space); err != nil {
		return err
	}
	if err = tx.QueryRow("SELECT coalesce(max(bytes),?),count(*)>0 FROM storage_member_defaults WHERE space_id=?", c.Member, space).Scan(&result.Default, &result.Custom); err != nil {
		return err
	}
	query := r.URL.Query()
	switch query.Get("view") {
	case "":
	case "details":
		var uploads, documents, history, reviews, reserved, trash int64
		err = tx.QueryRow(`SELECT coalesce(sum(o.bytes) FILTER(WHERE kind='upload'),0),
  coalesce(sum(o.bytes) FILTER(WHERE kind='document' AND d.version IS NOT NULL),0),
  coalesce(sum(o.bytes) FILTER(WHERE kind='document' AND d.version IS NULL),0),
  coalesce(sum(o.bytes) FILTER(WHERE kind IN ('draft','round')),0),
  coalesce(sum(o.bytes) FILTER(WHERE kind='reserved'),0),
  coalesce(sum(o.bytes) FILTER(WHERE p.deleted=1),0)
  FROM storage_objects o LEFT JOIN pages p ON p.id=o.page_id
  LEFT JOIN page_documents d ON d.page_id=o.page_id AND d.version=o.oid WHERE o.space_id=?`, space).Scan(&uploads, &documents, &history, &reviews, &reserved, &trash)
		if err != nil {
			return err
		}
		result.Details = map[string]int64{"uploads": uploads, "documents": documents, "history": history, "reviews": reviews, "reserved": reserved, "trash": trash}
	case "members", "usage":
		offset := 0
		if query.Has("offset") {
			offset, err = strconv.Atoi(query.Get("offset"))
			if err != nil || offset < 0 {
				return sql.ErrNoRows
			}
		}
		if err = tx.QueryRow("SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE space_id=? AND user_id=0", space).Scan(&result.Shared); err != nil {
			return err
		}
		const size = 20
		columns, join, order := "", "", "coalesce(o.used,0)"
		if query.Get("view") == "members" {
			w.Header().Set("Cache-Control", "no-store")
			result.AI, err = memberAnswerSettingsFor(tx, space)
			if err != nil {
				return err
			}
			if result.AI != nil {
				columns = "," + memberMeterFields
				join = " LEFT JOIN answer_member_meters a ON a.space_id=?1 AND a.user_id=u.id "
				switch query.Get("sort") {
				case "calls":
					order = "a.used_calls"
				case "tokens":
					if result.AI.Space.SupportsTokens {
						order = "a.used_tokens"
					}
				}
			}
		}
		if query.Get("dir") == "asc" {
			order += " ASC"
		} else {
			order += " DESC"
		}
		rows, err := tx.Query(spaceUsageByMember+`SELECT u.id,u.name,m.user_id IS NULL,coalesce(o.used,0),coalesce(o.reserved,0),
    coalesce(l.bytes,?2),CASE WHEN l.bytes IS NOT NULL THEN 'member' WHEN ?3 THEN 'space' ELSE 'system' END,
    u.id IN (SELECT user_id FROM suspended_users)`+columns+`
    FROM people p JOIN users u ON u.id=p.user_id LEFT JOIN usage o ON o.user_id=u.id
    LEFT JOIN space_memberships m ON m.space_id=?1 AND m.user_id=u.id
    LEFT JOIN storage_member_limits l ON l.space_id=?1 AND l.user_id=u.id `+join+`
    WHERE (CASE WHEN ?4 THEN o.used>0 ELSE m.user_id IS NOT NULL END)
    AND instr(lower(u.name),lower(?5))>0 ORDER BY `+order+`,u.id LIMIT ?6 OFFSET ?7`, space, result.Default, result.Custom, query.Get("view") == "usage", strings.TrimSpace(query.Get("q")), size+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if len(result.Members) == size {
				result.More = true
				break
			}
			var m localEntry
			fields := []any{&m.ID, &m.Name, &m.Left, &m.Used, &m.Reserved, &m.Limit, &m.Source, &m.Suspended}
			if result.AI != nil {
				m.AI = new(memberAnswerMeter)
				fields = append(fields, m.AI.fields()...)
			}
			if err = rows.Scan(fields...); err != nil {
				return err
			}
			result.Members = append(result.Members, m)
		}
		if err = rows.Err(); err != nil {
			return err
		}
	default:
		return sql.ErrNoRows
	}
	write(w, 200, result)
	return nil
}

type quotaImpact struct {
	Affected int    `json:"affected"`
	Over     int    `json:"over"`
	Token    string `json:"token"`
}

func impactToken(values ...any) string {
	b, _ := json.Marshal(values)
	return digest(string(b))
}
func quotaConflict() error {
	return problem{409, "配额或影响范围已变化，请刷新后重试"}
}

func recordQuota(tx *sql.Tx, actor, space int64, scope string, user int64, old, current any) error {
	before, err := json.Marshal(old)
	if err != nil {
		return err
	}
	after, err := json.Marshal(current)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO storage_events(actor,space_id,scope,subject,previous,current) VALUES(?,?,?,?,?,?)", actor, space, scope, user, string(before), string(after))
	if err != nil {
		return err
	}
	return auditQuota(tx, actor, space, scope, user, old, current)
}

func (s *Server) updateMemberStorage(w http.ResponseWriter, r *http.Request, u User) (failure error) {
	space := pageID(r)
	var change struct {
		User     *int64 `json:"user"`
		Limit    *int64 `json:"limit"`
		Revision *int64 `json:"revision"`
		System   *int64 `json:"system"`
		Preview  bool   `json:"preview"`
		Token    string `json:"token"`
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
	if err = verifyAccountSession(tx, r, u.ID, false); err != nil {
		return err
	}
	if err = requireSpaceManagement(tx, u, space); err != nil {
		return err
	}
	if !change.Preview {
		defer s.auditRejectedChange(r, tx, &failure, u.ID, space, space, "space", "quota.update", "limit")
	}
	if change.User == nil || *change.User < 0 || change.Limit == nil || *change.Limit < -1 || *change.Limit > maxQuota || change.System == nil || change.Revision == nil {
		return problem{400, "存储设置无效"}
	}
	rev, err := storageRevision(tx, space)
	if err != nil {
		return err
	}
	c, err := loadStorageSettings(tx)
	if err != nil {
		return err
	}
	if *change.Revision != rev || *change.System != c.Member {
		return quotaConflict()
	}
	user, limit := *change.User, *change.Limit
	var impact quotaImpact
	var scopeIDs string
	var previous int64
	effective := limit
	if user == 0 {
		if err = tx.QueryRow("SELECT coalesce(max(bytes),-1) FROM storage_member_defaults WHERE space_id=?", space).Scan(&previous); err != nil {
			return err
		}
		if limit == -1 {
			effective = c.Member
		}
		err = tx.QueryRow(spaceUsageByMember+`SELECT count(*),count(*) FILTER(WHERE ?2>0 AND o.used>?2),
    coalesce(group_concat(CASE WHEN ?2>0 AND o.used>?2 THEN -p.user_id ELSE p.user_id END ORDER BY p.user_id),'')
    FROM people p LEFT JOIN usage o USING(user_id)
    WHERE NOT EXISTS(SELECT 1 FROM storage_member_limits l WHERE l.space_id=?1 AND l.user_id=p.user_id)`, space, effective).Scan(&impact.Affected, &impact.Over, &scopeIDs)
	} else {
		var inherited, used int64
		err = tx.QueryRow(`SELECT coalesce((SELECT bytes FROM storage_member_limits WHERE space_id=?1 AND user_id=?2),-1),
  coalesce((SELECT bytes FROM storage_member_defaults WHERE space_id=?1),?3),
  (SELECT coalesce(sum(bytes),0) FROM storage_objects WHERE space_id=?1 AND user_id=?2)
  FROM space_memberships WHERE space_id=?1 AND user_id=?2`, space, user, c.Member).Scan(&previous, &inherited, &used)
		if limit == -1 {
			effective = inherited
		}
		impact.Affected = 1
		if effective > 0 && used > effective {
			impact.Over = 1
		}
	}
	if err != nil {
		return err
	}
	impact.Token = impactToken(u.ID, space, user, rev, limit, effective, scopeIDs, impact)
	if change.Preview {
		write(w, 200, impact)
		return nil
	}
	if change.Token != impact.Token {
		return quotaConflict()
	}
	if user == 0 {
		if limit == -1 {
			_, err = tx.Exec("DELETE FROM storage_member_defaults WHERE space_id=?", space)
		} else {
			_, err = tx.Exec("INSERT INTO storage_member_defaults VALUES(?,?) ON CONFLICT(space_id) DO UPDATE SET bytes=excluded.bytes", space, limit)
		}
	} else if limit == -1 {
		_, err = tx.Exec("DELETE FROM storage_member_limits WHERE space_id=? AND user_id=?", space, user)
	} else {
		_, err = tx.Exec("INSERT INTO storage_member_limits VALUES(?,?,?) ON CONFLICT(space_id,user_id) DO UPDATE SET bytes=excluded.bytes", space, user, limit)
	}
	if err != nil {
		return err
	}
	if err = recordQuota(tx, u.ID, space, "member", user, previous, limit); err != nil {
		return err
	}
	if err = logSpaceAction(tx, space, u.ID, user, "memberQuota", fmt.Sprintf("%d → %d", previous, limit)); err != nil {
		return err
	}
	if user == u.ID && previous != limit {
		_, err = tx.Exec(`INSERT INTO activity_alerts(user_id,actor_id,space_id,kind,title,detail)
  SELECT a.user_id,?,a.space_id,'spaceUpdate',s.name,'另一位管理员调整了自己的成员配额'
  FROM active_managers a JOIN spaces s ON s.id=a.space_id WHERE a.space_id=? AND a.user_id<>?`, u.ID, space, u.ID)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, map[string]bool{"saved": true})
	return nil
}
