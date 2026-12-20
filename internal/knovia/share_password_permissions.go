package knovia

import "database/sql"

// Access changes can affect a link through its creator or through a chapter
// author. Keep only the previously visible IDs, never page bodies or titles.
type shareAccessChange struct {
	space, page, user, group int64
}

type visitorScope struct {
	generation int64
	chapters   map[int64]bool
}

type visitorScopes struct {
	pages string
	links map[int64]visitorScope
}

func (change shareAccessChange) capture(q reader) (visitorScopes, error) {
	var before visitorScopes
	where := "WHERE x.descendants AND length(x.password_hash)>0"
	var args []any
	if change.space != 0 {
		where += " AND x.space_id=?"
		args = append(args, change.space)
	}
	if change.user != 0 {
		where += ` AND x.id IN (
   SELECT id FROM external_shares WHERE user_id=? AND descendants AND length(password_hash)>0
   UNION ALL SELECT share_id FROM share_page_consents WHERE author_id=? AND state='approved')`
		args = append(args, change.user, change.user)
	}
	if change.group != 0 {
		where += ` AND x.space_id IN (SELECT p.space_id FROM page_group_grants g JOIN pages p ON p.id=g.page_id WHERE g.group_id=?)`
		args = append(args, change.group)
	}
	if change.page != 0 {
		// Check the partial index before building the potentially large region.
		var present bool
		if err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM external_shares x "+where+")", args...).Scan(&present); err != nil || !present {
			return before, err
		}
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
		if !link.active(q) {
			continue
		}
		chapters, err := link.chaptersInScope(q, before.pages)
		if err != nil {
			return before, err
		}
		if len(chapters) < 2 {
			continue
		}
		if before.links == nil {
			before.links = make(map[int64]visitorScope)
		}
		before.links[link.ID] = visitorScope{link.AccessGeneration, publicChapterIDs(chapters)}
	}
	return before, nil
}

// The ordinary root revocation sweep has already re-read the current link.
// A new chapter must not mask the disappearance of a different one.
func (before visitorScopes) retireNarrowed(tx *sql.Tx, current shareRecord) error {
	prev, ok := before.links[current.ID]
	if !ok || current.AccessGeneration != prev.generation || shareDeadlinePassed(current.ExpiresAt) {
		return nil
	}
	chapters, err := current.chaptersInScope(tx, before.pages)
	if err != nil {
		return err
	}
	for _, chapter := range chapters {
		delete(prev.chapters, chapter.ID)
	}
	if len(prev.chapters) == 0 {
		return nil
	}
	_, err = tx.Exec("UPDATE external_shares SET access_generation=access_generation+1 WHERE id=?", current.ID)
	return err
}
