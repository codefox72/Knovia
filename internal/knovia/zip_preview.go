package knovia

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"unicode/utf8"
)

var errZipDirectoryLimit = problem{422, "ZIP 目录过大，无法在线预览。可下载原文件查看。"}

// zip.NewReader builds its index before returning. Bound the metadata it can
// read, including archives with an incorrect entry count in the footer.
type zipDirectoryReader struct {
	io.ReaderAt
	remaining int
}

func (r *zipDirectoryReader) ReadAt(p []byte, offset int64) (int, error) {
	if len(p) > r.remaining {
		return 0, errZipDirectoryLimit
	}
	n, err := r.ReaderAt.ReadAt(p, offset)
	r.remaining -= n
	return n, err
}

func zipEntryName(f *zip.File) string {
	// Info-ZIP's Unicode Path field records the UTF-8 name alongside a legacy name.
	for extra := f.Extra; len(extra) >= 4; {
		tag, size := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if size > len(extra)-4 {
			break
		}
		data := extra[4 : 4+size]
		if tag == 0x7075 && len(data) > 5 && data[0] == 1 && binary.LittleEndian.Uint32(data[1:]) == crc32.ChecksumIEEE([]byte(f.Name)) && utf8.Valid(data[5:]) {
			return string(data[5:])
		}
		extra = extra[4+size:]
	}
	return f.Name
}

func readZIPDirectory(file io.ReaderAt, size int64) ([]archiveEntry, error) {
	z, err := zip.NewReader(&zipDirectoryReader{file, 2 << 20}, size)
	if errors.Is(err, errZipDirectoryLimit) {
		return nil, err
	}
	// Names are display text. No entry is opened and no path is used on disk.
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, problem{422, "无法读取 ZIP 目录，文件可能不完整或格式不受支持。"}
	}
	if len(z.File) > maxArchiveEntries {
		return nil, errZipDirectoryLimit
	}
	entries := make([]archiveEntry, 0, len(z.File))
	for _, f := range z.File {
		name := zipEntryName(f)
		entry := archiveEntry{Directory: f.FileInfo().IsDir(), Size: f.UncompressedSize64}
		if utf8.ValidString(name) {
			entry.Name = name
		} else {
			entry.RawName = []byte(name)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}
