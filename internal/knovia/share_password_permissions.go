package knovia

import (
	"database/sql"
	"encoding/json"
)

// Access changes can affect a link through its creator or through a chapter
// author. Keep only visible IDs and download rights, never bodies or titles.
type shareAccessChange struct {
	space, page, user, group, moved int64
}

type visitorScope struct {
	generation int64
	partial    bool // A link rooted above a changed branch may have other visible siblings.
	// A key means the chapter is visible. Its value indicates download rights.
	downloads map[int64]bool
}

type visitorScopes struct {
	pages string
	links map[int64]visitorScope
}

func (change shareAccessChange) capture(q reader) (visitorScopes, error) {
	var before visitorScopes
	// A single-page link can only narrow without revocation if it owns files.
	where := `WHERE length(x.password_hash)>0
 AND (x.descendants OR EXISTS(SELECT 1 FROM files WHERE page_id=x.page_id))`
	var args []any
	if change.space != 0 {
		where += " AND x.space_id=?"
		args = append(args, change.space)
	}
	if change.user != 0 {
		where += ` AND x.id IN (
   SELECT id FROM external_shares WHERE user_id=? AND length(password_hash)>0
   UNION ALL SELECT share_id FROM share_page_consents WHERE author_id=? AND state='approved')`
		args = append(args, change.user, change.user)
	}
	if change.group != 0 {
		where += ` AND x.space_id IN (SELECT p.space_id FROM page_group_grants g JOIN pages p ON p.id=g.page_id WHERE g.group_id=?)`
		args = append(args, change.group)
	}
	if change.page != 0 || change.moved != 0 {
		// Check the partial index before building the potentially large region.
		var present bool
		if err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM external_shares x "+where+")", args...).Scan(&present); err != nil || !present {
			return before, err
		}
	}
	if change.moved != 0 {
		where += " AND x.page_id IN (" + subtree + "SELECT id FROM tree)"
		args = append(args, change.moved)
	}
	if change.page != 0 {
		region, err := selectSharePreviewRegion(q, permissionScope{Page: change.page}, nil)
		if err != nil {
			return before, err
		}
		before.pages = region.pages
		where += " AND x.page_id IN (SELECT value FROM json_each(?))"
		args = append(args, before.pages)
	}
	links, err := listShares(q, where, args...)
	if err != nil {
		return before, err
	}
	for _, link := range links {
		if shareDeadlinePassed(link.ExpiresAt) {
			continue
		}
		ops := link.creatorAbilities(q)
		if !ops.Has("share") {
			continue
		}
		downloads := map[int64]bool{link.PageID: ops.Has("download")}
		if _, err := link.collectChapters(q, before.pages, downloads); err != nil {
			return before, err
		}
		if len(downloads) == 1 && !downloads[link.PageID] {
			continue
		}
		if before.links == nil {
			before.links = make(map[int64]visitorScope)
		}
		_, includesBranch := downloads[change.page]
		before.links[link.ID] = visitorScope{
			generation: link.AccessGeneration,
			partial:    includesBranch && link.PageID != change.page,
			downloads:  downloads,
		}
	}
	return before, nil
}

// The ordinary root revocation sweep has already re-read the current link.
// A new chapter must not mask the disappearance of a different one.
func (before visitorScopes) retireNarrowed(tx *sql.Tx, current shareRecord, rootDownload bool) error {
	prev, ok := before.links[current.ID]
	if !ok || current.AccessGeneration != prev.generation || shareDeadlinePassed(current.ExpiresAt) {
		return nil
	}
	next := map[int64]bool{current.PageID: rootDownload}
	if _, err := current.collectChapters(tx, before.pages, next); err != nil {
		return err
	}
	var lost []int64
	for id, download := range prev.downloads {
		allowed, visible := next[id]
		if !visible {
			return retireShareVisitors(tx, current.ID)
		}
		if download && !allowed {
			lost = append(lost, id)
		}
	}
	if len(lost) == 0 {
		return nil
	}
	referenced, err := prev.lostDownloadReferenced(tx, current, lost, next)
	if err != nil || !referenced {
		return err
	}
	return retireShareVisitors(tx, current.ID)
}

func retireShareVisitors(tx *sql.Tx, id int64) error {
	_, err := tx.Exec("UPDATE external_shares SET access_generation=access_generation+1 WHERE id=?", id)
	return err
}

func (prev visitorScope) lostDownloadReferenced(q reader, item shareRecord, lost []int64, next map[int64]bool) (bool, error) {
	owners, err := json.Marshal(lost)
	if err != nil {
		return false, err
	}
	var present bool
	if item.Fixed {
		err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM fixed_share_files WHERE share_id=? AND owner IN (SELECT value FROM json_each(?)))", item.ID, string(owners)).Scan(&present)
		return present, err
	}
	if err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM files WHERE page_id IN (SELECT value FROM json_each(?)))", string(owners)).Scan(&present); err != nil || !present {
		return false, err
	}

	sources := make([]int64, 0, len(prev.downloads))
	for id := range prev.downloads {
		sources = append(sources, id)
	}
	if prev.partial {
		// A sibling outside the edited branch can link to the affected file.
		// Outside the comparison region visibility is unchanged. Inside, only
		// the old chapters above qualify, never newly admitted references.
		chapters, err := item.chaptersInScope(q, "")
		if err != nil {
			return false, err
		}
		for _, chapter := range chapters {
			if _, compared := next[chapter.ID]; !compared {
				sources = append(sources, chapter.ID)
			}
		}
	}
	ids, err := json.Marshal(sources)
	if err != nil {
		return false, err
	}
	// Only current published versions count. While an old document awaits
	// indexing we cannot rule out a reference without reading its body.
	err = q.QueryRow(`SELECT EXISTS(
 SELECT 1 FROM json_each(?) src
 LEFT JOIN page_documents d ON d.page_id=src.value
 LEFT JOIN document_attachment_versions v ON v.page_id=d.page_id AND v.version=d.version
 WHERE v.version IS NULL OR EXISTS(
   SELECT 1 FROM document_attachment_refs r JOIN files f ON f.id=r.file_id
   WHERE r.page_id=d.page_id AND r.version=d.version AND f.page_id IN (SELECT value FROM json_each(?))
 ))`, string(ids), string(owners)).Scan(&present)
	return present, err
}
