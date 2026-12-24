package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const maxEditBytes = 2 << 20

// FileStore gives access to the data directory only. It uses os.Root, which refuses paths that
// leave the directory, including through ".." and symlinks.
type FileStore struct {
	root *os.Root
}

func NewFileStore(dir string) (*FileStore, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &FileStore{root: r}, nil
}

func (s *FileStore) Close() error { return s.root.Close() }

// Clean turns a user supplied path into a path relative to the root; "" or "/" is the root itself.
func Clean(p string) (string, error) {
	p = strings.ReplaceAll(p, "\\", "/")
	p = path.Clean("/" + p)
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return ".", nil
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", errors.New("invalid path")
		}
	}
	return p, nil
}

type Entry struct {
	Name    string
	Path    string
	IsDir   bool
	Size    int64
	ModTime time.Time
}

func (s *FileStore) List(dir string) ([]Entry, error) {
	dir, err := Clean(dir)
	if err != nil {
		return nil, err
	}
	f, err := s.root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(des))
	for _, de := range des {
		e := Entry{Name: de.Name(), Path: path.Join(dir, de.Name())}
		info, err := s.root.Stat(e.Path)
		if err != nil {
			// a symlink that points outside the data directory
			continue
		}
		e.IsDir, e.Size, e.ModTime = info.IsDir(), info.Size(), info.ModTime()
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (s *FileStore) Stat(p string) (fs.FileInfo, error) {
	p, err := Clean(p)
	if err != nil {
		return nil, err
	}
	return s.root.Stat(p)
}

var ErrNotText = errors.New("the file is too large or not a text file")

// ReadText returns the content of a file that can be edited in the browser.
func (s *FileStore) ReadText(p string) (string, error) {
	p, err := Clean(p)
	if err != nil {
		return "", err
	}
	info, err := s.root.Stat(p)
	if err != nil {
		return "", err
	}
	if info.IsDir() || info.Size() > maxEditBytes {
		return "", ErrNotText
	}
	b, err := s.root.ReadFile(p)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", ErrNotText
	}
	return string(b), nil
}

// WriteText replaces a file through a temporary file, so a failed write leaves the old content.
func (s *FileStore) WriteText(p, content string) error {
	p, err := Clean(p)
	if err != nil {
		return err
	}
	if p == "." {
		return errors.New("invalid path")
	}
	mode := fs.FileMode(0o644)
	if info, err := s.root.Stat(p); err == nil {
		if info.IsDir() {
			return errors.New("a directory has that name")
		}
		mode = info.Mode().Perm()
	}
	tmp := path.Join(path.Dir(p), fmt.Sprintf(".%s.%d.tmp", path.Base(p), time.Now().UnixNano()))
	if err := s.root.WriteFile(tmp, []byte(content), mode); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return errors.New("the folder " + path.Dir(p) + " does not exist")
		}
		return err
	}
	if err := s.root.Rename(tmp, p); err != nil {
		_ = s.root.Remove(tmp)
		return err
	}
	return nil
}

// Save stores an uploaded file in dir.
func (s *FileStore) Save(dir, name string, r io.Reader) error {
	dir, err := Clean(dir)
	if err != nil {
		return err
	}
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" || name == ".." || name == "" {
		return errors.New("invalid file name")
	}
	p := path.Join(dir, name)
	tmp := path.Join(dir, fmt.Sprintf(".%s.%d.upload", name, time.Now().UnixNano()))
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		_ = s.root.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = s.root.Remove(tmp)
		return err
	}
	if err := s.root.Rename(tmp, p); err != nil {
		_ = s.root.Remove(tmp)
		return err
	}
	return nil
}

func (s *FileStore) Mkdir(dir, name string) error {
	dir, err := Clean(dir)
	if err != nil {
		return err
	}
	if name == "" || strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return errors.New("invalid folder name")
	}
	return s.root.Mkdir(path.Join(dir, name), 0o755)
}

func (s *FileStore) Delete(p string) error {
	p, err := Clean(p)
	if err != nil {
		return err
	}
	if p == "." {
		return errors.New("the data directory itself cannot be deleted")
	}
	return s.root.RemoveAll(p)
}

func (s *FileStore) Open(p string) (*os.File, fs.FileInfo, error) {
	p, err := Clean(p)
	if err != nil {
		return nil, nil, err
	}
	f, err := s.root.Open(p)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if info.IsDir() {
		f.Close()
		return nil, nil, errors.New("is a directory")
	}
	return f, info, nil
}

// Breadcrumb is one segment of the path shown above the file list.
type Breadcrumb struct {
	Name string
	Path string
}

func Breadcrumbs(p string) []Breadcrumb {
	out := []Breadcrumb{{Name: "data", Path: ""}}
	if p == "." || p == "" {
		return out
	}
	acc := ""
	for _, part := range strings.Split(p, "/") {
		acc = path.Join(acc, part)
		out = append(out, Breadcrumb{Name: part, Path: acc})
	}
	return out
}
