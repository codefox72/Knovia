package knovia

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

type templateFile struct {
	attachment
	index int
	uses  []int
	size  int64
}

var missingTemplateFile = problem{409, "模板附件不可用，请检查源页或改选模板"}

// Only actual links and images in a formal document qualify. Conservative
// index entries (e.g. literal text), uploads and review drafts grant nothing.
func (site pageLinkSite) formalFiles(source string) map[string]bool {
	refs := map[string]bool{}
	z := html.NewTokenizer(strings.NewReader(source))
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		tag := z.Token()
		for _, a := range tag.Attr {
			if tag.Data == "a" && a.Key == "href" || tag.Data == "img" && a.Key == "src" {
				if u, err := url.Parse(a.Val); err == nil {
					if id := site.exportFileID(u); id != "" {
						refs[id] = true
					}
				}
			}
		}
	}
	return refs
}

func (s *Server) prepareTemplate(tx *sql.Tx, r *http.Request, u User, space int64, plan *templatePlan) error {
	var err error
	plan.targets, err = templateTargets(plan.Pages)
	if err != nil {
		return err
	}
	type instanceFile struct {
		owner int
		id    string
	}
	seen := map[instanceFile]int{}
	for i, p := range plan.Pages {
		if p.source == 0 {
			if p.rich && len(attachmentIDs(p.HTML)) != 0 {
				return invalidRichTemplate
			}
			continue
		}
		src, err := s.templateSource(tx, u, space, p.source)
		if err != nil {
			return err
		}
		ids := attachmentIDs(p.HTML)
		if len(ids) == 0 {
			continue
		}
		if !p.rich || !src.Abilities.Has("download") {
			return sql.ErrNoRows
		}
		if err = s.loadPage(&src); err != nil {
			return err
		}
		site, err := s.pageLinkSite(tx, r)
		if err != nil {
			return err
		}
		refs := site.formalFiles(src.HTML)
		for _, id := range ids {
			if !refs[id] {
				return sql.ErrNoRows
			}
			var owner int64
			file := templateFile{attachment: attachment{id: id}, index: i, uses: []int{i}}
			err = tx.QueryRow(`SELECT f.name,f.mime,o.bytes,f.page_id FROM files f JOIN storage_objects o ON o.kind='upload' AND o.oid=f.id
     WHERE f.id=? AND o.space_id=?`, id, space).Scan(&file.name, &file.mime, &file.size, &owner)
			if err != nil {
				return err
			}
			// A cross-page file must be on the selected owner page as well.
			// That page gets its own download and live-reference check in this loop.
			if owner != p.source {
				index, ok := plan.targets[owner]
				if !ok || index < 0 || plan.Pages[index].source != owner || !slices.Contains(attachmentIDs(plan.Pages[index].HTML), id) {
					return missingTemplateTarget
				}
				file.index = index
			}
			key := instanceFile{file.index, id}
			if previous, ok := seen[key]; ok {
				plan.files[previous].uses = append(plan.files[previous].uses, i)
				continue
			}
			seen[key] = len(plan.files)
			info, err := os.Lstat(filepath.Join(s.uploads, id))
			if err != nil || !info.Mode().IsRegular() || info.Size() != file.size {
				return missingTemplateFile
			}
			plan.files = append(plan.files, file)
			plan.FileBytes += file.size
		}
	}
	plan.FileCount = len(plan.files)
	return nil
}

// Use the existing bulk staging and recovery protocol. Each destination gets
// independent bytes, its own object, uploader quota and document references.
func (plan *templatePlan) materialize(r *http.Request, b *bulkBatch, space, user, first int64) error {
	b.sizes = map[string]int64{}
	copies := make([]map[string]string, len(plan.Pages))
	for _, file := range plan.files {
		if err := b.reserve(r, space, user, file.size); err != nil {
			return err
		}
		id, err := token()
		if err != nil {
			return err
		}
		dest, err := b.stagePath(id)
		if err != nil {
			return err
		}
		if err = copyTemplateUpload(r.Context(), filepath.Join(b.s.uploads, file.id), dest, file.size); err != nil {
			return err
		}
		b.sizes[id] = file.size
		page := &b.pages[file.index]
		page.files = append(page.files, attachment{id, file.name, file.mime})
		for _, i := range file.uses {
			if copies[i] == nil {
				copies[i] = map[string]string{}
			}
			copies[i]["/files/"+file.id] = "/files/" + id
		}
	}
	targets := map[int64]int64{}
	for source, index := range plan.targets {
		if index >= 0 {
			targets[source] = first + int64(index)
		}
	}
	for i, p := range plan.Pages {
		if !p.rich {
			continue
		}
		id := first + int64(i)
		body, err := copiedAttachmentLinks(p.HTML, copies[i])
		if err != nil {
			return err
		}
		body, err = normalizeBlockIDs(body, id)
		if err != nil {
			return err
		}
		if p.source != 0 {
			targets[p.source] = id
		}
		body, err = (pageLinkSite{}).copiedPageLinks(body, targets)
		if err != nil {
			return err
		}
		plan.Pages[i].HTML = body
	}
	return nil
}

func copyTemplateUpload(ctx context.Context, src, dst string, size int64) error {
	in, err := os.Open(src)
	if err != nil {
		return missingTemplateFile
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := copyArchiveData(ctx, out, io.LimitReader(in, size+1))
	if err == nil && n != size {
		err = missingTemplateFile
	}
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}
