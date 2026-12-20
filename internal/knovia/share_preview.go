package knovia

import (
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type sharePreviewRequest struct {
	shareSelection
	ID, ChapterID                            int64
	Descendants, ReplaceExpired, SummaryOnly bool
	Confirmation                             string
}

type visitorPreview struct {
	ChapterCount int             `json:"chapterCount"`
	FileCount    int             `json:"fileCount"`
	Chapters     []publicChapter `json:"chapters,omitempty"`
	Page         *publicDocument `json:"page,omitempty"`
}

// Keep links visually distinct from excluded links, but don't navigate,
// download images, or run interactive blocks in a member's sharing panel.
func inertSharePreview(n *html.Node) {
	if n.Type != html.ElementNode {
		return
	}
	if n.Data == "img" {
		label := shareAttr(n, "alt")
		n.Data, n.DataAtom, n.Attr = "span", atom.Span, nil
		n.AppendChild(shareText("▧ " + label))
		return
	}
	n.Attr = slices.DeleteFunc(n.Attr, func(attr html.Attribute) bool {
		switch attr.Key {
		case "href", "src", "id", "data-source", "data-kind":
			return true
		}
		return false
	})
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		inertSharePreview(child)
	}
}

type previewSelection struct {
	shareScope
	site       pageLinkSite
	fixedPages []fixedEntry
	resources  map[int64]fixedResources
}

// No provisional share, visitor session, invitations or writes. Recompute
// this scope on a fresh read snapshot before releasing the projected page.
func (s *Server) previewSelection(tx *sql.Tx, r *http.Request, u User, in sharePreviewRequest, resources map[int64]fixedResources) (previewSelection, error) {
	var out previewSelection
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return out, err
	}
	root, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return out, err
	}
	can, err := canCreateShare(tx, root.ID, u.ID)
	if err != nil {
		return out, err
	}
	if !can {
		return out, problem{403, "站外分享未开启或你没有分享权限"}
	}
	out.site, err = s.pageLinkSite(tx, r)
	if err != nil {
		return out, err
	}
	item, err := scanShare(tx.QueryRow(selectShare+"WHERE x.page_id=? AND x.user_id=?", root.ID, u.ID))
	if err != nil && err != sql.ErrNoRows {
		return out, err
	}
	if in.ID != item.ID || in.ReplaceExpired != shareDeadlinePassed(item.ExpiresAt) || in.ReplaceExpired && item.Fixed {
		return out, problem{409, shareSettingsChanged}
	}
	if item.ID == 0 || in.ReplaceExpired {
		item = shareRecord{PageID: root.ID, Title: root.Title, CreatorID: u.ID, space: root.Space, manager: root.ManagePermissions}
	}
	item.Token = ""
	if item.Fixed {
		if !item.Prepared || in.Confirmation == "" || in.Descendants || in.Action != "" || len(in.Pages) > 0 {
			return out, staleDelivery
		}
		if resources == nil {
			entries, err := item.fixedEntries(tx, false)
			if err != nil {
				return out, err
			}
			resources = s.inspectFixed(entries)
		}
		policy, err := readSharePolicy(tx, item.space)
		if err != nil {
			return out, err
		}
		manifest, err := s.previewFixed(tx, item, policy, resources)
		if err != nil {
			return out, err
		}
		if !manifest.Ready || !hmac.Equal([]byte(in.Confirmation), []byte(manifest.Confirmation)) {
			return out, staleDelivery
		}
		out.resources, out.fixedPages = resources, manifest.Chapters
		for _, entry := range manifest.Chapters {
			out.chapters = append(out.chapters, entry.publicChapter)
		}
	} else {
		if in.Confirmation != "" || !in.Descendants && (len(in.Pages) > 0 || in.Action != "") {
			return out, problem{409, shareSettingsChanged}
		}
		if !item.Descendants {
			item.SelectedOnly = item.manager
		}
		item.Descendants = in.Descendants
		proposed := ""
		if item.Descendants {
			if !item.manager && in.Action == "add" {
				return out, problem{403, "需要工作区管理员或本空间管理员权限"}
			}
			if item.manager && in.Action != "add" || !item.manager && in.Action != "invite" {
				return out, problem{409, shareSettingsChanged}
			}
			// Pending invitations never grant guest access. Only an authorized
			// manager's new selections can add to the immediate public scope.
			if item.manager && len(in.Pages) > 0 {
				ids, err := json.Marshal(in.Pages)
				if err != nil {
					return out, err
				}
				proposed = string(ids)
			}
		}
		out.chapters, err = item.liveChapters(tx, "", nil, proposed)
		if err != nil {
			return out, err
		}
	}
	out.shareRecord = item
	out.byID = make(map[int64]publicChapter, len(out.chapters))
	for _, chapter := range out.chapters {
		out.byID[chapter.ID] = chapter
	}
	if item.manager {
		for _, id := range in.Pages {
			if _, ok := out.byID[id]; !ok || id == item.PageID {
				return out, problem{409, shareSettingsChanged}
			}
		}
	}
	if in.ChapterID != 0 && out.byID[in.ChapterID].ID == 0 {
		return out, sql.ErrNoRows
	}
	return out, nil
}

