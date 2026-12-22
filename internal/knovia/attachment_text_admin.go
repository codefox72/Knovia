package knovia

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
)

// Use the same eligibility check in the report and the conditional write.
const retryableTextJob = `(status='failed' AND reason IN ('timeout','missing','failed'))`

type textJobRow struct {
	Bytes     int64  `json:"bytes"`
	PageID    int64  `json:"pageId"`
	Retryable bool   `json:"retryable"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
	Attempts  int    `json:"attempts"`
}
type textIndexStatus struct {
	SpaceExclusions string       `json:"spaceExclusions"`
	SpaceRevision   int64        `json:"spaceRevision"`
	SpaceID         int64        `json:"spaceId,omitempty"`
	Exclusions      string       `json:"exclusions"`
	UserID          int64        `json:"userId"`
	Enabled         bool         `json:"enabled"`
	MaxMiB          int          `json:"maxMiB"`
	Revision        int64        `json:"revision"`
	Bytes           int64        `json:"bytes"`
	Pending         int          `json:"pending"`
	Success         int          `json:"success"`
	Failed          int          `json:"failed"`
	Skipped         int          `json:"skipped"`
	Unsupported     int          `json:"unsupported"`
	Excluded        int          `json:"excluded"`
	Filter          string       `json:"filter"`
	Jobs            []textJobRow `json:"jobs"`
	More            bool         `json:"more"`
}

func (s *Server) attachmentTextAdmin(w http.ResponseWriter, r *http.Request, u User) error {
	space := pageID(r)
	if r.PathValue("id") != "" && space < 1 {
		return sql.ErrNoRows
	}
	if space == 0 && !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	offset, err := strconv.Atoi(r.URL.Query().Get("offset"))
	if r.URL.Query().Has("offset") && (err != nil || offset < 0) {
		return problem{400, "请求格式无效"}
	}
	filter := r.URL.Query().Get("status")
	order := "j.id DESC"
	switch filter {
	case "", "pending", "success", "skipped", "failed":
	case "auto":
		order = "CASE j.status WHEN 'failed' THEN 0 WHEN 'skipped' THEN 1 WHEN 'pending' THEN 2 ELSE 3 END, j.id DESC"
	default:
		return problem{400, "请求格式无效"}
	}
	if r.Method == http.MethodPost {
		if err = s.changeAttachmentIndex(w, r, u, space); err != nil {
			return err
		}
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	out := textIndexStatus{SpaceID: space, UserID: u.ID, Jobs: []textJobRow{}}
	if err = tx.QueryRow(`SELECT s.enabled,s.max_mib,s.revision,g.exclusions,coalesce(sp.exclusions,''),coalesce(sp.revision,0)
		FROM attachment_text_settings s CROSS JOIN attachment_text_policy g
		LEFT JOIN attachment_text_space_policy sp ON sp.space_id=?`, space).Scan(&out.Enabled, &out.MaxMiB, &out.Revision, &out.Exclusions, &out.SpaceExclusions, &out.SpaceRevision); err != nil {
		return err
	}
	rules, err := parseTextExclusions(out.Exclusions)
	if err != nil {
		return err
	}
	// Select the owning page once per file, even if several pages link to it.
	rows, err := tx.Query(`SELECT j.file_id,f.page_id,f.name,j.status,j.reason,j.attempts,j.bytes,`+retryableTextJob+`,
  CASE WHEN j.reason='unsupported' THEN coalesce(sp.exclusions,'') ELSE '' END`+textJobFiles+`
  WHERE j.parser=? AND (?=0 OR owner.space_id=?)
  ORDER BY `+order, textParserVersion, space, space)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row textJobRow
		var local string
		if err = rows.Scan(&row.ID, &row.PageID, &row.Name, &row.Status, &row.Reason, &row.Attempts, &row.Bytes, &row.Retryable, &local); err != nil {
			return err
		}
		visible, err := s.canReadAttachmentText(tx, u, row.ID)
		if err != nil {
			return err
		}
		if !visible {
			continue
		}
		// Even aggregate counts require the same live reference and download rights.
		// A new exclusion takes precedence without discarding a cached format.
		if row.Reason == "excluded" || row.Reason == "unsupported" && rules.excludes(row.Name, local) {
			out.Excluded++
			continue
		}
		if row.Reason == "unsupported" {
			out.Unsupported++
			continue
		}
		out.Bytes += row.Bytes
		switch row.Status {
		case "pending":
			out.Pending++
		case "success":
			out.Success++
		case "skipped":
			out.Skipped++
		case "failed":
			out.Failed++
		}
		if filter == "auto" {
			filter = row.Status
		}
		if filter != "" && filter != row.Status {
			continue
		}
		if offset > 0 {
			offset--
			continue
		}
		if len(out.Jobs) < 30 {
			row.Retryable = out.Enabled && row.Retryable
			out.Jobs = append(out.Jobs, row)
		} else {
			out.More = true
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	out.Filter = filter
	if err = s.recheckManagementScope(r, u, space); err != nil {
		return err
	}
	write(w, 200, out)
	return nil
}

func (s *Server) changeAttachmentIndex(w http.ResponseWriter, r *http.Request, u User, space int64) error {
	var in struct {
		SpaceID       int64   `json:"spaceId"`
		SpaceRevision *int64  `json:"spaceRevision"`
		UserID        int64   `json:"userId"`
		Revision      *int64  `json:"revision"`
		MaxMiB        *int    `json:"maxMiB"`
		Action        string  `json:"action"`
		Exclusions    *string `json:"exclusions"`
		ID            string  `json:"id"`
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	localPolicy := in.Action == "space-exclude"
	if localPolicy && (space == 0 || in.SpaceID != space || in.SpaceRevision == nil) {
		return problem{400, "请求格式无效"}
	}
	if (in.Action == "exclude" || localPolicy) != (in.Exclusions != nil) || in.Action != "retry" && in.ID != "" || in.MaxMiB != nil && (in.Action != "rebuild" || *in.MaxMiB < 1 || *in.MaxMiB > 20) {
		return problem{400, "请求格式无效"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, space); err != nil {
		return err
	}
	if space != 0 && in.Action != "retry" && !localPolicy {
		return problem{403, "需要管理员权限"}
	}
	var revision int64
	var enabled bool
	var maxMiB int
	if err = tx.QueryRow("SELECT enabled,max_mib,revision FROM attachment_text_settings").Scan(&enabled, &maxMiB, &revision); err != nil {
		return err
	}
	if in.UserID != u.ID || in.Revision == nil || *in.Revision != revision {
		return staleTask
	}
	switch in.Action {
	case "enable", "disable":
		enabled = in.Action == "enable"
		if !enabled {
			if _, err = tx.Exec("UPDATE attachment_text_jobs SET lease=0 WHERE lease<>0"); err != nil {
				return err
			}
		}
	case "clear", "rebuild":
		enabled = in.Action == "rebuild"
		if in.MaxMiB != nil {
			maxMiB = *in.MaxMiB
		}
		if _, err = tx.Exec("DELETE FROM attachment_text_links; DELETE FROM attachment_text_fts"); err != nil {
			return err
		}
		// A rebuild cannot change an immutable upload's format. An explicit
		// clear still removes all derived data, including recognition results.
		if _, err = tx.Exec("DELETE FROM attachment_text_jobs WHERE ? OR parser<>? OR reason<>'unsupported'", !enabled, textParserVersion); err != nil {
			return err
		}
	case "exclude", "space-exclude":
		rules, err := parseTextExclusions(*in.Exclusions)
		if err != nil {
			return err
		}
		if localPolicy {
			err = saveSpaceExclusions(tx, space, *in.SpaceRevision, rules)
		} else if err = rules.apply(tx, 0); err == nil {
			_, err = tx.Exec("UPDATE attachment_text_policy SET exclusions=?", strings.Join(rules, "\n"))
		}
		if err != nil {
			return err
		}
	case "retry":
		// A user may manage several spaces. Check the selected space and
		// the live download rights in the same transaction as the retry.
		if space != 0 {
			var found int
			if err = tx.QueryRow("SELECT 1 FROM current_attachment_text WHERE file_id=? AND space_id=? LIMIT 1", in.ID, space).Scan(&found); err != nil {
				return err
			}
		}
		visible, err := s.canReadAttachmentText(tx, u, in.ID)
		if err != nil {
			return err
		}
		if !visible {
			return sql.ErrNoRows
		}
		if !enabled {
			return staleTask
		}
		result, err := tx.Exec(`UPDATE attachment_text_jobs SET status='pending',reason='',lease=0
    WHERE file_id=? AND parser=? AND `+retryableTextJob, in.ID, textParserVersion)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return staleTask
		}
	default:
		return problem{400, "无效的操作"}
	}
	if space == 0 {
		if _, err = tx.Exec("UPDATE attachment_text_settings SET revision=revision+1,enabled=?,max_mib=?", enabled, maxMiB); err != nil {
			return err
		}
	}
	if err = recordAuditAction(tx, u.ID, space, "attachment.index."+in.Action, "index"); err != nil {
		return err
	}
	return tx.Commit()
}
