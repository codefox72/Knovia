package knovia

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"io"
	"time"
)

type backupEntry struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type backupManifest struct {
	Format  int                    `json:"format"`
	Site    string                 `json:"site"`
	Created int64                  `json:"created"`
	Version string                 `json:"version"`
	Files   map[string]backupEntry `json:"files"`
}

// ZIP entries are written serially. Hash uncompressed bytes as they pass
// through, including the offline reading copy, without rereading the sources.
type backupArchive struct {
	writer *zip.Writer
	index  backupManifest
	name   string
	size   int64
	sum    hash.Hash
}

func newBackupArchive(w io.Writer, site, version string) *backupArchive {
	return &backupArchive{writer: zip.NewWriter(w), index: backupManifest{Format: 1, Site: site, Created: time.Now().Unix(), Version: version, Files: map[string]backupEntry{}}, sum: sha256.New()}
}

func (a *backupArchive) finishEntry() {
	if a.name != "" {
		a.index.Files[a.name] = backupEntry{a.size, hex.EncodeToString(a.sum.Sum(nil))}
		a.sum.Reset()
		a.size = 0
	}
}

func (a *backupArchive) Write(b []byte) (int, error) {
	n, err := a.sum.Write(b)
	a.size += int64(n)
	return n, err
}

func (a *backupArchive) Create(name string) (io.Writer, error) {
	a.finishEntry()
	a.name = name
	w, err := a.writer.Create(name)
	if err != nil {
		return nil, err
	}
	return io.MultiWriter(w, a), nil
}

func (a *backupArchive) Close() error {
	a.finishEntry()
	w, err := a.writer.Create("manifest.json")
	if err != nil {
		return err
	}
	if err = json.NewEncoder(w).Encode(a.index); err != nil {
		return err
	}
	return a.writer.Close()
}
