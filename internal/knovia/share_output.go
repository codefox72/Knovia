package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
)

type publishedVersion struct {
	epoch, revision int64
	document        string
}

func versionOfPublishedPage(p Page) publishedVersion {
	return publishedVersion{p.Epoch, p.Revision, p.document}
}

// The projection snapshot is released before opening attachments. Recheck
// the materialized result against a fresh, short read transaction, without
// reloading HTML or holding a connection while sending bytes to the client.
func (r *shareRenderer) recheckOutput(req *http.Request) error {
	tx, err := r.server.readers.BeginTx(req.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := scanShare(tx.QueryRow(selectShare+"WHERE x.token=?", r.Token))
	if err != nil {
		return err
	}
	if current.Fixed != r.Fixed || current.ID != r.ID || current.PageID != r.PageID || current.CreatorID != r.CreatorID || current.space != r.space || !current.active(tx) {
		return sql.ErrNoRows
	}
	if err := r.checkChapters(tx, current); err != nil {
		return err
	}
	// References, including enclosing links and synchronized blocks, are
	// valid only for the published versions and site that were projected.
	if err := r.checkDocuments(tx); err != nil {
		return err
	}
	site, err := r.server.pageLinkSite(tx, req)
	if err != nil {
		return err
	}
	if site != r.site {
		return sql.ErrNoRows
	}
	if len(r.fileOwners) > 0 {
		if err := r.checkFiles(tx); err != nil {
			return err
		}
	}
	if current.AccessGeneration != r.AccessGeneration || !(shareVisitor{r.server, req}).valid(current) || shareDeadlinePassed(current.ExpiresAt) {
		return sql.ErrNoRows
	}
	return nil
}

// Check the current document and all embedded source versions together.
func (r *shareRenderer) checkDocuments(q reader) error {
	pages := make([]int64, 0, len(r.documents))
	for id := range r.documents {
		pages = append(pages, id)
	}
	ids, err := json.Marshal(pages)
	if err != nil {
		return err
	}
	query := `SELECT p.id,p.epoch,p.revision,coalesce(d.version,'') FROM json_each(?) x
        JOIN pages p ON p.id=x.value LEFT JOIN page_documents d ON d.page_id=p.id
        WHERE p.space_id=? AND p.deleted=0`
	key := r.space
	if r.Fixed {
		query = `SELECT f.page_id,f.epoch,h.revision,d.version FROM json_each(?) x
 JOIN fixed_share_pages f ON f.page_id=x.value JOIN history h ON h.id=f.history_id
 JOIN history_documents d ON d.history_id=h.id AND d.version=f.version WHERE f.share_id=?`
		key = r.ID
	}
	rows, err := q.Query(query, string(ids), key)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id int64
		var actual publishedVersion
		if err := rows.Scan(&id, &actual.epoch, &actual.revision, &actual.document); err != nil {
			return err
		}
		if actual != r.documents[id] {
			return sql.ErrNoRows
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(r.documents) {
		return sql.ErrNoRows
	}
	return nil
}

func (r *shareRenderer) checkChapters(q reader, current shareRecord) error {
	// The JSON document includes its whole navigation tree. File requests
	// depend only on the referring page and any enclosing attachment owners.
	var path string
	if r.wantedFile != "" && current.Descendants {
		pages := []int64{r.current.ID}
		for page, download := range r.downloads {
			if download {
				pages = append(pages, page)
			}
		}
		ids, err := json.Marshal(pages)
		if err != nil {
			return err
		}
		if err := q.QueryRow(`WITH RECURSIVE paths(id) AS (
            SELECT value FROM json_each(?) UNION SELECT p.parent_id FROM paths JOIN pages p USING(id)
            WHERE p.parent_id IS NOT NULL
        ) SELECT json_group_array(id) FROM paths`, string(ids)).Scan(&path); err != nil {
			return err
		}
	}
	chapters, err := current.chaptersInScope(q, path)
	if err != nil {
		return err
	}
	if r.wantedFile == "" {
		if current.Descendants != r.Descendants || current.CreatorName != r.CreatorName || !slices.Equal(r.chapters, chapters) {
			return sql.ErrNoRows
		}
		return nil
	}
	included := publicChapterIDs(chapters)
	if !included[r.current.ID] {
		return sql.ErrNoRows
	}
	for _, owner := range r.fileOwners {
		if !included[owner] {
			return sql.ErrNoRows
		}
	}
	return nil
}

func (r *shareRenderer) checkFiles(q reader) error {
	// One indexed lookup per projected file in a single statement. Never
	// assume that a visible chapter grants download on another chapter.
	owners, err := json.Marshal(r.fileOwners)
	if err != nil {
		return err
	}
	query := `SELECT f.id,f.name,f.mime FROM json_each(?) x JOIN files f ON f.id=x.key AND f.page_id=x.value`
	args := []any{string(owners)}
	if r.Fixed {
		query += ` JOIN fixed_share_files m ON m.owner=f.page_id AND m.file_id=f.id AND m.name=f.name AND m.mime=f.mime WHERE m.share_id=? AND m.page_id=?`
		args = append(args, r.ID, r.current.ID)
	}
	rows, err := q.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var file attachment
		if err := rows.Scan(&file.id, &file.name, &file.mime); err != nil {
			return err
		}
		if file != r.files[file.id] {
			return sql.ErrNoRows
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(r.fileOwners) {
		return sql.ErrNoRows
	}
	for owner, download := range r.downloads {
		if download && !allowed(q, User{ID: r.CreatorID}, owner, r.space, "download") {
			return sql.ErrNoRows
		}
	}
	return nil
}
