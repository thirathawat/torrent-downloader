package storage

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
)

// fileID is the same for two paths if they lead to the same file.
type fileID struct {
	device uint64
	inode  uint64
}

func identify(status fs.FileInfo) (fileID, error) {
	system, ok := status.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, errors.New("the system doesn't identify files")
	}
	return fileID{device: uint64(system.Dev), inode: system.Ino}, nil
}

// fileNames has the name of each file, to detect names that lead to the same file.
type fileNames map[fileID]string

func (n fileNames) add(name string, status fs.FileInfo) error {
	id, err := identify(status)
	if err != nil {
		return err
	}
	if other, ok := n[id]; ok {
		return fmt.Errorf("the file system doesn't distinguish %q and %q", other, name)
	}
	n[id] = name
	return nil
}
