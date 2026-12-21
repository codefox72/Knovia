package knovia

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const maxArchiveEntries = 5000

var archiveMIMEs = map[string]string{
	".zip": "application/zip",
	".7z":  "application/x-7z-compressed",
	".rar": "application/x-rar-compressed",
}

type archiveEntry struct {
	Name        string `json:"name,omitempty"`
	RawName     []byte `json:"rawName,omitempty"`
	Directory   bool   `json:"directory,omitempty"`
	Size        uint64 `json:"size"`
	UnknownSize bool   `json:"unknownSize,omitempty"`
}

func (s *Server) archiveDirectory(w http.ResponseWriter, r *http.Request, u User) error {
	id := r.PathValue("id")
	if !documentVersion.MatchString(id) {
		return sql.ErrNoRows
	}
	attachment, err := s.attachmentRequestAccess(r, u, id)
	if err != nil {
		return err
	}
	file, info, meta, err := s.openAttachment(attachment)
	if err != nil {
		return err
	}
	defer file.Close()
	if meta.Preview != "zip" && (meta.Preview != "archive" || strings.HasSuffix(r.URL.Path, "/zip")) {
		return problem{422, "此附件不支持压缩包目录预览。"}
	}
	if info.Size() > maxFile {
		return problem{422, "压缩包过大，无法在线预览。可下载原文件查看。"}
	}

	var entries []archiveEntry
	if meta.Preview == "zip" {
		entries, err = readZIPDirectory(file, info.Size())
	} else {
		entries, err = readArchiveDirectory(r.Context(), file, meta.MIME, info.Size())
	}
	if err != nil {
		return err
	}
	if err := s.recheckAttachments(r, u, attachment); err != nil {
		return err
	}
	write(w, http.StatusOK, entries)
	return nil
}

// Some multipart RARs contain complete file records in the first volume.
// Reject them before the lister can search beside this attachment for siblings.
func checkRARHeader(header []byte, size int64) error {
	invalid := problem{422, "无法读取 RAR 目录，文件可能不完整。可下载原文件查看。"}
	multipart := problem{422, "这是分卷 RAR 压缩包。请下载所有分卷后查看。"}
	if len(header) < 14 {
		return invalid
	}
	if header[6] == 0 {
		end := 7 + int64(binary.LittleEndian.Uint16(header[12:]))
		if header[9] != 0x73 || end < 20 || end > size || (size > end && size-end < 7) {
			return invalid
		}
		if header[10]&1 != 0 {
			return multipart
		}
		return nil
	}
	// RAR5 starts with a CRC and variable-length header size. Even an empty
	// archive has an end block after the main header. lsar accepts a bare main header.
	length, n := binary.Uvarint(header[12:])
	if n <= 0 || size < int64(12+n+7) || length > uint64(size-int64(12+n+7)) {
		return invalid
	}
	fields := bytes.NewReader(header[12+n:])
	kind, _ := binary.ReadUvarint(fields)
	if kind != 1 { // An encrypted archive starts with an encryption header.
		return nil
	}
	flags, _ := binary.ReadUvarint(fields)
	if flags&1 != 0 {
		_, _ = binary.ReadUvarint(fields) // extra area size
	}
	if flags&2 != 0 {
		_, _ = binary.ReadUvarint(fields) // data area size
	}
	archiveFlags, err := binary.ReadUvarint(fields)
	if err != nil {
		return invalid
	}
	if archiveFlags&1 != 0 {
		return multipart
	}
	return nil
}

var archiveWorkers = make(chan struct{}, 2)

func readArchiveDirectory(ctx context.Context, file *os.File, mime string, size int64) ([]archiveEntry, error) {
	var header [64]byte
	n, err := file.ReadAt(header[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	// 7-Zip writes a 32-byte start header with no next header for an empty archive.
	// lsar treats that valid representation as a read error.
	if mime == archiveMIMEs[".7z"] && size == 32 && header[6] == 0 &&
		binary.LittleEndian.Uint32(header[8:]) == 0x0fd59b8d && [20]byte(header[12:32]) == [20]byte{} {
		return []archiveEntry{}, nil
	}
	if mime == archiveMIMEs[".rar"] {
		if err := checkRARHeader(header[:n], size); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	select {
	case archiveWorkers <- struct{}{}:
		defer func() { <-archiveWorkers }()
	case <-ctx.Done():
		return nil, problem{503, "压缩包预览繁忙，请稍后重试。"}
	}

	path, err := filepath.Abs(file.Name())
	if err != nil {
		return nil, err
	}
	// JSON preserves newlines in names. Disable inspection of nested archives.
	cmd := exec.CommandContext(ctx, "lsar", "-j", "-nr", path)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, problem{503, "服务器尚未安装压缩包预览工具。可下载原文件查看。"}
		}
		return nil, err
	}
	const maxOutput = 8 << 20
	output, readErr := io.ReadAll(io.LimitReader(stdout, maxOutput+1))
	if len(output) > maxOutput || readErr != nil {
		cancel()
	}
	runErr := cmd.Wait()
	tooLarge := problem{422, "压缩包目录过大，无法在线预览。可下载原文件查看。"}
	if len(output) > maxOutput {
		return nil, tooLarge
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, problem{422, "读取压缩包目录超时。可下载原文件查看。"}
	}
	locked := problem{422, "压缩包的文件名已加密。请下载原文件后输入密码查看。"}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 2 {
		return nil, locked
	}
	invalid := problem{422, "无法读取压缩包目录，文件可能不完整或缺少分卷。可下载原文件查看。"}
	var listing struct {
		Format   string `json:"lsarFormatName"`
		Error    int    `json:"lsarError"`
		Contents []struct {
			Name      string          `json:"XADFileName"`
			Size      *uint64         `json:"XADFileSize"`
			Directory json.RawMessage `json:"XADIsDirectory"`
			Corrupted json.RawMessage `json:"XADIsCorrupted"`
		} `json:"lsarContents"`
	}
	parseErr := json.Unmarshal(output, &listing)
	if listing.Error == 15 { // XADPasswordError
		return nil, locked
	}
	if runErr != nil || readErr != nil || parseErr != nil || listing.Error != 0 || listing.Contents == nil {
		return nil, invalid
	}
	if (mime == archiveMIMEs[".7z"] && listing.Format != "7-Zip") ||
		(mime == archiveMIMEs[".rar"] && listing.Format != "RAR" && listing.Format != "RAR 5") {
		return nil, invalid
	}
	if len(listing.Contents) > maxArchiveEntries {
		return nil, tooLarge
	}
	entries := make([]archiveEntry, 0, len(listing.Contents))
	for _, f := range listing.Contents {
		if lsarFlag(f.Corrupted) {
			return nil, invalid
		}
		entry := archiveEntry{Name: f.Name, Directory: lsarFlag(f.Directory), UnknownSize: f.Size == nil}
		if f.Size != nil {
			entry.Size = *f.Size
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// Foundation and GNUstep versions of lsar can encode a flag as true or 1.
func lsarFlag(value json.RawMessage) bool {
	return string(value) == "true" || string(value) == "1"
}
