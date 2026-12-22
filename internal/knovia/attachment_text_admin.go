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
	Retryable bool   `json:"retryable"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
	Attempts  int    `json:"attempts"`
}
type textIndexStatus struct {
	Exclusions  string       `json:"exclusions"`
	UserID      int64        `json:"userId"`
	Enabled     bool         `json:"enabled"`
	MaxMiB      int          `json:"maxMiB"`
	Revision    int64        `json:"revision"`
	Bytes       int64        `json:"bytes"`
	Pending     int          `json:"pending"`
	Success     int          `json:"success"`
	Failed      int          `json:"failed"`
	Skipped     int          `json:"skipped"`
	Unsupported int          `json:"unsupported"`
	Excluded    int          `json:"excluded"`
	Filter      string       `json:"filter"`
	Jobs        []textJobRow `json:"jobs"`
	More        bool         `json:"more"`
}

func (s *Server) attachmentTextAdmin(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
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
		if err = s.changeAttachmentIndex(w, r, u); err != nil {
			return err
		}
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	out := textIndexStatus{UserID: u.ID, Jobs: []textJobRow{}}
	if err = tx.QueryRow("SELECT enabled,max_mib,revision,exclusions FROM attachment_text_settings CROSS JOIN attachment_text_policy").Scan(&out.Enabled, &out.MaxMiB, &out.Revision, &out.Exclusions); err != nil {
		return err
	}
	rules, err := parseTextExclusions(out.Exclusions)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT file_id,f.name,j.status,j.reason,j.attempts,j.bytes,`+retryableTextJob+` FROM attachment_text_jobs j JOIN files f ON j.file_id=f.id
  WHERE parser=? ORDER BY `+order, textParserVersion)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row textJobRow
		var bytes int64
		if err = rows.Scan(&row.ID, &row.Name, &row.Status, &row.Reason, &row.Attempts, &bytes, &row.Retryable); err != nil {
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
		if row.Reason == "excluded" || row.Reason == "unsupported" && rules.excludes(row.Name) {
			out.Excluded++
			continue
		}
		if row.Reason == "unsupported" {
			out.Unsupported++
			continue
		}
		out.Bytes += bytes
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
	write(w, 200, out)
	return nil
}

func (s *Server) changeAttachmentIndex(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		UserID     int64   `json:"userId"`
		Revision   *int64  `json:"revision"`
		MaxMiB     *int    `json:"maxMiB"`
		Action     string  `json:"action"`
		Exclusions *string `json:"exclusions"`
		ID         string  `json:"id"`
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	if (in.Action == "exclude") != (in.Exclusions != nil) || in.Action != "retry" && in.ID != "" || in.MaxMiB != nil && (in.Action != "rebuild" || *in.MaxMiB < 1 || *in.MaxMiB > 20) {
		return problem{400, "请求格式无效"}
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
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
	case "exclude":
		rules, err := parseTextExclusions(*in.Exclusions)
		if err != nil {
			return err
		}
		if err = rules.apply(tx); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE attachment_text_policy SET exclusions=?", strings.Join(rules, "\n")); err != nil {
			return err
		}
	case "retry":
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
	if _, err = tx.Exec("UPDATE attachment_text_settings SET revision=revision+1,enabled=?,max_mib=?", enabled, maxMiB); err != nil {
		return err
	}
	if err = recordAuditAction(tx, u.ID, 0, "attachment.index."+in.Action, "index"); err != nil {
		return err
	}
	return tx.Commit()
}
