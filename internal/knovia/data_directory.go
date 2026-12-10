package knovia

import (
	"io/fs"
	"os"
	"path/filepath"
)

const (
	databaseName     = "knovia.db"
	previousDatabase = "wiki.db"
	dataLockName     = ".wiki.lock" // Shared with previous binaries that can open the same data directory.
)

func dataDatabasePath(dir string) (string, error) {
	current := filepath.Join(dir, databaseName)
	if _, err := os.Lstat(current); !os.IsNotExist(err) {
		return current, err
	}
	previous := filepath.Join(dir, previousDatabase)
	if _, err := os.Lstat(previous); !os.IsNotExist(err) {
		return previous, err
	}
	return current, nil
}

// OpenDataDirectory opens existing data in place, including its SQLite journal.
func OpenDataDirectory(dir string, assets fs.FS, options Options) (*Server, error) {
	path, err := dataDatabasePath(dir)
	if err != nil {
		return nil, err
	}
	return OpenWithOptions(path, assets, options)
}

// The importer's private staging directory can adopt the current filename
// without touching the source backup or dropping uncheckpointed changes.
func renameImportedDatabase(dir string) error {
	from := filepath.Join(dir, previousDatabase)
	to := filepath.Join(dir, databaseName)
	if err := os.Rename(from, to); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Rename(from+suffix, to+suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
