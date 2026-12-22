package knovia

import (
	"database/sql"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Each immutable file belongs to exactly one space via its owning page.
const textJobFiles = ` FROM attachment_text_jobs j JOIN files f ON f.id=j.file_id
 JOIN pages owner ON owner.id=f.page_id
 LEFT JOIN attachment_text_space_policy sp ON sp.space_id=owner.space_id `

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

func (patterns textExclusions) excludes(name, local string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(name, `\`, "/")))
	for _, p := range patterns {
		if matched, _ := path.Match(p, base); matched {
			return true
		}
	}
	// Local patterns are validated and normalized on save. They can only
	// add exclusions, including when the workspace policy changes later.
	for p := range strings.SplitSeq(local, "\n") {
		if p != "" {
			if matched, _ := path.Match(p, base); matched {
				return true
			}
		}
	}
	return false
}

func saveSpaceExclusions(tx *sql.Tx, space, expected int64, rules textExclusions) error {
	var revision int64
	var global string
	if err := tx.QueryRow(`SELECT g.exclusions,coalesce(sp.revision,0) FROM attachment_text_policy g
		LEFT JOIN attachment_text_space_policy sp ON sp.space_id=?`, space).Scan(&global, &revision); err != nil {
		return err
	}
	if expected != revision {
		return staleTask
	}
	workspace, err := parseTextExclusions(global)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO attachment_text_space_policy(space_id,exclusions,revision) VALUES(?,?,1)
		ON CONFLICT(space_id) DO UPDATE SET exclusions=excluded.exclusions, revision=revision+1`, space, strings.Join(rules, "\n")); err != nil {
		return err
	}
	return workspace.apply(tx, space)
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
		if err = rules.apply(tx, 0); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Remove both search postings and stored excerpts in the same transaction
// as the policy. Resetting the lease also invalidates a concurrent extraction.
func (patterns textExclusions) apply(tx *sql.Tx, space int64) error {
	rows, err := tx.Query(`SELECT j.id,f.name,j.status,j.reason,coalesce(sp.exclusions,'')`+textJobFiles+`
		WHERE j.reason<>'unsupported' AND (?=0 OR owner.space_id=?)`, space, space)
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
		var name, status, reason, local string
		if err = rows.Scan(&id, &name, &status, &reason, &local); err != nil {
			return err
		}
		exclude := patterns.excludes(name, local)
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
