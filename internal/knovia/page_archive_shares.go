package knovia

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
)

type archiveShare struct {
	ID             int64           `json:"id"`
	PageID         int64           `json:"pageId"`
	Title          string          `json:"title"`
	Fixed          bool            `json:"fixed"`
	Revoke         bool            `json:"revoke"`
	Chapters       []publicChapter `json:"chapters"`
	link           shareRecord
	roots, changed string
}

// A link rooted in a changed page is revoked. On ancestor links only the
// affected branch is removed, including pending grants and implicit grants
// on personal links. A separately shared active child remains independent.
func (out *archivePlan) planShares(pages batchPageSnapshot, space int64, roots, ids []int64, enc *json.Encoder) error {
	tx := pages.tx
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rootIDs, err := json.Marshal(roots)
	if err != nil {
		return err
	}
	// A moved chapter can still have a dormant selection or invitation.
	// Retire it too, before moving the restored page back could expose it.
	links, err := listShares(tx, `WHERE x.space_id=?1 AND (x.page_id IN (SELECT value FROM json_each(?2))
 OR x.id IN (SELECT share_id FROM share_selected_chapters WHERE page_id IN (SELECT value FROM json_each(?2))
  UNION SELECT share_id FROM share_page_consents WHERE page_id IN (SELECT value FROM json_each(?2)) AND state IN ('approved','pending')
  UNION SELECT share_id FROM fixed_share_pages WHERE page_id IN (SELECT value FROM json_each(?2)))
 OR ((x.descendants OR fs.share_id IS NOT NULL) AND x.page_id IN (
  WITH RECURSIVE ancestors(id) AS (SELECT value FROM json_each(?3)
   UNION SELECT p.parent_id FROM pages p JOIN ancestors a ON p.id=a.id WHERE p.parent_id IS NOT NULL)
  SELECT id FROM ancestors)))
 ORDER BY x.id`, space, string(data), string(rootIDs))
	if err != nil {
		return err
	}
	changed := map[int64]bool{}
	for _, id := range ids {
		changed[id] = true
	}
	for _, link := range links {
		impact := archiveShare{ID: link.ID, PageID: link.PageID, Title: link.Title, Fixed: link.Fixed, Revoke: changed[link.PageID], link: link, changed: string(data), Chapters: []publicChapter{}}
		branch := string(rootIDs)
		if impact.Revoke {
			branch = fmt.Sprintf("[%d]", link.PageID)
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
		if err = link.signPolicyScope(pages, enc, link.creatorAbilities(tx).Has("download")); err != nil {
			return err
		}
		out.Shares = append(out.Shares, impact)
	}
	return nil
}

func (a *archiveShare) readChapters(tx *sql.Tx, root string) error {
	a.roots = root
	// A link can now be rooted below its own formerly selected chapter.
	// Stop at that root so its independent chapters remain shared.
	// Only a root below this particular link can affect implicit personal
	// grants. Explicitly selected, invited or fixed chapters may have moved
	// outside its tree. Follow their dependent grants only if a changed
	// page itself carries a grant on this link.
	const linked = `WITH RECURSIVE linked(id) AS (
 SELECT value FROM json_each(?1) roots WHERE EXISTS (
  WITH RECURSIVE ancestors(id) AS (
   SELECT roots.value UNION SELECT p.parent_id FROM ancestors a JOIN pages p ON p.id=a.id
    WHERE p.id<>?2 AND p.deleted=0 AND p.space_id=?3
  ) SELECT 1 FROM ancestors WHERE id=?2)
 UNION SELECT p.id FROM linked t CROSS JOIN pages p ON p.parent_id=t.id WHERE p.id<>?2 AND p.space_id=?3) `
	// Probe pages by tree ID. Otherwise SQLite can rescan the recursive
	// result for every live page in the space just to satisfy ORDER BY.
	query := linked + `, dormant(id) AS (
 SELECT value FROM json_each(?7) WHERE value<>?2 AND (
  EXISTS(SELECT 1 FROM share_selected_chapters WHERE share_id=?6 AND page_id=value)
  OR EXISTS(SELECT 1 FROM share_page_consents WHERE share_id=?6 AND page_id=value AND state IN ('approved','pending')))
 UNION SELECT p.id FROM dormant d CROSS JOIN pages p ON p.parent_id=d.id WHERE p.id<>?2 AND p.space_id=?3),
 tree(id) AS (SELECT id FROM linked UNION SELECT id FROM dormant)
 SELECT p.id,coalesce(p.parent_id,0),p.title FROM tree CROSS JOIN pages p USING(id)
 LEFT JOIN page_creation pc ON pc.page_id=p.id
 WHERE p.id<>?2 AND p.deleted=0 AND p.space_id=?3 AND
 ((pc.creator_id=?4 AND NOT ?5 AND p.id IN (SELECT id FROM linked) AND NOT EXISTS(SELECT 1 FROM archive_share_exclusions WHERE share_id=?6 AND page_id=p.id))
 OR EXISTS(SELECT 1 FROM share_selected_chapters WHERE share_id=?6 AND page_id=p.id)
 OR EXISTS(SELECT 1 FROM share_page_consents WHERE share_id=?6 AND page_id=p.id AND state IN ('approved','pending')))
 ORDER BY p.id`
	args := []any{root, a.PageID, a.link.space, a.link.CreatorID, a.link.SelectedOnly, a.ID, a.changed}
	if a.Fixed {
		// removeFixedBranches follows the retained hierarchy, which can
		// differ from the current page layout. Preview that same closure.
		query = linked + `, tree(id) AS (
 SELECT id FROM linked UNION SELECT value FROM json_each(?7)
 UNION SELECT f.page_id FROM tree t JOIN fixed_share_pages f ON f.parent=t.id AND f.share_id=?6)
 SELECT f.page_id,f.parent,h.title FROM tree JOIN fixed_share_pages f ON f.page_id=tree.id
 JOIN history h ON h.id=f.history_id WHERE f.share_id=?6 AND f.page_id<>?2 ORDER BY f.position`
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
	// The fixed manifest is deleted with the branch.
	var versions map[int64]int64
	if a.Fixed {
		var err error
		versions, err = a.link.auditVersions(tx)
		if err != nil {
			return err
		}
	}
	ids := make([]int64, len(a.Chapters))
	for i, p := range a.Chapters {
		ids[i] = p.ID
		if err := a.link.auditPage(tx, actor, p.ID, versions[p.ID], "removed", batch); err != nil {
			return err
		}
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
	return a.link.auditSummary(tx, actor, "share.trim", "chapters", batch)
}

// Used by both unarchiving and relocating a detached trash branch. Only
// the number of affected links is public. The pairs remain server-side.
type implicitSharePlan struct {
	ImplicitShares int `json:"implicitShares"`
	exclusions     [][2]int64
}

// Old personal links have no stored chapter list or move history. Protect
// the restored pages themselves on every existing implicit same-author link,
// even if they are currently outside its tree. New links remain independent.
func (out *implicitSharePlan) planExclusions(pages batchPageSnapshot, space int64, ids []int64, enc *json.Encoder) error {
	tx := pages.tx
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT x.id,c.page_id FROM page_creation c JOIN external_shares x ON c.creator_id=x.user_id
 WHERE c.page_id IN (SELECT value FROM json_each(?)) AND x.space_id=? AND x.page_id<>c.page_id
 AND x.descendants AND NOT x.selected_only
 AND NOT EXISTS(SELECT 1 FROM fixed_shares WHERE share_id=x.id)
 AND NOT EXISTS(SELECT 1 FROM archive_share_exclusions WHERE share_id=x.id AND page_id=c.page_id)
 ORDER BY x.id,c.page_id`, string(data), space)
	if err != nil {
		return err
	}
	defer rows.Close()
	var previous int64
	for rows.Next() {
		var pair [2]int64
		if err = rows.Scan(&pair[0], &pair[1]); err != nil {
			return err
		}
		if pair[0] != previous {
			out.ImplicitShares++
			previous = pair[0]
		}
		out.exclusions = append(out.exclusions, pair)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// A replacement may reuse the deleted link's numeric ID. Bind its
	// identity, settings and effective scope without exposing link tokens.
	for i, pair := range out.exclusions {
		if i > 0 && out.exclusions[i-1][0] == pair[0] {
			continue
		}
		link, err := scanShare(tx.QueryRow(selectShare+"WHERE x.id=?", pair[0]))
		if err != nil {
			return err
		}
		ops := link.creatorAbilities(tx)
		if err = enc.Encode([]any{link, link.manager, link.eligible, ops, link.active(tx)}); err != nil {
			return err
		}
		if err = link.signPolicyScope(pages, enc, ops.Has("download")); err != nil {
			return err
		}
	}
	return enc.Encode(out.exclusions)
}

func (out implicitSharePlan) excludeImplicitChapters(tx *sql.Tx, actor, space int64, batch string) error {
	if len(out.exclusions) == 0 {
		return nil
	}
	data, err := json.Marshal(out.exclusions)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO archive_share_exclusions SELECT value->>0,value->>1 FROM json_each(?)`, string(data)); err != nil {
		return err
	}
	var item shareRecord
	for _, pair := range out.exclusions {
		if pair[0] != item.ID {
			item = shareRecord{ID: pair[0], space: space}
			if err = tx.QueryRow("SELECT page_id FROM external_shares WHERE id=?", item.ID).Scan(&item.PageID); err != nil {
				return err
			}
			if err = item.auditSummary(tx, actor, "share.exclude", "chapters", batch); err != nil {
				return err
			}
		}
		if err = item.auditPage(tx, actor, pair[1], 0, "excluded", batch); err != nil {
			return err
		}
	}
	return nil
}

// Ancestor links and their chapters can expose titles outside the selected
// pages. Fixed links display the retained version's title.
func (a archiveShare) recheck(tx *sql.Tx) error {
	current, err := scanShare(tx.QueryRow(selectShare+"WHERE x.id=?", a.ID))
	if err != nil {
		return err
	}
	if a.link != current {
		return archiveConflict
	}
	chapters := a.Chapters
	a.Chapters = nil
	if err = a.readChapters(tx, a.roots); err != nil {
		return err
	}
	if !slices.Equal(chapters, a.Chapters) {
		return archiveConflict
	}
	return nil
}
