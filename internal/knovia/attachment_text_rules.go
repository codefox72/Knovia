package knovia

import (
	"database/sql"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

type textExclusions []string

func parseTextExclusions(raw string) (textExclusions, error) {
	var patterns textExclusions
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		pattern := strings.ToLower(strings.TrimSpace(line))
		if pattern == "" || seen[pattern] {
			continue
		}
		if len(patterns) >= 64 || utf8.RuneCountInString(pattern) > 128 || strings.ContainsAny(pattern, "/\\[]") || strings.IndexFunc(pattern, unicode.IsControl) >= 0 {
			return nil, problem{400, "排除规则最多 64 条，每条最多 128 个字符，仅支持文件名和通配符 *、?"}
		}
		seen[pattern] = true
		patterns = append(patterns, pattern)
	}
	return patterns, nil
}

func (patterns textExclusions) excludes(name string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(name, `\`, "/")))
	for _, p := range patterns {
		if matched, _ := path.Match(p, base); matched {
			return true
		}
	}
	return false
}

// Preserve already searchable documents while retrying the files the
// previous parser skipped because of their extension or encoding.
func initAttachmentText(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(attachmentTextSchema); err != nil {
		return err
	}
	var old bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM attachment_text_jobs WHERE parser=1)").Scan(&old); err != nil {
		return err
	}
	if old {
		var raw string
		if err = tx.QueryRow("SELECT exclusions FROM attachment_text_policy").Scan(&raw); err != nil {
			return err
		}
		rules, err := parseTextExclusions(raw)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`DELETE FROM attachment_text_jobs
   WHERE parser=1 AND status='skipped' AND reason IN ('unsupported','encoding')`); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE attachment_text_jobs SET parser=? WHERE parser=1", textParserVersion); err != nil {
			return err
		}
		if err = rules.apply(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Remove both search postings and stored excerpts in the same transaction
// as the policy. Resetting the lease also invalidates a concurrent extraction.
func (patterns textExclusions) apply(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT j.id,f.name,j.status,j.reason FROM attachment_text_jobs j JOIN files f ON f.id=j.file_id WHERE j.reason<>'unsupported'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type change struct {
		id               int64
		exclude, indexed bool
	}
	var changes []change
	for rows.Next() {
		var id int64
		var name, status, reason string
		if err = rows.Scan(&id, &name, &status, &reason); err != nil {
			return err
		}
		exclude := patterns.excludes(name)
		if exclude != (reason == "excluded") {
			changes = append(changes, change{id, exclude, status == "success"})
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, c := range changes {
		if c.indexed {
			if _, err = tx.Exec("DELETE FROM attachment_text_fts WHERE rowid=?", c.id); err != nil {
				return err
			}
		}
		if !c.exclude {
			// Rediscover newly eligible files through the same format check.
			_, err = tx.Exec("DELETE FROM attachment_text_jobs WHERE id=?", c.id)
		} else {
			_, err = tx.Exec(`UPDATE attachment_text_jobs SET status='skipped',reason='excluded',lease=0,digest='',body='',marks='',bytes=0 WHERE id=?`, c.id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
