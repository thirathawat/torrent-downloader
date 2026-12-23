// Package storage saves the files of a torrent.
//
// During a download, the file or directory has the suffix ".part". The files have their
// full size from the start, and the hashes tell which pieces are already there.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"syscall"

	"github.com/thirathawat/torrent-downloader/internal/metainfo"
)

const partialSuffix = ".part"

// ErrExists means that a file or directory has the name of the torrent but other
// content. This package never changes it.
var ErrExists = errors.New("already exists with other content")

// IsComplete reports whether dir contains all files of the torrent. It returns
// [ErrExists] if there's something else in their place.
func IsComplete(ctx context.Context, dir string, info metainfo.Info) (bool, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer root.Close() //nolint:errcheck // Nothing is written.

	if _, err := root.Lstat(info.Name); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	files := layout{root: root, top: info.Name, info: info}
	hasSizes, err := files.haveSizes()
	if err != nil {
		return false, err
	}
	if !hasSizes {
		return false, fmt.Errorf("%q %w", info.Name, ErrExists)
	}
	for index := range info.PieceCount() {
		found, err := files.hasPiece(ctx, index)
		if err != nil {
			return false, err
		}
		if !found {
			return false, fmt.Errorf("%q %w", info.Name, ErrExists)
		}
	}
	return true, nil
}

// Partial is a download that isn't complete.
type Partial struct {
	files layout
	// isNew means that there are no pieces of an earlier download.
	isNew bool
}

// OpenPartial opens the partial files in dir, and creates what's missing. The caller
// must close the result.
func OpenPartial(dir string, info metainfo.Info) (*Partial, error) {
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	files := layout{root: root, top: info.Name + partialSuffix, info: info}
	_, err = root.Lstat(files.top)
	isNew := errors.Is(err, fs.ErrNotExist)
	if err := files.create(); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return &Partial{files: files, isNew: isNew}, nil
}

// Close releases the directory. It keeps the files, so that a later download can
// continue.
func (p *Partial) Close() error {
	return p.files.root.Close()
}

// FindPieces reports for each piece whether an earlier download saved it. Call it before
// WritePiece.
func (p *Partial) FindPieces(ctx context.Context) ([]bool, error) {
	found := make([]bool, p.files.info.PieceCount())
	if p.isNew {
		return found, nil
	}
	for index := range found {
		var err error
		if found[index], err = p.files.hasPiece(ctx, index); err != nil {
			return nil, err
		}
	}
	return found, nil
}

// WritePiece saves the content of piece, which must match its hash. It can be called at
// the same time, even for the same piece.
func (p *Partial) WritePiece(piece metainfo.Piece, content []byte) error {
	return p.files.eachPart(piece, content, func(name string, offset int64, part []byte) error {
		file, err := p.files.root.OpenFile(name, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		_, err = file.WriteAt(part, offset)
		return errors.Join(err, file.Close())
	})
}

// Finish gives the files their final name. All pieces must be there.
func (p *Partial) Finish() error {
	name := p.files.info.Name
	if _, err := p.files.root.Lstat(name); err == nil {
		return fmt.Errorf("%q %w", name, ErrExists)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return p.files.root.Rename(p.files.top, name)
}

// layout maps the content of a torrent to files.
type layout struct {
	root *os.Root
	// top is the name in root of the only file, or of the directory with the files.
	top  string
	info metainfo.Info
}

func (l layout) name(file metainfo.File) string {
	return path.Join(l.top, file.Path)
}

// create creates the missing files and extends those that are too short. If a file can't
// come from an earlier download, it returns an error before it changes any file.
func (l layout) create() error {
	if err := l.checkExisting(); err != nil {
		return err
	}
	created := fileNames{}
	for _, file := range l.info.Files {
		if file.Padding {
			continue
		}
		if err := l.createFile(l.name(file), file.Length, created); err != nil {
			return err
		}
	}
	return nil
}

func (l layout) checkExisting() error {
	existing := fileNames{}
	for _, file := range l.info.Files {
		if file.Padding {
			continue
		}
		name := l.name(file)
		status, err := l.root.Stat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !status.Mode().IsRegular() {
			return fmt.Errorf("%q isn't from this torrent, because it isn't a file", name)
		}
		if err := existing.add(name, status); err != nil {
			return err
		}
		if status.Size() > file.Length {
			return fmt.Errorf("%q isn't from this torrent, because it's too large", name)
		}
	}
	return nil
}

// createFile adds the file to created before it changes the size.
func (l layout) createFile(name string, size int64, created fileNames) (err error) {
	if err := l.root.MkdirAll(path.Dir(name), 0o777); err != nil {
		return err
	}
	file, err := l.root.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()

	status, err := file.Stat()
	if err != nil {
		return err
	}
	if err := created.add(name, status); err != nil {
		return err
	}
	if status.Size() >= size {
		return nil
	}
	return file.Truncate(size)
}

// haveSizes reports whether all files exist with the right size.
func (l layout) haveSizes() (bool, error) {
	for _, file := range l.info.Files {
		if file.Padding {
			continue
		}
		status, err := l.root.Stat(l.name(file))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !status.Mode().IsRegular() || status.Size() != file.Length {
			return false, nil
		}
	}
	return true, nil
}

// hasPiece reads the piece at index, and reports whether its content is right.
func (l layout) hasPiece(ctx context.Context, index int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	piece := l.info.Piece(index)
	content := make([]byte, piece.Length) // Padding isn't saved, and contains zeros.
	err := l.eachPart(piece, content, func(name string, offset int64, part []byte) error {
		file, err := l.root.Open(name)
		if err != nil {
			return err
		}
		_, err = file.ReadAt(part, offset)
		if errors.Is(err, io.EOF) {
			err = fmt.Errorf("%q became shorter", name)
		}
		return errors.Join(err, file.Close())
	})
	if err != nil {
		return false, err
	}
	return piece.Matches(content), nil
}

// eachPart splits the content of piece by file, and calls visit with each part and its
// offset in the file. It skips padding.
func (l layout) eachPart(piece metainfo.Piece, content []byte, visit func(name string, offset int64, part []byte) error) error {
	pieceEnd := piece.Offset + int64(piece.Length)
	var fileStart int64
	for _, file := range l.info.Files {
		fileEnd := fileStart + file.Length
		start, end := max(piece.Offset, fileStart), min(pieceEnd, fileEnd)
		if start < end && !file.Padding {
			part := content[start-piece.Offset : end-piece.Offset]
			if err := visit(l.name(file), start-fileStart, part); err != nil {
				return err
			}
		}
		if fileEnd >= pieceEnd {
			break
		}
		fileStart = fileEnd
	}
	return nil
}
