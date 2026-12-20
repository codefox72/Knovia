package knovia

import (
	"database/sql"
	"encoding/json"
)

type archiveShare struct {
	ID       int64           `json:"id"`
	PageID   int64           `json:"pageId"`
	Title    string          `json:"title"`
	Fixed    bool            `json:"fixed"`
	Revoke   bool            `json:"revoke"`
	Chapters []publicChapter `json:"chapters"`
	link     shareRecord
}

// A link rooted in a changed page is revoked. On ancestor links only the
// affected branch is removed, including pending grants and implicit grants
// on personal links. A separately shared active child remains independent.
func (out *archivePlan) planShares(tx *sql.Tx, space, root int64, ids []int64, enc *json.Encoder) error {
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	// A moved chapter can still have a dormant selection or invitation.
	// Retire it too, before moving the restored page back could expose it.
	links, err := listShares(tx, `WHERE x.space_id=?1 AND (x.page_id IN (SELECT value FROM json_each(?2))
 OR x.id IN (SELECT share_id FROM share_selected_chapters WHERE page_id IN (SELECT value FROM json_each(?2))
  UNION SELECT share_id FROM share_page_consents WHERE page_id IN (SELECT value FROM json_each(?2)) AND state IN ('approved','pending')
  UNION SELECT share_id FROM fixed_share_pages WHERE page_id IN (SELECT value FROM json_each(?2)))
 OR ((x.descendants OR fs.share_id IS NOT NULL) AND x.page_id IN (`+pageAncestors+`SELECT id FROM ancestors WHERE depth>0)))
 ORDER BY x.id`, space, string(data), root)
	if err != nil {
		return err
	}
	changed := map[int64]bool{}
	for _, id := range ids {
		changed[id] = true
	}
	for _, link := range links {
		impact := archiveShare{ID: link.ID, PageID: link.PageID, Title: link.Title, Fixed: link.Fixed, Revoke: changed[link.PageID], link: link, Chapters: []publicChapter{}}
		branch := root
		if impact.Revoke {
			branch = link.PageID
		}
		if err = impact.readChapters(tx, branch); err != nil {
			return err
		}
		if !impact.Revoke && len(impact.Chapters) == 0 {
			continue
		}
		if err = enc.Encode([]any{impact, link, link.AccessGeneration}); err != nil {
			return err
		}
		if err = link.signPolicyScope(tx, enc, link.creatorAbilities(tx).Has("download")); err != nil {
			return err
		}
		out.Shares = append(out.Shares, impact)
	}
	return nil
}

func (a *archiveShare) readChapters(tx *sql.Tx, root int64) error {
	query := subtree + `SELECT p.id,coalesce(p.parent_id,0),p.title FROM tree JOIN pages p USING(id)
 LEFT JOIN page_creation pc ON pc.page_id=p.id
 WHERE p.id<>?2 AND p.deleted=0 AND p.space_id=?3 AND
 ((pc.creator_id=?4 AND NOT ?5 AND NOT EXISTS(SELECT 1 FROM archive_share_exclusions WHERE share_id=?6 AND page_id=p.id))
 OR EXISTS(SELECT 1 FROM share_selected_chapters WHERE share_id=?6 AND page_id=p.id)
 OR EXISTS(SELECT 1 FROM share_page_consents WHERE share_id=?6 AND page_id=p.id AND state IN ('approved','pending')))
 ORDER BY p.id`
	args := []any{root, a.PageID, a.link.space, a.link.CreatorID, a.link.SelectedOnly, a.ID}
	if a.Fixed {
		query = subtree + `SELECT f.page_id,f.parent,h.title FROM tree JOIN fixed_share_pages f ON f.page_id=tree.id
 JOIN history h ON h.id=f.history_id WHERE f.share_id=? AND f.page_id<>? ORDER BY f.position`
		args = []any{root, a.ID, a.PageID}
	} else if !a.link.Descendants {
		return nil
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var chapter publicChapter
		if err = rows.Scan(&chapter.ID, &chapter.Parent, &chapter.Title); err != nil {
			return err
		}
		a.Chapters = append(a.Chapters, chapter)
	}
	return rows.Err()
}

func (a archiveShare) apply(tx *sql.Tx, actor int64, batch string) error {
	if a.Revoke {
		return a.link.revoke(tx, actor, batch)
	}
	ids := make([]int64, len(a.Chapters))
	for i, p := range a.Chapters {
		ids[i] = p.ID
	}
	if err := retireShareVisitors(tx, a.ID); err != nil {
		return err
	}
	if a.Fixed {
		if err := a.link.removeFixedBranches(tx, ids); err != nil {
			return err
		}
	} else {
		data, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		for _, stmt := range []string{
			`INSERT OR IGNORE INTO archive_share_exclusions(share_id,page_id) SELECT ?,value FROM json_each(?)`,
			`DELETE FROM share_selected_chapters WHERE share_id=? AND page_id IN (SELECT value FROM json_each(?))`,
			`DELETE FROM share_page_consents WHERE share_id=? AND page_id IN (SELECT value FROM json_each(?))`,
		} {
			if _, err = tx.Exec(stmt, a.ID, string(data)); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`DELETE FROM share_invite_alerts AS a WHERE a.share_id=? AND NOT EXISTS(
 SELECT 1 FROM share_page_consents c WHERE c.share_id=a.share_id AND c.author_id=a.user_id)`, a.ID); err != nil {
			return err
		}
	}
	return recordWebAudit(tx, actor, a.link.space, a.ID, "share", "share.trim", "chapters", batch)
}