func (s *Server) sharePreview(w http.ResponseWriter, r *http.Request, u User) error {
	w.Header().Set("Cache-Control", "private, no-store")
	var in sharePreviewRequest
	if err := read(w, r, &in); err != nil {
		return err
	}
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	selection, err := s.previewSelection(tx, r, u, in, nil)
	if err != nil {
		return err
	}
	render := &shareRenderer{server: s, q: tx, shareScope: selection.shareScope, site: selection.site, lang: u.lang,
		files: map[string]attachment{}, blocks: map[int64]map[string]string{}, documents: map[int64]publishedVersion{},
		downloads: map[int64]bool{}, fileOwners: map[string]int64{}}
	out := visitorPreview{ChapterCount: len(selection.chapters)}
	if !in.SummaryOnly {
		out.Chapters = selection.chapters
	}
	wanted := in.ChapterID
	if wanted == 0 {
		wanted = selection.PageID
	}
	for i, chapter := range selection.chapters {
		if err := r.Context().Err(); err != nil {
			return err
		}
		render.current = chapter
		if selection.Fixed {
			render.preparedFiles = map[string]fixedFile{}
			for _, file := range selection.fixedPages[i].Files {
				render.preparedFiles[file.id] = file
			}
		}
		doc, err := selection.projectedPage(s, tx, chapter.ID)
		if err != nil {
			return err
		}
		render.documents[chapter.ID] = versionOfPublishedPage(doc)
		show := !in.SummaryOnly && chapter.ID == wanted
		// Skip plain chapters only. Encoded embeds may resolve to a file
		// during projection even when the retention index has no match.
		if !show && !strings.Contains(doc.HTML, "files") && !strings.ContainsAny(doc.HTML, `%&\`) {
			continue
		}
		page, err := render.renderDocument(doc, true)
		if err != nil {
			return err
		}
		if show {
			out.Page = &page
		}
	}
	out.FileCount = len(render.fileOwners)
	tx.Rollback()

	fresh, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer fresh.Rollback()
	current, err := s.previewSelection(fresh, r, u, in, selection.resources)
	if err != nil {
		return err
	}
	if current.site != selection.site || current.shareRecord != selection.shareRecord || !slices.Equal(current.chapters, selection.chapters) {
		return problem{409, shareSettingsChanged}
	}
	if err := render.checkDocuments(fresh); err != nil {
		return err
	}
	// For fixed shares previewFixed has just revalidated the approved file
	// list and download rights against the same confirmation.
	if !selection.Fixed && out.FileCount > 0 {
		if err := render.checkFiles(fresh); err != nil {
			return err
		}
	}
	if shareDeadlinePassed(current.ExpiresAt) {
		return problem{409, shareExpired}
	}
	fresh.Rollback()
	write(w, 200, out)
	return nil
}
