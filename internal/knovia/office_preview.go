package knovia

import (
	"archive/zip"
	"io"
)

var officeFormats = map[string]struct{ mime, part string }{
	".docx": {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", "word/document.xml"},
	".xlsx": {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "xl/workbook.xml"},
	".pptx": {"application/vnd.openxmlformats-officedocument.presentationml.presentation", "ppt/presentation.xml"},
	".xls":  {"application/vnd.ms-excel", ""},
}

// Inspect only the directory. The browser renders the original package in memory.
func previewableOfficePackage(file io.ReaderAt, size int64, part string) bool {
	z, err := zip.NewReader(&zipDirectoryReader{file, 2 << 20}, size)
	if err != nil || len(z.File) > maxArchiveEntries {
		return false
	}
	var remaining uint64 = 128 << 20
	var hasTypes, hasPart bool
	for _, entry := range z.File {
		if entry.Flags&1 != 0 || entry.UncompressedSize64 > remaining {
			return false
		}
		remaining -= entry.UncompressedSize64
		switch entry.Name {
		case "[Content_Types].xml":
			hasTypes = true
		case part:
			hasPart = true
		}
	}
	return hasTypes && hasPart
}
